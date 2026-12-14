package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HaikeiLabs/kei-cli/internal/harness"
)

// opencodeSyncServer serves a bundle that denies shell:git push to every harness.
func opencodeSyncServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/runtime/whoami" {
			_, _ = w.Write([]byte(`{"id":"runtime-id","org_id":"org-id","platform":"cli"}`))
			return
		}
		_, _ = w.Write([]byte(`{"schema":"kei.policy-bundle/v1","bundle_id":"b","bundle_version":1,"policy_revision":1,"audience":{"installation_id":"runtime-id","org_id":"org-id","workspace_id":"workspace-id"},"not_after":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `","harnesses":[],"policy_set":{"policies":[{"id":"p1","src_pattern":"*","dst_pattern":"shell:git push","effect":"deny","enabled":true}]}}`))
	}))
	t.Cleanup(server.Close)
	return server
}

// Sync writes Kei rules into the user config only: a project opencode.json(c)
// is never written, and when one exists sync warns that it can override the
// user config. A user opencode.jsonc is written in place; the user
// opencode.json is created when there is no config.
func TestHarnessSyncOpencodeWritesRulesIntoLoadedConfig(t *testing.T) {
	const userJSON = "home/.config/opencode/opencode.json"
	const plain = `{"model":"a/b"}`
	const commented = "{\n  // https://example.com is not a comment inside a string\n  \"model\": \"a//b\", /* keep */\n}\n"
	cases := []struct {
		name        string
		config      string // existing user config, relative to the root; empty for none
		project     string // existing project config, relative to the root; empty for none
		body        string
		want        string // config that must hold the rules
		model       string // the user's own setting, which must survive
		warn        bool   // the comments cannot be kept
		projectWarn bool   // the project config is named in a warning
	}{
		{name: "user opencode.jsonc only", config: "home/.config/opencode/opencode.jsonc", body: commented, want: "home/.config/opencode/opencode.jsonc", model: "a//b", warn: true},
		{name: "none creates user opencode.json", want: userJSON},
		{name: "project opencode.json only", project: "project/opencode.json", body: plain, want: userJSON, projectWarn: true},
		{name: "project opencode.jsonc only", project: "project/opencode.jsonc", body: commented, want: userJSON, projectWarn: true},
		{name: "user and project opencode.json", config: userJSON, project: "project/opencode.json", body: plain, want: userJSON, model: "a/b", projectWarn: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			home, project := filepath.Join(root, "home"), filepath.Join(root, "project")
			for _, dir := range []string{home, filepath.Join(project, ".git")} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for _, config := range []string{tc.config, tc.project} {
				if config == "" {
					continue
				}
				path := filepath.Join(root, config)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			env := harness.Env{Home: home, Getenv: func(string) string { return "" }, Getwd: func() (string, error) { return project, nil }}
			server := opencodeSyncServer(t)
			config := runtimeConfig{ControlPlaneURL: server.URL, RuntimeToken: "t"}

			var stdout, stderr bytes.Buffer
			if code := syncHarnessBundle(t.Context(), config, "opencode", false, false, &stdout, &stderr, server.Client(), harness.Default, env, time.Now); code != 0 {
				t.Fatalf("sync exit=%d stderr=%s", code, stderr.String())
			}

			path := filepath.Join(root, tc.want)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Model      string `json:"model"`
				Permission struct {
					Bash map[string]string `json:"bash"`
				} `json:"permission"`
			}
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatalf("%s is not JSON after sync: %v\n%s", tc.want, err, data)
			}
			if got.Permission.Bash["git push"] != "deny" || got.Permission.Bash["git push *"] != "deny" {
				t.Errorf("%s has no deny for git push:\n%s", tc.want, data)
			}
			if got.Model != tc.model {
				t.Errorf("model = %q, want %q", got.Model, tc.model)
			}
			if warned := strings.Contains(stderr.String(), path) && strings.Contains(stderr.String(), "comments"); warned != tc.warn {
				t.Errorf("comment warning = %v, want %v; stderr=%q", warned, tc.warn, stderr.String())
			}
			if tc.want != userJSON {
				if _, err := os.Stat(filepath.Join(root, userJSON)); err == nil {
					t.Errorf("sync also created %s", userJSON)
				}
			}

			// The project config is never written; sync prints exactly one
			// warning naming it.
			if tc.project != "" {
				projectPath := filepath.Join(root, tc.project)
				projectData, err := os.ReadFile(projectPath)
				if err != nil {
					t.Fatal(err)
				}
				if string(projectData) != tc.body {
					t.Errorf("sync rewrote %s:\n%s", tc.project, projectData)
				}
				named := 0
				for _, line := range strings.Split(stderr.String(), "\n") {
					if strings.Contains(line, projectPath) {
						named++
					}
				}
				if named != 1 || !tc.projectWarn {
					t.Errorf("project warning: %d lines name %s, want exactly one; stderr=%q", named, tc.project, stderr.String())
				}
				if tc.projectWarn && (!strings.Contains(stderr.String(), "Kei rules live in") || !strings.Contains(stderr.String(), "override")) {
					t.Errorf("project warning does not say the rules live in the user config and a project file can override them; stderr=%q", stderr.String())
				}
			}

			// The drift check must see the same file, or a bundle refresher
			// would never notice that the rules were removed.
			stdout.Reset()
			if code := checkHarnessDrift(t.Context(), config, "opencode", false, &stdout, &stderr, server.Client(), harness.Default, env, time.Now); code != 0 {
				t.Errorf("check after sync exit=%d: %s%s", code, stdout.String(), stderr.String())
			}
			if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
			stdout.Reset()
			if code := checkHarnessDrift(t.Context(), config, "opencode", false, &stdout, &stderr, server.Client(), harness.Default, env, time.Now); code != 1 {
				t.Errorf("check after the rules were removed exit=%d, want 1: %s", code, stdout.String())
			}
		})
	}
}

// A user config that cannot be parsed is left alone, and the error names it.
func TestHarnessSyncOpencodeNamesUnparsableConfig(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "home", ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"model": `), 0o600); err != nil {
		t.Fatal(err)
	}
	env := harness.Env{Home: filepath.Join(root, "home"), Getenv: func(string) string { return "" }, Getwd: func() (string, error) { return root, nil }}
	server := opencodeSyncServer(t)
	var stdout, stderr bytes.Buffer
	code := syncHarnessBundle(t.Context(), runtimeConfig{ControlPlaneURL: server.URL, RuntimeToken: "t"}, "opencode", false, false, &stdout, &stderr, server.Client(), harness.Default, env, time.Now)
	if code == 0 || !strings.Contains(stderr.String(), path) {
		t.Fatalf("exit=%d, want a failure naming %s; stderr=%q", code, path, stderr.String())
	}
	if data, _ := os.ReadFile(path); string(data) != `{"model": ` {
		t.Fatalf("unparsable config was rewritten: %q", data)
	}
}
