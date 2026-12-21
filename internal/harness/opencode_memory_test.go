package harness

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOpenCodeRememberedFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("OPENCODE_CONFIG", "")
	custom := filepath.Join(home, "custom")
	if err := os.MkdirAll(filepath.Join(custom, "opencode"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", custom)
	if err := RememberOpenCodeFolders(OSEnv(), true); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	got, _ := opencodeConfigPath(OSEnv())
	if want := filepath.Join(custom, "opencode", "opencode.json"); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestOpenCodeCustomTargetWithoutConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	old := filepath.Join(home, ".config", "opencode")
	if err := os.MkdirAll(old, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "opencode.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	custom := filepath.Join(home, "custom")
	env := Env{Home: home, Getenv: func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return custom
		}
		return ""
	}}
	got, _ := opencodeConfigPath(env)
	if want := filepath.Join(custom, "opencode", "opencode.json"); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestRememberOpenCodeFoldersLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	xdg := filepath.Join(home, "xdg")
	dir := filepath.Join(xdg, "opencode")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"XDG_CONFIG_HOME": xdg}
	env := Env{Home: home, Getenv: func(k string) string { return vars[k] }}
	if err := RememberOpenCodeFolders(env, true); err != nil {
		t.Fatal(err)
	}
	path := foldersPath(home)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	stat, _ := os.Stat(path)
	if stat.Mode().Perm() != 0600 {
		t.Fatalf("permissions %v", stat.Mode())
	}
	for _, value := range []string{"relative", filepath.Join(home, "missing")} {
		vars["XDG_CONFIG_HOME"] = value
		if err := RememberOpenCodeFolders(env, true); err != nil {
			t.Fatal(err)
		}
		after, _ := os.ReadFile(path)
		if string(after) != string(before) {
			t.Fatal("invalid value changed memory")
		}
	}
	vars["XDG_CONFIG_HOME"] = ""
	if err := RememberOpenCodeFolders(env, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "opencode.json")
	if err := os.WriteFile(cfg, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RememberOpenCodeFolders(env, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	if err := RememberOpenCodeFolders(env, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("memory not cleared: %v", err)
	}
}

func TestOpenCodeLedgerTracksFolders(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	a := filepath.Join(home, "a")
	b := filepath.Join(home, "b")
	current := a
	env := Env{Home: home, Getenv: func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return current
		}
		return ""
	}}
	apply := func(r Rendered) {
		t.Helper()
		if _, err := (openCode{}).Apply(context.Background(), r, ApplyOpts{Env: env, Out: io.Discard, Now: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	apply(Rendered{BundleVersion: 1, Allows: []string{"git status"}})
	current = b
	d, err := CheckDrift(openCode{}, env, Rendered{BundleVersion: 1, Allows: []string{"git status"}})
	if err != nil || !d.Drifted() {
		t.Fatalf("folder change: %+v %v", d, err)
	}
	apply(Rendered{BundleVersion: 1, Allows: []string{"git status"}})
	current = a
	d, err = CheckDrift(openCode{}, env, Rendered{BundleVersion: 1, Allows: []string{"git status"}})
	if err != nil || !d.Drifted() {
		t.Fatalf("return to previous folder: %+v %v", d, err)
	}
	apply(Rendered{BundleVersion: 2})
	data, err := os.ReadFile(filepath.Join(a, "opencode", "opencode.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "git status") {
		t.Fatalf("stale rule remains: %s", data)
	}
}

func TestOpenCodeMemoryResolution(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("OPENCODE_CONFIG", "")
	path := foldersPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	defaultPath := filepath.Join(home, ".config", "opencode", "opencode.json")
	for _, contents := range []string{"bad json", `{"version":1,"xdg_config_home":"relative"}`, `{"version":1,"xdg_config_home":"/definitely-nonexistent-kei-test"}`} {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		got, _ := opencodeConfigPath(OSEnv())
		if got != defaultPath {
			t.Fatalf("invalid memory resolved to %q", got)
		}
	}
	remembered := filepath.Join(home, "remembered")
	explicit := filepath.Join(home, "explicit")
	if err := os.MkdirAll(remembered, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(fmt.Sprintf(`{"version":1,"xdg_config_home":%q}`, remembered)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", "relative")
	got, _ := opencodeConfigPath(OSEnv())
	if got != filepath.Join(remembered, "opencode", "opencode.json") {
		t.Fatal(got)
	}
	t.Setenv("XDG_CONFIG_HOME", explicit)
	got, _ = opencodeConfigPath(OSEnv())
	if got != filepath.Join(explicit, "opencode", "opencode.json") {
		t.Fatal(got)
	}
}
