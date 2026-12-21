package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
)

// openCode renders into the resolved opencode.json (permission.bash, skill
// and external_directory) and installs the kei-audit.js plugin.
type openCode struct{}

var openCodeSyntax = nativeSyntax{
	kind:       "opencode",
	shellEntry: rawShellEntry,
	skills:     true,
	paths:      true,
}

func (openCode) Kind() string        { return openCodeSyntax.kind }
func (openCode) ImportName() string  { return "opencode" }
func (openCode) displayName() string { return "OpenCode" }

// Detect counts OpenCode as installed when its global config dir exists or a
// user config file is resolvable (OPENCODE_CONFIG / XDG_CONFIG_HOME / global).
func (openCode) Detect(env Env) bool {
	if _, err := env.home(); err != nil {
		return false
	}
	if dirExists(filepath.Join(env.Home, ".config", "opencode")) || dirExists(filepath.Join(env.XDGConfigHome(), "opencode")) {
		return true
	}
	_, exists := opencodeConfigPath(env)
	return exists
}

// opencodeConfigDir returns the OpenCode config directory (for plugins etc.)
// using the same resolution OpenCode does:
//  1. OPENCODE_CONFIG env var → parent of that file
//  2. $XDG_CONFIG_HOME/opencode
//  3. ~/.config/opencode
func opencodeConfigDir(env Env) string {
	if path := env.getenv("OPENCODE_CONFIG"); path != "" {
		return filepath.Dir(path)
	}
	if xdg := env.XDGConfigHome(); xdg != "" {
		return filepath.Join(xdg, "opencode")
	}
	return filepath.Join(env.Home, ".config", "opencode")
}

// opencodeConfigName returns config file names to try, in preference order.
func opencodeConfigName() []string {
	return []string{"opencode.json", "opencode.jsonc"}
}

// opencodeConfigPath resolves the user OpenCode config file that sync edits.
// OpenCode also loads a project opencode.json(c), but Kei rules go to the
// user config only (owner decision 2026-12-14); Apply warns when a project
// config exists. The first of these that exists wins:
//  1. OPENCODE_CONFIG env var (explicit file path)
//  2. $XDG_CONFIG_HOME/opencode/opencode.json(c)
//  3. ~/.config/opencode/opencode.json(c)
//
// It returns the path and whether that file exists. When none exists the path
// is the user opencode.json, which sync creates.
func opencodeConfigPath(env Env) (string, bool) {
	if path := env.getenv("OPENCODE_CONFIG"); path != "" {
		return path, fileExists(path)
	}
	for _, name := range opencodeConfigName() {
		if xdg := env.XDGConfigHome(); xdg != "" {
			if p := filepath.Join(xdg, "opencode", name); fileExists(p) {
				return p, true
			}
		}
	}
	home := env.Home
	for _, name := range opencodeConfigName() {
		if p := filepath.Join(home, ".config", "opencode", name); fileExists(p) {
			return p, true
		}
	}
	// Return the default global path even when it doesn't exist, so the caller
	// has something to hint about.
	if xdg := env.XDGConfigHome(); xdg != "" {
		return filepath.Join(xdg, "opencode", "opencode.json"), false
	}
	return filepath.Join(home, ".config", "opencode", "opencode.json"), false
}

// opencodeProjectConfigPath reports the project opencode.json(c) OpenCode
// loads from cwd, walking up to the nearest git root. Kei rules never go
// there; Apply warns when one exists because it can override the user config.
func opencodeProjectConfigPath(env Env) (string, bool) {
	cwd, err := env.getwd()
	if err != nil {
		return "", false
	}
	dir := cwd
	for {
		for _, name := range opencodeConfigName() {
			if p := filepath.Join(dir, name); fileExists(p) {
				return p, true
			}
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", false
}

func opencodePluginPath(env Env) string {
	return filepath.Join(opencodeConfigDir(env), "plugins", "kei-audit.js")
}

// isOpenCodePlugin reports whether path is the audit plugin; every other
// target is a config, whatever its name (OPENCODE_CONFIG names any file).
func isOpenCodePlugin(path string) bool {
	return strings.HasSuffix(path, filepath.Join("plugins", "kei-audit.js"))
}

// Targets are the resolved user config and the audit plugin. Kei rules go to
// the user config only; a project opencode.json(c) is never written, and Apply
// warns when one exists (owner decision 2026-12-14).
func (o openCode) Targets(env Env) ([]Target, error) {
	if _, err := env.home(); err != nil {
		return nil, err
	}
	cfgPath, _ := opencodeConfigPath(env)
	return fileTargets(cfgPath, opencodePluginPath(env)), nil
}

func (openCode) Render(b Bundle) (Rendered, error) { return render(openCodeSyntax, "", b) }

func (o openCode) Apply(_ context.Context, r Rendered, opts ApplyOpts) (Result, error) {
	// Capture whether the config existed before sync, since the sync creates
	// it when missing.
	cfgPath, hadConfig := opencodeConfigPath(opts.Env)
	commented, err := o.commentedConfigs(opts.Env)
	if err != nil {
		return Result{}, err
	}
	result, err := applyFiles(o, r, opts)
	if err != nil {
		return Result{}, err
	}
	result.Warnings = append(result.Warnings, commentWarnings(commented, r, opts.DryRun)...)
	if project, ok := opencodeProjectConfigPath(opts.Env); ok && project != cfgPath {
		result.Warnings = append(result.Warnings, fmt.Sprintf("Warning: OpenCode: Kei rules live in %s; %s is loaded later and can override them.", cfgPath, project))
	}
	if _, err := opts.Env.home(); err == nil {
		path, _ := opencodeConfigPath(opts.Env)
		config, _ := os.ReadFile(path)
		if opencodeNonPrompting(config) {
			result.Warnings = append(result.Warnings, nonPromptingWarning(o.Kind()))
		}
	}
	if opts.DryRun {
		result.Notes = append(result.Notes,
			fmt.Sprintf("OpenCode: resolved config path: %s", cfgPath),
			fmt.Sprintf("OpenCode: resolved plugin path: %s", opencodePluginPath(opts.Env)))
	} else if !hadConfig {
		result.Notes = append(result.Notes, fmt.Sprintf("OpenCode: created %s with Kei-managed permission block.", cfgPath))
	}
	return result, nil
}

// commentedConfigs returns the content of each target config that has
// comments, keyed by path.
func (o openCode) commentedConfigs(env Env) (map[string][]byte, error) {
	targets, err := o.Targets(env)
	if err != nil {
		return nil, err
	}
	commented := map[string][]byte{}
	for _, target := range targets {
		if isOpenCodePlugin(target.Path) {
			continue
		}
		// applyFiles reports a config it cannot read.
		cfg, _ := os.ReadFile(target.Path)
		if _, hadComments := jsoncToJSON(cfg); hadComments {
			commented[target.Path] = cfg
		}
	}
	return commented, nil
}

// commentWarnings names each config in commented whose comments the sync
// dropped, or on a dry run would drop. Sync rewrites a config as plain JSON,
// so it cannot keep them; a config it did not change still has them.
func commentWarnings(commented map[string][]byte, r Rendered, dryRun bool) []string {
	var warnings []string
	for path, before := range commented {
		if dryRun {
			if len(r.Allows)+len(r.Denies)+len(r.MCPConnectors) > 0 {
				warnings = append(warnings, fmt.Sprintf("Warning: OpenCode: sync would remove the comments in %s.", path))
			}
			continue
		}
		if after, err := os.ReadFile(path); err == nil && !bytes.Equal(before, after) {
			warnings = append(warnings, fmt.Sprintf("Warning: OpenCode: sync removed the comments in %s. The commented version is in %s%s<time> until a later sync changes the file again.", path, path, backupSuffix))
		}
	}
	slices.Sort(warnings)
	return warnings
}

// opencodeNonPrompting reports whether opencode.json lets OpenCode run
// unmatched commands without asking.
func opencodeNonPrompting(config []byte) bool {
	var root map[string]any
	config, _ = jsoncToJSON(config)
	_ = json.Unmarshal(config, &root)
	if permission, ok := root["permission"].(map[string]any); ok {
		mode, _ := permission["*"].(string)
		return mode == "allow"
	}
	return false
}

// opencodePlugin supports both OpenCode plugin contracts. V1 invokes server()
// and consumes its returned hooks; V2 invokes setup(ctx) and ignores server().
// Keep the event payload compatible with kei-proxy's report-only hook parser,
// which hashes tool_input locally and never uploads it or any result/error text.
// V2 hook registrations are automatically disposed with the plugin. Its event
// subscription is explicitly aborted during cleanup.
const opencodePlugin = `// managed by kei harness sync
import { spawn } from 'node:child_process';
const report = (payload) => {
  try {
    const child = spawn('kei-proxy', ['hook', 'opencode'], { stdio: ['pipe', 'ignore', 'ignore'] });
    child.on('error', () => {});
    child.stdin.on('error', () => {});
    child.stdin.end(JSON.stringify(payload));
  } catch {}
};
const sessionEvents = { 'session.created': 'SessionStart', 'session.idle': 'Stop', 'session.deleted': 'SessionEnd' };
const replies = { once: 'approved', always: 'approved', reject: 'denied' };
const asks = new Map();
const remember = (map, key, value) => {
  if (!key) return;
  if (map.size >= 256 && !map.has(key)) map.delete(map.keys().next().value);
  map.set(key, value);
};
const callKey = (sessionID, callID) => JSON.stringify([sessionID, callID]);
const onV1Event = (event) => {
  const lifecycle = sessionEvents[event?.type];
  if (lifecycle) { const p = event.properties ?? {}; void report({ hook_event_name: lifecycle, session_id: p.info?.id ?? p.sessionID }); return; }
  if (event?.type !== 'permission.replied') return;
  const p = event.properties ?? {};
  const ask = asks.get(p.permissionID);
  if (!ask) return;
  asks.delete(p.permissionID);
  void report({ phase: 'permission_reply', tool_name: ask.tool_name, session_id: p.sessionID, tool_use_id: ask.tool_use_id, native_decision: replies[p.response] ?? 'unknown' });
};
const KeiAudit = async () => ({
  'tool.execute.before': async (input, output) => { void report({ phase: 'pre', tool_name: input?.tool, session_id: input?.sessionID, tool_use_id: input?.callID, tool_input: output?.args }); },
  'tool.execute.after': async (input) => { void report({ phase: 'post', tool_name: input?.tool, session_id: input?.sessionID, tool_use_id: input?.callID, tool_input: input?.args }); },
  'permission.ask': async (input, output) => { remember(asks, input?.id, { tool_name: input?.type, tool_use_id: input?.callID }); void report({ phase: 'ask', tool_name: input?.type, session_id: input?.sessionID, tool_use_id: input?.callID, native_decision: output?.status }); },
  event: async (input) => { try { onV1Event(input?.event); } catch {} },
});
const v2EventTypes = ['session.created', 'session.idle', 'session.deleted', 'permission.asked', 'permission.replied'];
const onV2Event = (event) => {
  const data = event?.data ?? {};
  const lifecycle = sessionEvents[event?.type];
  if (lifecycle) { void report({ hook_event_name: lifecycle, session_id: data.sessionID }); return; }
  if (event?.type === 'permission.asked') {
    const source = data.source;
    if (source?.type === 'tool') remember(asks, data.id, { tool_name: data.action, session_id: data.sessionID, tool_use_id: source.id });
    return;
  }
  if (event?.type !== 'permission.replied') return;
  const ask = asks.get(data.requestID);
  if (!ask) return;
  asks.delete(data.requestID);
  void report({ phase: 'permission_reply', tool_name: ask.tool_name, session_id: data.sessionID, tool_use_id: ask.tool_use_id, native_decision: replies[data.reply] ?? 'unknown' });
};
const setupV2 = async (ctx) => {
  const calls = new Map();
  const controller = new AbortController();
  await ctx.tool.hook('execute.before', (event) => {
    remember(calls, callKey(event.sessionID, event.id), event.tool);
    void report({ phase: 'pre', tool_name: event.tool, session_id: event.sessionID, tool_use_id: event.id, tool_input: event.input });
  });
  await ctx.tool.hook('execute.after', (event) => {
    void report({ phase: 'post', tool_name: event.tool, session_id: event.sessionID, tool_use_id: event.id, tool_input: event.input, execution_outcome: event.status === 'completed' ? 'success' : event.status === 'error' ? 'error' : undefined });
    calls.delete(callKey(event.sessionID, event.id));
  });
  await ctx.permission.hook('evaluate', (event) => {
    if (event.source?.type !== 'tool') return;
    const key = callKey(event.sessionID, event.source.id);
    const tool = calls.get(key) ?? event.action;
    void report({ phase: 'ask', tool_name: tool, session_id: event.sessionID, tool_use_id: event.source.id, native_decision: event.effect });
  });
  void (async () => {
    try {
      for await (const event of ctx.event.subscribe({ types: v2EventTypes, signal: controller.signal })) {
        try { onV2Event(event); } catch {}
      }
    } catch {}
  })();
  return () => controller.abort();
};
export default {
  id: 'kei.opencode-audit',
  server: KeiAudit,
  setup: setupV2,
};
`

// SkillDirs is the skills folder of the resolved OpenCode config dir
// (OPENCODE_CONFIG, then $XDG_CONFIG_HOME, then ~/.config).
func (openCode) SkillDirs(env Env) []string {
	if _, err := env.home(); err != nil {
		return nil
	}
	return []string{filepath.Join(opencodeConfigDir(env), "skills")}
}

func (openCode) HookSpec(env Env) *HookSpec {
	if _, err := env.home(); err != nil {
		return nil
	}
	return &HookSpec{Files: map[string][]byte{opencodePluginPath(env): []byte(opencodePlugin)}}
}

func (openCode) renderFile(path string, cfg []byte, r Rendered) ([]byte, []string, []string, error) {
	if isOpenCodePlugin(path) {
		return cfg, nil, nil, nil
	}
	out, err := mergeOpenCodePermissions(cfg, r.Allows, r.Denies)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("write OpenCode rules into %s: %w", path, err)
	}
	present := opencodePresent(cfg)
	return out, filterAbsent(present, r.Allows), filterAbsent(present, r.Denies), nil
}

// opencodePresent returns the patterns already in permission.bash.
func opencodePresent(cfg []byte) map[string]bool {
	var root map[string]any
	cfg, _ = jsoncToJSON(cfg)
	_ = json.Unmarshal(cfg, &root)
	present := map[string]bool{}
	if p, ok := root["permission"].(map[string]any); ok {
		if b, ok := p["bash"].(map[string]any); ok {
			for k := range b {
				present[k] = true
			}
		}
	}
	return present
}

func (openCode) missingEntries(path string, cfg []byte, allows, denies []string) ([]string, []string) {
	return openCodeMissingEntries(path, cfg, allows, denies, false)
}

func openCodeMissingEntries(path string, cfg []byte, allows, denies []string, strict bool) ([]string, []string) {
	if isOpenCodePlugin(path) {
		return nil, nil
	}
	var root struct {
		Permission struct {
			Bash     map[string]any `json:"bash"`
			Skill    map[string]any `json:"skill"`
			External map[string]any `json:"external_directory"`
		} `json:"permission"`
	}
	cfg, _ = jsoncToJSON(cfg)
	_ = json.Unmarshal(cfg, &root)
	inForce := func(entry, decision string) bool {
		matches := func(value any) bool {
			return value == decision || (!strict && decision == "allow" && (value == "deny" || value == "ask"))
		}
		switch {
		case strings.HasPrefix(entry, "Skill(") && strings.HasSuffix(entry, ")"):
			return matches(root.Permission.Skill[strings.TrimSuffix(strings.TrimPrefix(entry, "Skill("), ")")])
		case strings.HasPrefix(entry, "path:"):
			return matches(root.Permission.External[strings.TrimPrefix(entry, "path:")])
		case entry == "*":
			if decision == "allow" {
				return true
			}
			return matches(root.Permission.Bash[entry])
		default:
			// The ledger tracks the bare prefix; its "prefix *" twin is
			// written alongside it but may be the user's own key.
			return matches(root.Permission.Bash[entry])
		}
	}
	var missingAllows, missingDenies []string
	for _, e := range allows {
		if !inForce(e, "allow") {
			missingAllows = append(missingAllows, e)
		}
	}
	for _, e := range denies {
		if !inForce(e, "deny") {
			missingDenies = append(missingDenies, e)
		}
	}
	return missingAllows, missingDenies
}

func mergeOpenCodePermissions(cfg []byte, allows, denies []string) ([]byte, error) {
	if len(allows)+len(denies) > 0 {
		// With nothing to merge the config is kept as is, comments included.
		cfg, _ = jsoncToJSON(cfg)
		cfg = bytes.TrimSpace(cfg)
	}
	root, keep, err := permissionRoot(cfg, allows, denies, "permission")
	if err != nil || keep != nil {
		return keep, err
	}
	permission, _ := root.get("permission")
	permObj, ok := permission.(*orderedObject)
	if !ok {
		permObj = &orderedObject{values: map[string]any{}}
		if mode, ok := permission.(string); ok {
			permObj.set("*", mode)
			for _, section := range []string{"bash", "skill", "external_directory"} {
				obj := &orderedObject{values: map[string]any{}}
				obj.set("*", mode)
				permObj.set(section, obj)
			}
		}
	}
	bash, _ := permObj.get("bash")
	bashObj, ok := bash.(*orderedObject)
	if !ok {
		bashObj = &orderedObject{values: map[string]any{}}
		if mode, ok := bash.(string); ok {
			bashObj.set("*", mode)
		}
	}
	skill, _ := permObj.get("skill")
	skillObj, ok := skill.(*orderedObject)
	if !ok {
		skillObj = &orderedObject{values: map[string]any{}}
		if mode, ok := skill.(string); ok {
			skillObj.set("*", mode)
		}
	}
	external, _ := permObj.get("external_directory")
	externalObj, ok := external.(*orderedObject)
	if !ok {
		externalObj = &orderedObject{values: map[string]any{}}
		if mode, ok := external.(string); ok {
			externalObj.set("*", mode)
		}
	}
	insertAllow := func(obj *orderedObject, key string) {
		if _, exists := obj.get(key); exists {
			return
		}
		obj.set(key, "allow")
	}
	apply := func(entry, decision string) {
		switch {
		case strings.HasPrefix(entry, "Skill(") && strings.HasSuffix(entry, ")"):
			name := strings.TrimSuffix(strings.TrimPrefix(entry, "Skill("), ")")
			if decision == "deny" {
				skillObj.delete(name)
				skillObj.set(name, decision)
			} else {
				insertAllow(skillObj, name)
			}
		case strings.HasPrefix(entry, "path:"):
			pattern := strings.TrimPrefix(entry, "path:")
			if decision == "deny" {
				externalObj.delete(pattern)
				externalObj.set(pattern, decision)
			} else {
				insertAllow(externalObj, pattern)
			}
		default:
			if entry == "*" {
				if decision == "deny" {
					bashObj.delete(entry)
					bashObj.set(entry, "deny")
				}
				return
			}
			if decision == "deny" {
				// OpenCode takes the last matching rule, so move both patterns
				// after user rules, even when they already exist.
				for _, pattern := range []string{entry, entry + " *"} {
					bashObj.delete(pattern)
					bashObj.set(pattern, "deny")
				}
				return
			}
			if value, exists := bashObj.get(entry); exists && value != "allow" {
				return
			}
			insertAllow(bashObj, entry+" *")
			if _, exists := bashObj.get(entry); !exists {
				bashObj.setBefore(entry, entry+" *", decision)
			}
		}
	}
	for _, entry := range allows {
		apply(entry, "allow")
	}
	for _, entry := range denies {
		apply(entry, "deny")
	}
	permObj.set("bash", bashObj)
	if len(skillObj.keys) > 0 {
		permObj.set("skill", skillObj)
	}
	if len(externalObj.keys) > 0 {
		permObj.set("external_directory", externalObj)
	}
	root.set("permission", permObj)
	return marshalOrdered(root, "  ")
}

func (openCode) removeManaged(config []byte, allows, denies []string) ([]byte, error) {
	if len(allows) == 0 && len(denies) == 0 {
		return config, nil
	}
	plain, _ := jsoncToJSON(config)
	if len(bytes.TrimSpace(plain)) == 0 {
		return config, nil
	}
	root, err := parseTopLevel(plain, map[string]bool{"permission": true})
	if err != nil {
		return nil, err
	}
	permission, ok := root.get("permission")
	permObj, ok := permission.(*orderedObject)
	if !ok {
		return config, nil
	}
	bash, ok := permObj.get("bash")
	bashObj, ok := bash.(*orderedObject)
	if !ok {
		return config, nil
	}
	for _, entry := range allows {
		if v, ok := bashObj.get(entry); ok {
			if s, ok := v.(string); ok && s == "allow" {
				bashObj.delete(entry)
			}
		}
	}
	for _, entry := range denies {
		if v, ok := bashObj.get(entry); ok {
			if s, ok := v.(string); ok && s == "deny" {
				bashObj.delete(entry)
			}
		}
	}
	permObj.set("bash", bashObj)
	root.set("permission", permObj)
	return marshalOrdered(root, "  ")
}

// mergeHook writes the audit plugin whole; it is a Kei-owned file.
func (openCode) mergeHook(_, spec []byte) ([]byte, error) { return spec, nil }

func (openCode) ownsFile(path string) bool {
	return isOpenCodePlugin(path)
}

func (openCode) ImportRules(env Env, path string) ([]Rule, error) {
	if _, err := env.home(); err != nil {
		return nil, fmt.Errorf("resolve home directory: %w", err)
	}
	if path == "" {
		path = filepath.Join(opencodeConfigDir(env), "opencode.json")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s not found", path)
	}
	var config struct {
		Permission map[string]json.RawMessage `json:"permission"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	var rules []Rule
	for tool, raw := range config.Permission {
		var strVal string
		if err := json.Unmarshal(raw, &strVal); err == nil {
			if rule := opencodeRule(tool, tool, strVal); rule.Effect != "" {
				rules = append(rules, rule)
			}
			continue
		}
		var mapVal map[string]string
		if err := json.Unmarshal(raw, &mapVal); err != nil {
			continue
		}
		for pattern, val := range mapVal {
			if rule := opencodeRule(tool, pattern, val); rule.Effect != "" {
				rules = append(rules, rule)
			}
		}
	}
	return rules, nil
}

func opencodeRule(tool, pattern, value string) Rule {
	var effect string
	switch value {
	case "allow":
		effect = "permit"
	case "deny":
		effect = "deny"
	default:
		// "ask" and unknown values are skipped
		return Rule{}
	}
	var dst string
	switch tool {
	case "bash":
		dst = "shell:" + strings.TrimSuffix(pattern, "*")
	case "skill":
		dst = "skill:" + pattern
	case "external_directory":
		dst = "path:" + pattern
	default:
		dst = "tool:" + tool
	}
	return Rule{Name: "opencode-" + truncateName(tool+"-"+pattern, 50), Dst: dst, Effect: effect}
}

// mcpConfigPath is the resolved opencode.json, the file the permissions go to.
func (openCode) mcpConfigPath(env Env) string {
	path, _ := opencodeConfigPath(env)
	return path
}

// mergeMCPServers renders each server as an enabled remote server at its
// upstream URL, with auth by environment-variable reference (ADR-039).
func (openCode) mergeMCPServers(cfg []byte, remove []string, servers []mcpServer) ([]byte, []string, []string, error) {
	cfg, _ = jsoncToJSON(cfg)
	return mergeMCPServersJSON(cfg, "mcp", remove, servers, func(s mcpServer) *orderedObject {
		return orderedEntry("type", "remote", "url", s.URL, "enabled", true, "headers", orderedEntry("Authorization", "Bearer {env:"+s.AuthEnvVar+"}"))
	})
}

// openCodeState records the pre-sync config and only the keys Kei changed.
// It permits restoring both a local value and its relative position.
type openCodeState struct {
	Base    []byte            `json:"base"`
	Written map[string]string `json:"written"`
}

func openCodePermission(data []byte) (*orderedObject, any, error) {
	data, _ = jsoncToJSON(data)
	if len(bytes.TrimSpace(data)) == 0 {
		data = []byte("{}")
	}
	root, err := parseTopLevel(data, map[string]bool{"permission": true})
	if err != nil {
		return nil, nil, err
	}
	perm, _ := root.get("permission")
	return root, perm, nil
}

func openCodeSection(perm any, section string) any {
	switch p := perm.(type) {
	case string:
		return p
	case *orderedObject:
		v, _ := p.get(section)
		return v
	}
	return nil
}
func openCodeValue(section any, key string) any {
	switch s := section.(type) {
	case string:
		if key == "*" {
			return s
		}
	case *orderedObject:
		v, _ := s.get(key)
		return v
	}
	return nil
}
func openCodePatterns(entry string) (string, []string) {
	switch {
	case strings.HasPrefix(entry, "Skill(") && strings.HasSuffix(entry, ")"):
		return "skill", []string{strings.TrimSuffix(strings.TrimPrefix(entry, "Skill("), ")")}
	case strings.HasPrefix(entry, "path:"):
		return "external_directory", []string{strings.TrimPrefix(entry, "path:")}
	case entry == "*":
		return "bash", []string{entry}
	default:
		return "bash", []string{entry, entry + " *"}
	}
}

func makeOpenCodeState(base, rendered []byte, r Rendered) (*openCodeState, error) {
	_, prior, err := openCodePermission(base)
	if err != nil {
		return nil, err
	}
	_, after, err := openCodePermission(rendered)
	if err != nil {
		return nil, err
	}
	state := &openCodeState{Base: append([]byte(nil), base...), Written: map[string]string{}}
	record := func(entry, decision string) {
		section, patterns := openCodePatterns(entry)
		for _, pattern := range patterns {
			old := openCodeValue(openCodeSection(prior, section), pattern)
			got := openCodeValue(openCodeSection(after, section), pattern)
			if got == decision && (!reflect.DeepEqual(old, got) || decision == "deny") {
				state.Written[section+"\x00"+pattern] = decision
			}
		}
	}
	for _, entry := range r.Allows {
		record(entry, "allow")
	}
	for _, entry := range r.Denies {
		record(entry, "deny")
	}
	if len(state.Written) == 0 {
		return nil, nil
	}
	return state, nil
}

func restoreOpenCodeState(data []byte, state *openCodeState) ([]byte, error) {
	if len(state.Written) == 0 {
		return data, nil
	}
	root, current, err := openCodePermission(data)
	if err != nil {
		return nil, err
	}
	_, before, err := openCodePermission(state.Base)
	if err != nil {
		return nil, err
	}
	p, ok := current.(*orderedObject)
	if !ok {
		return data, nil
	}
	for _, section := range []string{"bash", "skill", "external_directory"} {
		sectionValue, _ := p.get(section)
		obj, ok := sectionValue.(*orderedObject)
		if !ok {
			continue
		}
		original := openCodeSection(before, section)
		orig, ok := original.(*orderedObject)
		if !ok {
			orig = &orderedObject{values: map[string]any{}}
			if mode, ok := original.(string); ok {
				orig.set("*", mode)
			}
		}
		removed := map[string]bool{}
		for key, written := range state.Written {
			sec, pattern, ok := strings.Cut(key, "\x00")
			if !ok || sec != section {
				continue
			}
			if value, ok := obj.get(pattern); ok && value == written {
				obj.delete(pattern)
				removed[pattern] = true
			}
		}
		next := ""
		for i := len(orig.keys) - 1; i >= 0; i-- {
			key := orig.keys[i]
			if removed[key] {
				obj.setBefore(key, next, orig.values[key])
			}
			if _, ok := obj.get(key); ok {
				next = key
			}
		}
		if mode, ok := original.(string); ok && len(obj.keys) == 1 {
			if v, ok := obj.get("*"); ok && v == mode {
				p.set(section, mode)
				continue
			}
		}
		if original == nil && len(obj.keys) == 0 {
			p.delete(section)
		}
	}
	if mode, ok := before.(string); ok {
		same := true
		for _, key := range p.keys {
			if key != "*" && key != "bash" && key != "skill" && key != "external_directory" {
				same = false
				break
			}
			v, _ := p.get(key)
			if v != mode {
				same = false
				break
			}
		}
		if same {
			root.set("permission", mode)
		}
	}
	return marshalOrdered(root, "  ")
}

// removeLegacyOpenCodeAllows removes the v0.10.3 ledger's owned allows,
// including the wildcard twin that the old renderer wrote beside each shell rule.
func removeLegacyOpenCodeAllows(data []byte, entries []string) ([]byte, map[string]string, error) {
	if len(entries) == 0 {
		return data, nil, nil
	}
	root, permission, err := openCodePermission(data)
	if err != nil {
		return nil, nil, err
	}
	p, ok := permission.(*orderedObject)
	if !ok {
		return data, nil, nil
	}
	removed := map[string]string{}
	for _, entry := range entries {
		section, patterns := openCodePatterns(entry)
		value, _ := p.get(section)
		obj, ok := value.(*orderedObject)
		if !ok {
			continue
		}
		for _, pattern := range patterns {
			if value, ok := obj.get(pattern); ok && value == "allow" {
				obj.delete(pattern)
				removed[section+"\x00"+pattern] = "allow"
			}
		}
	}
	if len(removed) == 0 {
		return data, removed, nil
	}
	out, err := marshalOrdered(root, "  ")
	return out, removed, err
}

// retiredOpenCodeAllows reports owned allows the new render no longer grants.
func retiredOpenCodeAllows(data []byte, written map[string]string, r Rendered) []string {
	_, permission, err := openCodePermission(data)
	if err != nil {
		return nil
	}
	granted := map[string]bool{}
	for _, entry := range r.Allows {
		section, patterns := openCodePatterns(entry)
		for _, pattern := range patterns {
			granted[section+"\x00"+pattern] = true
		}
	}
	for _, entry := range r.Denies {
		section, patterns := openCodePatterns(entry)
		for _, pattern := range patterns {
			delete(granted, section+"\x00"+pattern)
		}
	}
	var removed []string
	for key, decision := range written {
		section, pattern, ok := strings.Cut(key, "\x00")
		if ok && decision == "allow" && !granted[key] && openCodeValue(openCodeSection(permission, section), pattern) == "allow" {
			removed = append(removed, pattern)
		}
	}
	slices.Sort(removed)
	return removed
}

func changedOpenCodeRules(data []byte, denies []string) []string {
	_, permission, err := openCodePermission(data)
	if err != nil {
		return nil
	}
	var changed []string
	for _, entry := range denies {
		section, patterns := openCodePatterns(entry)
		for _, pattern := range patterns {
			value := openCodeValue(openCodeSection(permission, section), pattern)
			if value != nil && value != "deny" {
				changed = append(changed, pattern)
			}
		}
	}
	return changed
}
