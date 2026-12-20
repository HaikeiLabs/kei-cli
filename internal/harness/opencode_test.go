package harness

import (
	"bytes"
	"context"
	"encoding/json"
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

// The rendered plugin must use OpenCode's real (input, output) hook
// signatures and forward the JSON keys kei-proxy's opencode hook parser reads
// (tool_name, session_id, tool_use_id, tool_input). With the old
// single-(event) form only the first argument was forwarded and tool_name was
// empty, so the parser dropped every event and no audit record was written
// (HAI-468).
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
		"export default {",
		"id: 'kei.opencode-audit'",
		"server: KeiAudit",
		"setup() {}",
		"'tool.execute.before': async (input, output)",
		"'tool.execute.after': async (input, output)",
		"'permission.ask': async (input, output)",
		"tool_name: input?.tool",
		"session_id: input?.sessionID",
		"tool_use_id: input?.callID",
		"tool_input: output?.args",
		"tool_input: input?.args",
		"native_decision: output?.status",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("plugin missing %q\n%s", want, js)
		}
	}
	// permission.replied is a bus event in @opencode-ai/plugin 1.19, not a
	// hook; it must not be registered as one.
	if strings.Contains(js, "'permission.replied': async") {
		t.Errorf("plugin registers permission.replied as a hook\n%s", js)
	}
}

// TestOpencodePluginMatchesGolden pins the exact plugin, including the event
// hook that reports session lifecycle and permission replies (HAI-497).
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

func TestOpenCodeAllowDoesNotOverrideBroadLocalDeny(t *testing.T) {
	cfg := []byte(`{"permission":{"bash":{"helm *":"deny"}}}`)
	got, err := mergeOpenCodePermissions(cfg, []string{"helm upgrade"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if i, j := strings.Index(string(got), `"helm upgrade *": "allow"`), strings.Index(string(got), `"helm *": "deny"`); i >= 0 && i > j {
		t.Fatalf("Kei allow overrode local deny: %s", got)
	}
}

func TestOpenCodeScalarPermissionIsPreserved(t *testing.T) {
	cfg := []byte(`{"permission":"deny"}`)
	got, err := mergeOpenCodePermissions(cfg, []string{"helm upgrade"}, nil)
	if err == nil && !strings.Contains(string(got), `"*": "deny"`) {
		t.Fatalf("lost local deny: %s", got)
	}
}
