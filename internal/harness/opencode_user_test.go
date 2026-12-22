package harness

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func syncOpenCode(t *testing.T, env Env, version int64, policies string) (Result, string) {
	t.Helper()
	r, err := openCode{}.Render(driftBundle(version, policies))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	result, err := (openCode{}).Apply(t.Context(), r, ApplyOpts{Env: env, Out: &out, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	return result, out.String()
}

// Sync writes Kei rules into the user config only. A project opencode.json(c)
// is never written: the rules go to the user config, which sync creates when
// it is missing, and the project file keeps its bytes (owner decision
// 2026-12-14).
func TestOpenCodeSyncNeverWritesProjectConfig(t *testing.T) {
	for _, name := range []string{"opencode.json", "opencode.jsonc"} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			project := filepath.Join(home, "project")
			if err := os.MkdirAll(filepath.Join(project, ".git"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(project, name), []byte(`{}`), 0o600); err != nil {
				t.Fatal(err)
			}
			env := hermeticEnv(home, nil)
			env.Getwd = func() (string, error) { return project, nil }
			const push = `{"id":"p2","src_pattern":"*","dst_pattern":"shell:git push","effect":"deny","enabled":true}`
			syncOpenCode(t, env, 1, push)

			projectCfg, err := os.ReadFile(filepath.Join(project, name))
			if err != nil {
				t.Fatal(err)
			}
			if string(projectCfg) != "{}" {
				t.Errorf("sync wrote %s:\n%s", name, projectCfg)
			}
			userCfg, err := os.ReadFile(filepath.Join(home, ".config", "opencode", "opencode.json"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(userCfg), `"git push": "deny"`) {
				t.Errorf("user config has no deny:\n%s", userCfg)
			}
		})
	}
}

// When a project config exists, sync prints one warning naming it: Kei rules
// live in the user config, and a project file OpenCode loads later can
// override them.
func TestOpenCodeSyncWarnsAboutProjectConfig(t *testing.T) {
	home := t.TempDir()
	project := filepath.Join(home, "project")
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	projectCfg := filepath.Join(project, "opencode.json")
	if err := os.WriteFile(projectCfg, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	userCfg := filepath.Join(home, ".config", "opencode", "opencode.json")
	env := hermeticEnv(home, nil)
	env.Getwd = func() (string, error) { return project, nil }
	const push = `{"id":"p2","src_pattern":"*","dst_pattern":"shell:git push","effect":"deny","enabled":true}`
	result, _ := syncOpenCode(t, env, 1, push)

	var named []string
	for _, warning := range result.Warnings {
		if strings.Contains(warning, projectCfg) {
			named = append(named, warning)
		}
	}
	if len(named) != 1 {
		t.Fatalf("warnings naming %s = %v, want exactly one", projectCfg, result.Warnings)
	}
	if !strings.Contains(named[0], "Kei rules live in "+userCfg) {
		t.Errorf("warning does not say where the rules live: %q", named[0])
	}
	if !strings.Contains(named[0], "override") {
		t.Errorf("warning does not say a project file can override them: %q", named[0])
	}
}

// The user config is written wherever it resolves: OPENCODE_CONFIG (any
// name), $XDG_CONFIG_HOME/opencode, or ~/.config/opencode, as .json or .jsonc.
func TestOpenCodeSyncWritesUserConfig(t *testing.T) {
	const push = `{"id":"p2","src_pattern":"*","dst_pattern":"shell:git push","effect":"deny","enabled":true}`
	cases := []struct {
		name string
		vars map[string]string // relative to home
		file string            // relative to home
	}{
		{name: "OPENCODE_CONFIG json", vars: map[string]string{"OPENCODE_CONFIG": "cfg/custom.json"}, file: "cfg/custom.json"},
		{name: "OPENCODE_CONFIG jsonc", vars: map[string]string{"OPENCODE_CONFIG": "cfg/custom.jsonc"}, file: "cfg/custom.jsonc"},
		{name: "XDG opencode.json", vars: map[string]string{"XDG_CONFIG_HOME": "xdg"}, file: "xdg/opencode/opencode.json"},
		{name: "XDG opencode.jsonc", vars: map[string]string{"XDG_CONFIG_HOME": "xdg"}, file: "xdg/opencode/opencode.jsonc"},
		{name: "home opencode.json", file: ".config/opencode/opencode.json"},
		{name: "home opencode.jsonc", file: ".config/opencode/opencode.jsonc"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if err := os.MkdirAll(filepath.Join(home, filepath.Dir(tc.file)), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, tc.file), []byte(`{}`), 0o600); err != nil {
				t.Fatal(err)
			}
			vars := map[string]string{}
			for key, value := range tc.vars {
				vars[key] = filepath.Join(home, value)
			}
			env := hermeticEnv(home, vars)
			syncOpenCode(t, env, 1, push)
			cfg, err := os.ReadFile(filepath.Join(home, tc.file))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(cfg), `"git push": "deny"`) {
				t.Errorf("%s has no deny:\n%s", tc.file, cfg)
			}
		})
	}
}

// With OPENCODE_CONFIG the config has any name and the plugin sits beside it.
func TestOpenCodeSyncCustomConfigPath(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "cfg", "custom.json")
	env := hermeticEnv(home, map[string]string{"OPENCODE_CONFIG": path})
	const push = `{"id":"p2","src_pattern":"*","dst_pattern":"shell:git push","effect":"deny","enabled":true}`
	syncOpenCode(t, env, 1, push)
	syncOpenCode(t, env, 2, push)
	cfg, _ := os.ReadFile(path)
	if !strings.Contains(string(cfg), `"git push": "deny"`) {
		t.Errorf("config has no deny:\n%s", cfg)
	}
	plugin, _ := os.ReadFile(filepath.Join(home, "cfg", "plugins", "kei-audit.js"))
	if string(plugin) != opencodePlugin {
		t.Errorf("plugin changed:\n%s", plugin)
	}
}
