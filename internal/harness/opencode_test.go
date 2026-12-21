package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	policybundle "github.com/HaikeiLabs/kei-connector-contracts/bundle"
)

// No Kei-managed entries: an existing OpenCode config is left byte-for-byte
// untouched; a non-existent config is created as an empty object so Kei can
// put it under management.
func TestOpencodeRenderNoEntriesLeavesConfigUntouched(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	bundle := Bundle{Payload: policybundle.Payload{PolicySet: json.RawMessage(`{"policies":[]}`), Harnesses: []policybundle.Harness{{AgentID: "99999999-9999-9999-9999-999999999999", Kind: "opencode"}}}}
	id := "99999999-9999-9999-9999-999999999999"

	userCfg := []byte(`{"model":"anthropic/claude-sonnet","permission":{"bash":{"npm":"allow"}}}`)
	path := filepath.Join(t.TempDir(), ".config", "opencode", "opencode.json")
	got, err := renderNative("opencode", id, bundle, map[string][]byte{path: userCfg})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Files[path], userCfg) {
		t.Fatalf("config changed with no entries:\n%s", got.Files[path])
	}

	// When no config exists, a minimal empty object is rendered so sync
	// creates the file and puts it under Kei management.
	emptyPath := filepath.Join(t.TempDir(), ".config", "opencode", "opencode.json")
	got2, err := renderNative("opencode", id, bundle, map[string][]byte{emptyPath: nil})
	if err != nil {
		t.Fatal(err)
	}
	if string(got2.Files[emptyPath]) != "{}\n" {
		t.Fatalf("expected empty config, got:\n%s", got2.Files[emptyPath])
	}
}

// A user-defined "*" catch-all is preserved (never overridden); Kei-managed
// entries are still added alongside it.
func TestOpencodeRenderPreservesUserCatchAll(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	policySet := json.RawMessage(`{"policies":[{"id":"p1","src_pattern":"*","dst_pattern":"shell:git status","action":"permit","enabled":true}]}`)
	bundle := Bundle{Payload: policybundle.Payload{PolicySet: policySet, Harnesses: []policybundle.Harness{{AgentID: "99999999-9999-9999-9999-999999999999", Kind: "opencode"}}}}
	id := "99999999-9999-9999-9999-999999999999"
	userCfg := []byte(`{"permission":{"bash":{"*":"allow"}}}`)
	path := filepath.Join(t.TempDir(), ".config", "opencode", "opencode.json")
	got, err := renderNative("opencode", id, bundle, map[string][]byte{path: userCfg})
	if err != nil {
		t.Fatal(err)
	}
	out := string(got.Files[path])
	if !strings.Contains(out, `"*": "allow"`) {
		t.Fatalf("user catch-all not preserved:\n%s", out)
	}
	if !strings.Contains(out, `"git status": "allow"`) {
		t.Fatalf("managed entry missing:\n%s", out)
	}
}

// TestOpencodeConfigPath verifies that opencodeConfigPath resolves user
// configs in the correct XDG-aware order and ignores project configs.
func TestOpencodeConfigPath(t *testing.T) {
	type env struct{ name, value string }

	cases := []struct {
		name  string
		envs  []env
		chdir string   // relative to root
		files []string // relative to root; file content is irrelevant (empty)
		dirs  []string // relative to root; directories to create
		// wantPath is relative to root; empty means want default ~/.config/opencode/opencode.json
		wantPath   string
		wantExists bool
	}{
		{
			name:       "OPENCODE_CONFIG env var",
			envs:       []env{{"OPENCODE_CONFIG", "custom.json"}},
			files:      []string{"custom.json"},
			wantPath:   "custom.json",
			wantExists: true,
		},
		{
			name:       "OPENCODE_CONFIG missing file",
			envs:       []env{{"OPENCODE_CONFIG", "missing.json"}},
			wantPath:   "missing.json",
			wantExists: false,
		},
		{
			name:       "XDG_CONFIG_HOME opencode.json",
			envs:       []env{{"XDG_CONFIG_HOME", "xdgconf"}},
			dirs:       []string{"xdgconf/opencode"},
			files:      []string{"xdgconf/opencode/opencode.json"},
			wantPath:   "xdgconf/opencode/opencode.json",
			wantExists: true,
		},
		{
			name:       "XDG_CONFIG_HOME opencode.jsonc",
			envs:       []env{{"XDG_CONFIG_HOME", "xdgconf"}},
			dirs:       []string{"xdgconf/opencode"},
			files:      []string{"xdgconf/opencode/opencode.jsonc"},
			wantPath:   "xdgconf/opencode/opencode.jsonc",
			wantExists: true,
		},
		{
			name:       "XDG_CONFIG_HOME prefers json over jsonc",
			envs:       []env{{"XDG_CONFIG_HOME", "xdgconf"}},
			dirs:       []string{"xdgconf/opencode"},
			files:      []string{"xdgconf/opencode/opencode.json", "xdgconf/opencode/opencode.jsonc"},
			wantPath:   "xdgconf/opencode/opencode.json",
			wantExists: true,
		},
		{
			name:       "default HOME .config opencode.json",
			envs:       []env{},
			dirs:       []string{"home/.config/opencode"},
			files:      []string{"home/.config/opencode/opencode.json"},
			wantPath:   "home/.config/opencode/opencode.json",
			wantExists: true,
		},
		{
			name:       "default HOME .config opencode.jsonc",
			envs:       []env{},
			dirs:       []string{"home/.config/opencode"},
			files:      []string{"home/.config/opencode/opencode.jsonc"},
			wantPath:   "home/.config/opencode/opencode.jsonc",
			wantExists: true,
		},
		{
			name:       "project opencode.json is ignored",
			envs:       []env{},
			dirs:       []string{"project"},
			files:      []string{"project/opencode.json"},
			chdir:      "project",
			wantPath:   "",
			wantExists: false,
		},
		{
			name:       "project opencode.jsonc is ignored",
			envs:       []env{},
			dirs:       []string{"project"},
			files:      []string{"project/opencode.jsonc"},
			chdir:      "project",
			wantPath:   "",
			wantExists: false,
		},
		{
			name:       "project walk-up is ignored",
			envs:       []env{},
			dirs:       []string{"repo/subdir"},
			files:      []string{"repo/opencode.json"},
			chdir:      "repo/subdir",
			wantPath:   "",
			wantExists: false,
		},
		{
			name:       "XDG_CONFIG_HOME preferred over HOME default",
			envs:       []env{{"XDG_CONFIG_HOME", "xdgconf"}},
			dirs:       []string{"xdgconf/opencode", "home/.config/opencode"},
			files:      []string{"xdgconf/opencode/opencode.json", "home/.config/opencode/opencode.json"},
			wantPath:   "xdgconf/opencode/opencode.json",
			wantExists: true,
		},
		{
			name:       "OPENCODE_CONFIG overrides XDG and default",
			envs:       []env{{"OPENCODE_CONFIG", "override.json"}, {"XDG_CONFIG_HOME", "xdgconf"}},
			dirs:       []string{"xdgconf/opencode"},
			files:      []string{"override.json", "xdgconf/opencode/opencode.json"},
			wantPath:   "override.json",
			wantExists: true,
		},
		{
			name:       "no config exists returns default path",
			envs:       []env{},
			dirs:       []string{},
			wantPath:   "",
			wantExists: false,
		},
		{
			name:       "XDG_CONFIG_HOME set but no config returns XDG default path",
			envs:       []env{{"XDG_CONFIG_HOME", "xdgconf"}},
			dirs:       []string{"xdgconf/opencode"},
			wantPath:   "xdgconf/opencode/opencode.json",
			wantExists: false,
		},
		{
			name:       "project config is ignored when XDG and HOME have none",
			envs:       []env{{"XDG_CONFIG_HOME", "xdgconf"}},
			dirs:       []string{"xdgconf/opencode", "project"},
			files:      []string{"project/opencode.json"},
			chdir:      "project",
			wantPath:   "xdgconf/opencode/opencode.json",
			wantExists: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()

			for _, d := range tc.dirs {
				if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for _, f := range tc.files {
				dir := filepath.Dir(filepath.Join(root, f))
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, f), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}

			t.Setenv("HOME", filepath.Join(root, "home"))
			// Always clear XDG_CONFIG_HOME and OPENCODE_CONFIG first so no
			// system env leaks in; the test case override restores it.
			t.Setenv("XDG_CONFIG_HOME", "")
			t.Setenv("OPENCODE_CONFIG", "")
			for _, e := range tc.envs {
				t.Setenv(e.name, filepath.Join(root, e.value))
			}

			if tc.chdir != "" {
				t.Chdir(filepath.Join(root, tc.chdir))
			} else {
				t.Chdir(root)
			}

			got, exists := opencodeConfigPath(OSEnv())
			var want string
			if tc.wantPath != "" {
				want = filepath.Join(root, tc.wantPath)
			} else {
				// Default path when none exists
				want = filepath.Join(root, "home", ".config", "opencode", "opencode.json")
			}
			if got != want {
				t.Errorf("opencodeConfigPath(OSEnv()) path = %q, want %q", got, want)
			}
			if exists != tc.wantExists {
				t.Errorf("opencodeConfigPath(OSEnv()) exists = %v, want %v", exists, tc.wantExists)
			}
		})
	}
}

func TestOpencodeConfigDir(t *testing.T) {
	type env struct{ name, value string }

	cases := []struct {
		name string
		envs []env
		want func(root string) string
	}{
		{
			name: "OPENCODE_CONFIG sets dir",
			envs: []env{{"OPENCODE_CONFIG", "some/path/opencode.json"}},
			want: func(root string) string { return filepath.Join(root, "some", "path") },
		},
		{
			name: "XDG_CONFIG_HOME",
			envs: []env{{"XDG_CONFIG_HOME", "xdgconf"}},
			want: func(root string) string { return filepath.Join(root, "xdgconf", "opencode") },
		},
		{
			name: "HOME default",
			envs: []env{},
			want: func(root string) string { return filepath.Join(root, "home", ".config", "opencode") },
		},
		{
			name: "OPENCODE_CONFIG overrides XDG",
			envs: []env{{"OPENCODE_CONFIG", "override.json"}, {"XDG_CONFIG_HOME", "xdgconf"}},
			want: func(root string) string { return filepath.Dir(filepath.Join(root, "override.json")) },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HOME", filepath.Join(root, "home"))
			t.Setenv("XDG_CONFIG_HOME", "")
			t.Setenv("OPENCODE_CONFIG", "")
			for _, e := range tc.envs {
				t.Setenv(e.name, filepath.Join(root, e.value))
			}
			got := opencodeConfigDir(OSEnv())
			want := tc.want(root)
			if got != want {
				t.Errorf("opencodeConfigDir(OSEnv()) = %q, want %q", got, want)
			}
		})
	}
}

func TestOpencodeConfigName(t *testing.T) {
	names := opencodeConfigName()
	if len(names) < 2 {
		t.Fatalf("opencodeConfigName() = %v, want at least [opencode.json, opencode.jsonc]", names)
	}
	if names[0] != "opencode.json" {
		t.Errorf("opencodeConfigName()[0] = %q, want %q", names[0], "opencode.json")
	}
	if names[1] != "opencode.jsonc" {
		t.Errorf("opencodeConfigName()[1] = %q, want %q", names[1], "opencode.jsonc")
	}
}

// The rendered plugin must support both OpenCode hook contracts and forward
// only the fields kei-proxy's report-only parser needs. V2 result/error payloads
// and permission resources can contain customer content, so the plugin must not
// inspect or forward them.
func TestOpencodePluginForwardsParserFields(t *testing.T) {
	home := t.TempDir()
	spec := openCode{}.HookSpec(hermeticEnv(home, map[string]string{}))
	if spec == nil {
		t.Fatal("HookSpec returned nil")
	}
	path := filepath.Join(home, ".config", "opencode", "plugins", "kei-audit.js")
	plugin, ok := spec.Files[path]
	if !ok {
		t.Fatalf("plugin not installed at %s; files = %v", path, spec.Files)
	}
	js := string(plugin)

	for _, want := range []string{
		"import { spawn } from 'node:child_process'",
		"id: 'kei.opencode-audit'",
		"server: KeiAudit",
		"setup: setupV2",
		"'tool.execute.before': async (input, output)",
		"'tool.execute.after': async (input)",
		"'permission.ask': async (input, output)",
		"await ctx.tool.hook('execute.before'",
		"await ctx.tool.hook('execute.after'",
		"await ctx.permission.hook('evaluate'",
		"ctx.event.subscribe({ types: v2EventTypes, signal: controller.signal })",
		"tool_name: event.tool",
		"session_id: event.sessionID",
		"tool_use_id: event.id",
		"tool_input: event.input",
		"execution_outcome: event.status === 'completed' ? 'success' : event.status === 'error' ? 'error' : undefined",
		"session_id: data.sessionID",
		"tool_name: input?.tool",
		"session_id: input?.sessionID",
		"tool_use_id: input?.callID",
		"tool_input: output?.args",
		"tool_input: input?.args",
		"native_decision: event.effect",
		"native_decision: output?.status",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("plugin missing %q\n%s", want, js)
		}
	}
	// Never inspect tool results/errors or permission resources/metadata: these
	// may contain customer content and aren't needed for report-only events.
	for _, forbidden := range []string{"event.result", "event.error", "event.output", "data.resources", "data.metadata", "Bun.spawn"} {
		if strings.Contains(js, forbidden) {
			t.Errorf("plugin contains content-bearing access %q\n%s", forbidden, js)
		}
	}
	// Permission replies are bus events on both API versions, not hooks.
	if strings.Contains(js, "'permission.replied': async") {
		t.Errorf("plugin registers permission.replied as a hook\n%s", js)
	}
}

// TestOpencodePluginMatchesGolden pins the exact dual-version plugin, including
// the V2 hooks and event subscription that report lifecycle and permission replies.
func TestOpencodePluginMatchesGolden(t *testing.T) {
	home := t.TempDir()
	spec := openCode{}.HookSpec(hermeticEnv(home, map[string]string{}))
	got := spec.Files[filepath.Join(home, ".config", "opencode", "plugins", "kei-audit.js")]
	assertGolden(t, filepath.Join("testdata", "harness", "opencode.plugin.golden.js"), got)
}

// With no --file, import reads opencode.json from the env's config dir, which
// honours XDG_CONFIG_HOME.
func TestOpenCodeImportRulesDefaultsToEnvConfigDir(t *testing.T) {
	home := t.TempDir()
	xdg := filepath.Join(home, "xdg")
	if err := os.MkdirAll(filepath.Join(xdg, "opencode"), 0o700); err != nil {
		t.Fatal(err)
	}
	config := `{"permission":{"bash":{"git *":"allow","rm":"ask"},"webfetch":"deny"}}`
	if err := os.WriteFile(filepath.Join(xdg, "opencode", "opencode.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	rules, err := openCode{}.ImportRules(hermeticEnv(home, map[string]string{"XDG_CONFIG_HOME": xdg}), "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Rule{}
	for _, rule := range rules {
		got[rule.Dst] = rule
	}
	if len(got) != 2 || got["shell:git "].Effect != "permit" || got["tool:webfetch"].Effect != "deny" {
		t.Fatalf("rules = %+v", rules)
	}
}

func TestOpenCodeDenyOverridesAndOutranksLocalRules(t *testing.T) {
	cfg := []byte(`{"permission":{"bash":{"helm upgrade":"allow","helm upgrade *":"ask","helm *":"allow","echo safe":"deny"}}}`)
	got, err := mergeOpenCodePermissions(cfg, []string{"echo safe"}, []string{"helm upgrade", "echo kei-e2e-deny"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	for _, want := range []string{`"helm upgrade": "deny"`, `"helm upgrade *": "deny"`, `"echo kei-e2e-deny": "deny"`, `"echo safe": "deny"`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in %s", want, s)
		}
	}
	if strings.Index(s, `"helm *"`) > strings.Index(s, `"helm upgrade *"`) {
		t.Errorf("broad rule overrides deny: %s", s)
	}
}

func TestOpenCodeRestoresOverriddenRulesWhenPolicyRemoved(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(cfg), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(`{"permission":{"webfetch":"deny","bash":{"helm upgrade":"ask","helm upgrade *":"allow","helm *":"allow"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	env := Env{Home: home, Getenv: func(string) string { return "" }}
	var out bytes.Buffer
	apply := func(r Rendered) {
		t.Helper()
		if _, err := (openCode{}).Apply(context.Background(), r, ApplyOpts{Env: env, Out: &out, Now: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	apply(Rendered{BundleVersion: 1, Denies: []string{"helm upgrade"}})
	first, _ := os.ReadFile(cfg)
	apply(Rendered{BundleVersion: 1, Denies: []string{"helm upgrade"}})
	again, _ := os.ReadFile(cfg)
	if !bytes.Equal(first, again) {
		t.Errorf("repeat sync changed config: %s", again)
	}
	apply(Rendered{BundleVersion: 2})
	got, _ := os.ReadFile(cfg)
	for _, want := range []string{`"helm upgrade": "ask"`, `"helm upgrade *": "allow"`} {
		if !strings.Contains(string(got), want) {
			t.Errorf("missing restored %s: %s", want, got)
		}
	}
}

func TestOpenCodeLocalDenialDoesNotCauseDriftForKeiAllow(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(cfg), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(`{"permission":{"bash":{"git status":"ask"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	env := Env{Home: home, Getenv: func(string) string { return "" }}
	r := Rendered{BundleVersion: 1, Allows: []string{"git status"}}
	if _, err := (openCode{}).Apply(context.Background(), r, ApplyOpts{Env: env, Out: &bytes.Buffer{}, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	drift, err := CheckDrift(openCode{}, env, r)
	if err != nil {
		t.Fatal(err)
	}
	if drift.Status != DriftInSync {
		t.Fatalf("local restriction must remain in sync: %+v", drift)
	}
	got, _ := os.ReadFile(cfg)
	if strings.Contains(string(got), `"git status *": "allow"`) {
		t.Fatalf("wildcard weakens local ask: %s", got)
	}
}

func TestOpenCodeNonShellDenyWinsAndRestores(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(cfg), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(`{"permission":{"skill":{"demo":"allow","*":"allow"},"external_directory":{"/tmp/demo":"ask","*":"allow"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	env := Env{Home: home, Getenv: func(string) string { return "" }}
	apply := func(r Rendered) {
		t.Helper()
		if _, err := (openCode{}).Apply(context.Background(), r, ApplyOpts{Env: env, Out: &bytes.Buffer{}, Now: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	apply(Rendered{BundleVersion: 1, Denies: []string{"Skill(demo)", "path:/tmp/demo"}})
	data, _ := os.ReadFile(cfg)
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	p := doc["permission"].(map[string]any)
	if p["skill"].(map[string]any)["demo"] != "deny" || p["external_directory"].(map[string]any)["/tmp/demo"] != "deny" {
		t.Errorf("denies not applied: %s", data)
	}
	apply(Rendered{BundleVersion: 2})
	data, _ = os.ReadFile(cfg)
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	p = doc["permission"].(map[string]any)
	if p["skill"].(map[string]any)["demo"] != "allow" || p["external_directory"].(map[string]any)["/tmp/demo"] != "ask" {
		t.Errorf("local rules not restored: %s", data)
	}
}

func TestOpenCodeRemovesNewDenyAndWildcardWhenPolicyRemoved(t *testing.T) {
	home := t.TempDir()
	env := Env{Home: home, Getenv: func(string) string { return "" }}
	apply := func(r Rendered) {
		t.Helper()
		if _, err := (openCode{}).Apply(context.Background(), r, ApplyOpts{Env: env, Out: &bytes.Buffer{}, Now: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	apply(Rendered{BundleVersion: 1, Denies: []string{"newcmd"}})
	apply(Rendered{BundleVersion: 2})
	data, err := os.ReadFile(filepath.Join(home, ".config", "opencode", "opencode.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "newcmd") {
		t.Fatalf("removed policy left entries: %s", data)
	}
}

func TestOpenCodeCatchAllDenyOverridesAllow(t *testing.T) {
	cfg := []byte(`{"permission":{"bash":{"*":"allow","ls":"allow"}}}`)
	got, err := mergeOpenCodePermissions(cfg, nil, []string{"*"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	if !strings.Contains(s, `"*": "deny"`) || strings.Index(s, `"*": "deny"`) < strings.Index(s, `"ls": "allow"`) {
		t.Fatalf("catch-all deny did not win: %s", s)
	}
}

func TestOpenCodeAllowFollowsBroadLocalRule(t *testing.T) {
	cfg := []byte(`{"permission":{"bash":{"helm *":"deny"}}}`)
	got, err := mergeOpenCodePermissions(cfg, []string{"helm upgrade"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if i, j := strings.Index(string(got), `"helm upgrade *": "allow"`), strings.Index(string(got), `"helm *": "deny"`); i < 0 || i < j {
		t.Fatalf("Kei allow did not follow broad rule: %s", got)
	}
}

func TestOpenCodeScalarPermissionIsPreserved(t *testing.T) {
	cfg := []byte(`{"permission":"deny"}`)
	got, err := mergeOpenCodePermissions(cfg, []string{"helm upgrade"}, nil)
	if err == nil && !strings.Contains(string(got), `"*": "deny"`) {
		t.Fatalf("lost local deny: %s", got)
	}
}

func TestOpenCodePolicyHistoryEffectiveDecision(t *testing.T) {
	cases := []struct {
		name, config, section, command string
		histories                      []Rendered
		want                           []string
	}{
		{"allow after broad ask", `{"permission":{"bash":{"*":"ask"}}}`, "bash", "git status", []Rendered{{Allows: []string{"git status"}}}, []string{"allow"}},
		{"restore local order", `{"permission":{"bash":{"helm upgrade *":"allow","helm *":"deny"}}}`, "bash", "helm upgrade now", []Rendered{{Denies: []string{"helm upgrade"}}, {}}, []string{"deny", "deny"}},
		{"do not restore former Kei allow", `{"permission":{"bash":{}}}`, "bash", "helm upgrade now", []Rendered{{Allows: []string{"helm upgrade"}}, {Denies: []string{"helm upgrade"}}, {}}, []string{"allow", "deny", "ask"}},
		{"scalar bash", `{"permission":{"bash":"ask"}}`, "bash", "git status", []Rendered{{Allows: []string{"git status"}}, {}}, []string{"allow", "ask"}},
		{"scalar permission", `{"permission":"ask"}`, "bash", "git status", []Rendered{{Allows: []string{"git status"}}, {}}, []string{"allow", "ask"}},
		{"skill allow after ask", `{"permission":{"skill":{"*":"ask"}}}`, "skill", "demo", []Rendered{{Allows: []string{"Skill(demo)"}}, {}}, []string{"allow", "ask"}},
		{"external allow after ask", `{"permission":{"external_directory":{"/tmp/*":"ask"}}}`, "external_directory", "/tmp/demo", []Rendered{{Allows: []string{"path:/tmp/demo"}}, {}}, []string{"allow", "ask"}},
		{"skill scalar deny restored", `{"permission":{"skill":"deny"}}`, "skill", "demo", []Rendered{{Denies: []string{"Skill(*)"}}, {}}, []string{"deny", "deny"}},
		{"external scalar deny restored", `{"permission":{"external_directory":"deny"}}`, "external_directory", "demo", []Rendered{{Denies: []string{"path:*"}}, {}}, []string{"deny", "deny"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			cfg := filepath.Join(home, ".config", "opencode", "opencode.json")
			if err := os.MkdirAll(filepath.Dir(cfg), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cfg, []byte(tc.config), 0600); err != nil {
				t.Fatal(err)
			}
			env := Env{Home: home, Getenv: func(string) string { return "" }}
			for i, r := range tc.histories {
				r.BundleVersion = int64(i + 1)
				if _, err := (openCode{}).Apply(context.Background(), r, ApplyOpts{Env: env, Out: &bytes.Buffer{}, Now: time.Now()}); err != nil {
					t.Fatalf("step %d: %v", i, err)
				}
				data, err := os.ReadFile(cfg)
				if err != nil {
					t.Fatal(err)
				}
				root, err := parseTopLevel(data, map[string]bool{"permission": true})
				if err != nil {
					t.Fatal(err)
				}
				decision := "ask"
				p, _ := root.get("permission")
				switch perm := p.(type) {
				case string:
					decision = perm
				case *orderedObject:
					if v, ok := perm.get("*"); ok {
						decision, _ = v.(string)
					}
					b, _ := perm.get(tc.section)
					switch rules := b.(type) {
					case string:
						decision = rules
					case *orderedObject:
						for _, pattern := range rules.keys {
							if matched, _ := filepath.Match(pattern, tc.command); matched {
								decision, _ = rules.values[pattern].(string)
							}
						}
					}
				}
				if decision != tc.want[i] {
					t.Errorf("step %d decision=%q want=%q config=%s", i, decision, tc.want[i], data)
				}
				if d, err := CheckDrift(openCode{}, env, r); err != nil || d.Status != DriftInSync {
					t.Errorf("step %d drift=%+v err=%v", i, d, err)
				}
			}
		})
	}
}

func TestOpenCodeLegacyDenyRetainsUntrackedSecondaryRules(t *testing.T) {
	home := t.TempDir()
	env := Env{Home: home, Getenv: func(string) string { return "" }}
	path := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	original := []byte(`{"permission":{"bash":{"local":"ask"},"skill":{},"external_directory":{}}}`)
	managed := []byte(`{"permission":{"bash":{"local":"ask","helm upgrade":"deny","helm upgrade *":"deny"},"skill":{"demo":"deny"},"external_directory":{"/tmp/demo":"deny"}}}`)
	for file, data := range map[string][]byte{path: managed, path + backupSuffix + "20261219T000000.000000000Z": original} {
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	old := syncLedger{HarnessID: "opencode", Kind: "opencode", Bundle: 1, Files: map[string]fileLedger{path: {Content: managed, DenyEntries: []string{"helm upgrade", "Skill(demo)", "path:/tmp/demo"}}}}
	if err := writeLedger(ledgerPath(env, "opencode"), old); err != nil {
		t.Fatal(err)
	}
	if _, err := (openCode{}).Apply(context.Background(), Rendered{BundleVersion: 2}, ApplyOpts{Env: env, Out: &bytes.Buffer{}, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	for _, entry := range []string{`"helm upgrade *": "deny"`, `"demo": "deny"`} {
		if !strings.Contains(string(got), entry) {
			t.Errorf("untracked deny lost: %s", got)
		}
	}
	if !strings.Contains(string(got), `"local": "ask"`) {
		t.Errorf("local rule lost: %s", got)
	}
}

func TestOpenCodeRestoresScalarForms(t *testing.T) {
	for _, tc := range []struct {
		section string
		entry   string
	}{{"bash", "*"}, {"skill", "Skill(*)"}, {"external_directory", "path:*"}, {"", "git status"}} {
		t.Run(tc.section, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, ".config", "opencode", "opencode.json")
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			config := `{"permission":"deny"}`
			if tc.section != "" {
				config = fmt.Sprintf(`{"permission":{%q:"deny"}}`, tc.section)
			}
			if err := os.WriteFile(path, []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			env := Env{Home: home, Getenv: func(string) string { return "" }}
			for i, r := range []Rendered{{Denies: []string{tc.entry}}, {}} {
				r.BundleVersion = int64(i + 1)
				if _, err := (openCode{}).Apply(context.Background(), r, ApplyOpts{Env: env, Out: &bytes.Buffer{}, Now: time.Now()}); err != nil {
					t.Fatal(err)
				}
			}
			data, _ := os.ReadFile(path)
			var doc map[string]any
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			var value any = doc["permission"]
			if tc.section != "" {
				value = value.(map[string]any)[tc.section]
			}
			if value != "deny" {
				t.Fatalf("scalar not restored: %s", data)
			}
		})
	}
}

func TestOpenCodeRemoveLocalRestoresOriginalOrder(t *testing.T) {
	home := t.TempDir()
	env := Env{Home: home, Getenv: func(string) string { return "" }}
	path := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"permission":{"bash":{"helm upgrade *":"allow","helm *":"deny"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := (openCode{}).Apply(context.Background(), Rendered{BundleVersion: 1, Denies: []string{"helm upgrade"}}, ApplyOpts{Env: env, Out: &bytes.Buffer{}, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := NewRegistry(openCode{}).RemoveLocal(env, "opencode"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if a, b := strings.Index(string(data), `"helm upgrade *"`), strings.Index(string(data), `"helm *"`); a < 0 || b < 0 || a > b {
		t.Fatalf("original order not restored: %s", data)
	}
}

func TestOpenCodeDryRunNamesLocalChanges(t *testing.T) {
	home := t.TempDir()
	env := Env{Home: home, Getenv: func(string) string { return "" }}
	path := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	config := `{"permission":{"bash":{"git":"ask"}}}`
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := (openCode{}).Apply(context.Background(), Rendered{BundleVersion: 1, Denies: []string{"git"}}, ApplyOpts{Env: env, Out: &out, Now: time.Now(), DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "would change local rule git to deny") {
		t.Fatalf("missing preview: %s", out.String())
	}
	data, _ := os.ReadFile(path)
	if string(data) != config {
		t.Fatalf("dry-run changed config: %s", data)
	}
}

func TestOpenCodeScalarRootPreservesOtherToolDefaults(t *testing.T) {
	out, err := mergeOpenCodePermissions([]byte(`{"permission":"ask"}`), []string{"git"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Permission map[string]any `json:"permission"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Permission["*"] != "ask" {
		t.Fatalf("other tool defaults lost: %s", out)
	}
}

func TestOpenCodeInvalidJSONReportsOriginalLineWithoutValues(t *testing.T) {
	data := []byte("{\n// one\n// two\n// three\n// four\n\"model\": true,\n\"permission\": INVALID_SECRET\n}")
	_, _, _, err := (openCode{}).renderFile("/synthetic/opencode.json", data, Rendered{Denies: []string{"git"}})
	if err == nil {
		t.Fatal("expected parse error")
	}
	var safe *SyncFileError
	if !errors.As(syncFileError("/synthetic/opencode.json", data, err), &safe) {
		t.Fatal("missing safe error")
	}
	if safe.Detail != "invalid JSON at line 7" || strings.Contains(safe.Detail, "INVALID_SECRET") {
		t.Fatalf("detail=%q", safe.Detail)
	}
}

func TestOpenCodeLegacyLedgerPreservesUnprovenUserEntries(t *testing.T) {
	home := t.TempDir()
	env := Env{Home: home, Getenv: func(string) string { return "" }}
	path := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	original := []byte(`{"permission":{"bash":{"helm upgrade *":"deny"},"skill":{"demo":"deny"},"external_directory":{"/tmp/demo":"deny"}}}`)
	managed := []byte(`{"permission":{"bash":{"helm upgrade":"deny","helm upgrade *":"deny"},"skill":{"demo":"deny"},"external_directory":{"/tmp/demo":"deny"}}}`)
	for p, data := range map[string][]byte{path: managed, path + backupSuffix + "20261219T000000.000000000Z": original} {
		if err := os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	old := syncLedger{HarnessID: "opencode", Kind: "opencode", Bundle: 1, Files: map[string]fileLedger{path: {Content: managed, DenyEntries: []string{"helm upgrade", "Skill(demo)", "path:/tmp/demo"}}}}
	if err := writeLedger(ledgerPath(env, "opencode"), old); err != nil {
		t.Fatal(err)
	}
	if _, err := (openCode{}).Apply(context.Background(), Rendered{BundleVersion: 2}, ApplyOpts{Env: env, Out: &bytes.Buffer{}, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	for _, entry := range []string{`"helm upgrade *": "deny"`, `"demo": "deny"`, `"/tmp/demo": "deny"`} {
		if !strings.Contains(string(data), entry) {
			t.Errorf("user entry lost: %s", data)
		}
	}
}

func TestOpenCodeScalarOverrideNamesChangedRule(t *testing.T) {
	home := t.TempDir()
	env := Env{Home: home, Getenv: func(string) string { return "" }}
	path := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"permission":{"bash":"ask"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := (openCode{}).Apply(context.Background(), Rendered{BundleVersion: 1, Denies: []string{"*"}}, ApplyOpts{Env: env, Out: &out, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "OpenCode: changed local rule * to deny") {
		t.Fatalf("missing changed rule: %s", out.String())
	}
}

func TestOpenCodeLegacyAllowRemovedWithoutBackup(t *testing.T) {
	home := t.TempDir()
	env := Env{Home: home, Getenv: func(string) string { return "" }}
	path := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	managed := []byte(`{"permission":{"bash":{"helm upgrade":"allow","helm upgrade *":"allow"}}}`)
	if err := os.WriteFile(path, managed, 0600); err != nil {
		t.Fatal(err)
	}
	old := syncLedger{HarnessID: "opencode", Kind: "opencode", Bundle: 1, Files: map[string]fileLedger{path: {Content: managed, AllowEntries: []string{"helm upgrade"}}}}
	if err := writeLedger(ledgerPath(env, "opencode"), old); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := (openCode{}).Apply(context.Background(), Rendered{BundleVersion: 2, Denies: []string{"helm upgrade"}}, ApplyOpts{Env: env, Out: &out, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if strings.Contains(string(got), `"allow"`) || !strings.Contains(string(got), `"helm upgrade *": "deny"`) || !strings.Contains(out.String(), "removed old allow rule") {
		t.Fatalf("legacy allow was not replaced: %s; out=%s", got, out.String())
	}
}

func TestOpenCodeV0103SkillAndPathAllowsRetired(t *testing.T) {
	for _, tc := range []struct{ name, section, entry, pattern string }{{"skill", "skill", "Skill(lint)", "lint"}, {"path", "external_directory", "path:/tmp/lint", "/tmp/lint"}} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			env := Env{Home: home, Getenv: func(string) string { return "" }}
			path := filepath.Join(home, ".config", "opencode", "opencode.json")
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			config := fmt.Sprintf(`{"permission":{%q:{%q:"allow","user-rule":"allow"}}}`, tc.section, tc.pattern)
			if err := os.WriteFile(path, []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			legacy := syncLedger{HarnessID: "opencode", Kind: "opencode", Bundle: 1, Files: map[string]fileLedger{path: {Content: []byte(config), AllowEntries: []string{tc.entry}}}}
			if err := writeLedger(ledgerPath(env, "opencode"), legacy); err != nil {
				t.Fatal(err)
			}
			var first []byte
			for run := 0; run < 2; run++ {
				var out bytes.Buffer
				r := Rendered{BundleVersion: 2}
				if _, err := (openCode{}).Apply(context.Background(), r, ApplyOpts{Env: env, Out: &out, Now: time.Now()}); err != nil {
					t.Fatal(err)
				}
				data, _ := os.ReadFile(path)
				if run == 0 {
					first = data
					if !strings.Contains(out.String(), "removed old allow rule "+tc.pattern) {
						t.Fatalf("missing notice: %s", out.String())
					}
				} else if !bytes.Equal(first, data) {
					t.Fatalf("repeat changed config: %s", data)
				}
				if strings.Contains(string(data), `"`+tc.pattern+`"`) || !strings.Contains(string(data), "user-rule") {
					t.Fatalf("incorrect rules: %s", data)
				}
				if drift, err := CheckDrift(openCode{}, env, r); err != nil || drift.Status != DriftInSync {
					t.Fatalf("drift=%+v err=%v", drift, err)
				}
			}
		})
	}
}

func TestOpenCodeV0103ExpiredLedgerRemovesAllowAndWildcard(t *testing.T) {
	home := t.TempDir()
	env := Env{Home: home, Getenv: func(string) string { return "" }}
	path := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	config := []byte(`{"permission":{"bash":{"lint":"allow","lint *":"allow","usercmd":"allow"}}}`)
	if err := os.WriteFile(path, config, 0600); err != nil {
		t.Fatal(err)
	}
	legacy := syncLedger{HarnessID: "opencode", Kind: "opencode", Bundle: 1, NotAfter: time.Now().Add(-time.Hour), Files: map[string]fileLedger{path: {Content: config, AllowEntries: []string{"lint"}}}}
	if err := writeLedger(ledgerPath(env, "opencode"), legacy); err != nil {
		t.Fatal(err)
	}
	if err := NewRegistry(openCode{}).ExpireEntries(env, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if strings.Contains(string(got), "lint") || !strings.Contains(string(got), "usercmd") {
		t.Fatalf("wrong rules after expiry: %s", got)
	}
}

func TestOpenCodeCurrentLedgerExpiryRetainsDeniesAndUserAllows(t *testing.T) {
	home := t.TempDir()
	env := Env{Home: home, Getenv: func(string) string { return "" }}
	path := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"permission":{"bash":{"usercmd":"allow"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	r := Rendered{BundleVersion: 1, NotAfter: time.Now().Add(-time.Hour), Allows: []string{"lint"}, Denies: []string{"rm"}}
	if _, err := (openCode{}).Apply(context.Background(), r, ApplyOpts{Env: env, Out: &bytes.Buffer{}, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := NewRegistry(openCode{}).ExpireEntriesWithOutput(env, time.Now(), &out); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "lint") || !strings.Contains(string(data), `"rm": "deny"`) || !strings.Contains(string(data), `"usercmd": "allow"`) || !strings.Contains(out.String(), "removed old allow rule lint") {
		t.Fatalf("wrong expiry config: %s; out=%s", data, out.String())
	}
}

func TestExpiredToolFailureDoesNotStopOtherExpiry(t *testing.T) {
	home := t.TempDir()
	env := Env{Home: home, Getenv: func(string) string { return "" }}
	bad := filepath.Join(home, ".claude", "settings.json")
	good := filepath.Join(home, ".config", "opencode", "opencode.json")
	for _, path := range []string{bad, good} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(bad, []byte(`{"permissions":`), 0600); err != nil {
		t.Fatal(err)
	}
	config := []byte(`{"permission":{"bash":{"lint":"allow","lint *":"allow"}}}`)
	if err := os.WriteFile(good, config, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ kind, path, entry string }{{"claude_code", bad, "Bash(git:*)"}, {"opencode", good, "lint"}} {
		ledger := syncLedger{HarnessID: tc.kind, Kind: tc.kind, NotAfter: time.Now().Add(-time.Hour), Files: map[string]fileLedger{tc.path: {AllowEntries: []string{tc.entry}}}}
		if err := writeLedger(ledgerPath(env, tc.kind), ledger); err != nil {
			t.Fatal(err)
		}
	}
	if err := NewRegistry(claudeCode{}, openCode{}).ExpireEntries(env, time.Now()); err == nil {
		t.Error("expected error for malformed Claude file")
	}
	got, _ := os.ReadFile(good)
	if strings.Contains(string(got), "lint") {
		t.Fatalf("other tool not processed: %s", got)
	}
}

func TestOpenCodeExpiredAllowCanBeReadded(t *testing.T) {
	for _, current := range []bool{false, true} {
		t.Run(fmt.Sprint(current), func(t *testing.T) {
			home := t.TempDir()
			env := Env{Home: home, Getenv: func(string) string { return "" }}
			path := filepath.Join(home, ".config", "opencode", "opencode.json")
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			config := []byte(`{"permission":{"bash":{"lint":"allow","lint *":"allow"}}}`)
			if err := os.WriteFile(path, config, 0600); err != nil {
				t.Fatal(err)
			}
			record := fileLedger{Content: config, AllowEntries: []string{"lint"}}
			if current {
				record.OpenCodeState = &openCodeState{Base: []byte(`{}`), Written: map[string]string{"bash\x00lint": "allow", "bash\x00lint *": "allow"}}
			}
			ledger := syncLedger{HarnessID: "opencode", Kind: "opencode", NotAfter: time.Now().Add(-time.Hour), Files: map[string]fileLedger{path: record}}
			if err := writeLedger(ledgerPath(env, "opencode"), ledger); err != nil {
				t.Fatal(err)
			}
			reg := NewRegistry(openCode{})
			if err := reg.ExpireEntries(env, time.Now()); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, config, 0600); err != nil {
				t.Fatal(err)
			}
			if err := reg.ExpireEntries(env, time.Now()); err != nil {
				t.Fatal(err)
			}
			got, _ := os.ReadFile(path)
			if !bytes.Contains(got, []byte(`"lint":"allow"`)) {
				t.Fatalf("re-added allow removed: %s", got)
			}
			saved := readLedger(ledgerPath(env, "opencode"))
			if len(saved.Files[path].AllowEntries) != 0 {
				t.Fatalf("allow retained in ledger: %+v", saved.Files[path])
			}
		})
	}
}

func TestOpenCodeRemovedAllowsAreLoggedAndCanBeReadded(t *testing.T) {
	home := t.TempDir()
	env := Env{Home: home, Getenv: func(string) string { return "" }}
	path := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	config := []byte(`{"permission":{"bash":{"lint":"allow","lint *":"allow"}}}`)
	if err := os.WriteFile(path, config, 0600); err != nil {
		t.Fatal(err)
	}
	ledger := syncLedger{HarnessID: "opencode", Kind: "opencode", Bundle: 1, Files: map[string]fileLedger{path: {Content: config, AllowEntries: []string{"lint"}}}}
	if err := writeLedger(ledgerPath(env, "opencode"), ledger); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	r := Rendered{BundleVersion: 2}
	opts := ApplyOpts{Env: env, Out: &out, Now: time.Now()}
	if _, err := (openCode{}).Apply(context.Background(), r, opts); err != nil {
		t.Fatal(err)
	}
	log := RemovalLogPath(env)
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(log)
	if len(strings.Split(strings.TrimSpace(string(data)), "\n")) != 2 || info.Mode().Perm() != 0600 || !strings.Contains(string(data), `"lint"`) || !strings.Contains(string(data), `"lint *"`) || !strings.Contains(out.String(), log) || !strings.Contains(out.String(), "removed old allow rule lint;") || !strings.Contains(out.String(), "removed old allow rule lint *;") {
		t.Fatalf("log=%q mode=%o out=%s", data, info.Mode().Perm(), out.String())
	}
	if err := os.WriteFile(path, config, 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if _, err := (openCode{}).Apply(context.Background(), r, opts); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if !bytes.Contains(got, []byte(`"lint":"allow"`)) || strings.Contains(out.String(), "removed old allow") {
		t.Fatalf("re-added allow removed: %s; %s", got, out.String())
	}
}

func TestExpiredAllowCanBeReaddedInEveryTool(t *testing.T) {
	for _, tc := range []struct {
		h                    fileHarness
		dir, file, body, own string
	}{
		{claudeCode{}, ".claude", "settings.json", `{"permissions":{"allow":["Bash(lint:*)"]}}`, "Bash(lint:*)"},
		{cursor{}, ".cursor", "cli-config.json", `{"permissions":{"allow":["Shell(lint:*)"]}}`, "Shell(lint:*)"},
	} {
		t.Run(tc.h.Kind(), func(t *testing.T) {
			env := Env{Home: t.TempDir(), Getenv: func(string) string { return "" }}
			path := filepath.Join(env.Home, tc.dir, tc.file)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			ledger := syncLedger{HarnessID: tc.h.Kind(), Kind: tc.h.Kind(), NotAfter: time.Now().Add(-time.Hour), Files: map[string]fileLedger{path: {AllowEntries: []string{tc.own}}}}
			if err := writeLedger(ledgerPath(env, tc.h.Kind()), ledger); err != nil {
				t.Fatal(err)
			}
			for i, want := range []bool{false, true} {
				if err := os.WriteFile(path, []byte(tc.body), 0600); err != nil {
					t.Fatal(err)
				}
				if err := NewRegistry(tc.h).ExpireEntries(env, time.Now()); err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Contains(got, []byte(tc.own)) != want {
					t.Fatalf("expired sync %d: allow present = %v, want %v: %s", i+1, !want, want, got)
				}
			}
		})
	}
}

func TestBrokenMCPServersFileNamesPathAndLine(t *testing.T) {
	env := Env{Home: t.TempDir(), Getenv: func(string) string { return "" }}
	path := claudeCode{}.mcpConfigPath(env)
	if err := os.WriteFile(path, []byte("{\n INVALID_SECRET\n}"), 0600); err != nil {
		t.Fatal(err)
	}
	r := Rendered{BundleVersion: 1, MCPConnectors: []mcpServer{{Name: "docs", URL: "https://mcp.invalid"}}}
	_, err := claudeCode{}.Apply(context.Background(), r, ApplyOpts{Env: env, Out: io.Discard, Now: time.Now()})
	var file *SyncFileError
	if !errors.As(err, &file) || file.Path != path || file.Detail != "invalid JSON at line 2" {
		t.Fatalf("err=%v", err)
	}
}
