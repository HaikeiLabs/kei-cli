package harness

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func syncOpenCode(t *testing.T, env Env, version int64, policies string) {
	t.Helper()
	r, err := openCode{}.Render(driftBundle(version, policies))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := (openCode{}).Apply(t.Context(), r, ApplyOpts{Env: env, Out: &out, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

// Rules written into one project's config stay managed when the next sync
// runs in another project: they follow the bundle and leave when it expires.
func TestOpenCodeSyncKeepsEarlierProjectManaged(t *testing.T) {
	home := t.TempDir()
	a, b := filepath.Join(home, "a"), filepath.Join(home, "b")
	for _, dir := range []string{a, b} {
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "opencode.json"), []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	envIn := func(dir string) Env {
		env := hermeticEnv(home, nil)
		env.Getwd = func() (string, error) { return dir, nil }
		return env
	}
	const ls = `{"id":"p1","src_pattern":"*","dst_pattern":"shell:ls","effect":"permit","enabled":true}`
	const push = `{"id":"p2","src_pattern":"*","dst_pattern":"shell:git push","effect":"deny","enabled":true}`
	syncOpenCode(t, envIn(a), 1, ls)
	syncOpenCode(t, envIn(b), 2, ls+","+push)

	for _, dir := range []string{a, b} {
		cfg, err := os.ReadFile(filepath.Join(dir, "opencode.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(cfg), `"ls": "allow"`) || !strings.Contains(string(cfg), `"git push": "deny"`) {
			t.Errorf("%s does not hold bundle 2:\n%s", dir, cfg)
		}
	}
	if err := Default.ExpireEntries(envIn(b), time.Now().Add(1000*time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{a, b} {
		cfg, _ := os.ReadFile(filepath.Join(dir, "opencode.json"))
		if strings.Contains(string(cfg), `"ls": "allow"`) {
			t.Errorf("%s keeps an expired allow:\n%s", dir, cfg)
		}
	}
	// A deleted project is forgotten, not recreated.
	if err := os.RemoveAll(a); err != nil {
		t.Fatal(err)
	}
	syncOpenCode(t, envIn(b), 3, push)
	if _, err := os.Stat(a); !os.IsNotExist(err) {
		t.Errorf("sync recreated the deleted project: %v", err)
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
