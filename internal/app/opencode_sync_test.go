package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
func TestHarnessSyncOpencodeReportsUnparsableConfig(t *testing.T) {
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
	if code == 0 || !strings.Contains(stderr.String(), "harness sync: opencode: apply_failed") || !strings.Contains(stderr.String(), path) || !strings.Contains(stderr.String(), "invalid JSON") {
		t.Fatalf("exit=%d, want stable OpenCode failure; stderr=%q", code, stderr.String())
	}
	if data, _ := os.ReadFile(path); string(data) != `{"model": ` {
		t.Fatalf("unparsable config was rewritten: %q", data)
	}
}

func TestSyncSkipsUnsupportedCursorAndChecksOpenCode(t *testing.T) {
	root := t.TempDir()
	ocDir := filepath.Join(root, ".config", "opencode")
	dotDir := filepath.Join(root, "dotfiles")
	for _, p := range []string{ocDir, dotDir, filepath.Join(root, ".cursor")} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(dotDir, "opencode.json")
	if err := os.WriteFile(target, []byte("{ // synthetic\n \"permission\":{\"bash\":{\"helm upgrade\":\"allow\",\"helm upgrade *\":\"allow\",\"helm *\":\"allow\"}},\"unusual\":true}"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(ocDir, "opencode.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	env := harness.Env{Home: root, Getenv: func(string) string { return "" }, Getwd: func() (string, error) { return root, nil }}
	body := `{"schema":"kei.policy-bundle/v1","bundle_id":"b","bundle_version":1,"policy_revision":1,"audience":{"installation_id":"runtime-id","org_id":"org-id","workspace_id":"workspace-id"},"not_after":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `","harnesses":[],"policy_set":{"policies":[{"id":"p1","src_pattern":"*","dst_pattern":"shell:helm upgrade","effect":"deny","enabled":true},{"id":"p2","src_pattern":"*","dst_pattern":"shell:echo kei-e2e-deny","effect":"deny","enabled":true}]}}`
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		data := body
		if r.URL.Path == "/api/v1/runtime/whoami" {
			data = `{"id":"runtime-id","org_id":"org-id","platform":"cli"}`
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(data))}, nil
	})}
	cfg := runtimeConfig{ControlPlaneURL: "https://synthetic.invalid", RuntimeToken: "test"}
	var out, errout bytes.Buffer
	code := syncHarnessBundle(t.Context(), cfg, "", false, false, &out, &errout, client, harness.Default, env, time.Now)
	if code != 0 || !strings.Contains(out.String(), "cursor: not supported for these policies") {
		t.Errorf("sync exit=%d out=%s err=%s", code, out.String(), errout.String())
	}
	if !strings.Contains(out.String(), "OpenCode: changed local rule helm upgrade to deny") {
		t.Errorf("local change not named: %s", out.String())
	}
	if _, err := os.Stat(filepath.Join(root, ".cursor", "cli-config.json")); !os.IsNotExist(err) {
		t.Errorf("unsupported Cursor wrote a config: %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"echo kei-e2e-deny": "deny"`) {
		t.Errorf("new deny not written through symlink: %s", data)
	}
	out.Reset()
	errout.Reset()
	code = checkHarnessDrift(t.Context(), cfg, "", false, &out, &errout, client, harness.Default, env, time.Now)
	if code != 0 || !strings.Contains(out.String(), "opencode: in sync") || !strings.Contains(out.String(), "cursor: not supported for these policies") {
		t.Errorf("check exit=%d out=%s err=%s", code, out.String(), errout.String())
	}
	out.Reset()
	errout.Reset()
	if code := syncHarnessBundle(t.Context(), cfg, "cursor", false, false, &out, &errout, client, harness.Default, env, time.Now); code == 0 || !strings.Contains(errout.String(), "cursor: not_supported_for_policies") {
		t.Errorf("explicit cursor sync exit=%d stderr=%s", code, errout.String())
	}
	if _, err := os.Stat(filepath.Join(root, ".cursor", "cli-config.json")); !os.IsNotExist(err) {
		t.Errorf("explicit unsupported Cursor wrote config: %v", err)
	}
	out.Reset()
	errout.Reset()
	if code := checkHarnessDrift(t.Context(), cfg, "cursor", false, &out, &errout, client, harness.Default, env, time.Now); code != 0 || !strings.Contains(out.String(), "cursor: not supported for these policies") {
		t.Errorf("explicit cursor check exit=%d stderr=%s", code, errout.String())
	}
}

type failingSyntheticHarness struct{ harness.Harness }

func (f failingSyntheticHarness) Kind() string            { return "synthetic_failure" }
func (f failingSyntheticHarness) Detect(harness.Env) bool { return true }
func (f failingSyntheticHarness) Apply(context.Context, harness.Rendered, harness.ApplyOpts) (harness.Result, error) {
	return harness.Result{}, errors.New("sensitive synthetic detail")
}

func TestSyncContinuesAfterHarnessFailure(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".config", "opencode"), 0700); err != nil {
		t.Fatal(err)
	}
	env := harness.Env{Home: home, Getenv: func(string) string { return "" }}
	opencode, _ := harness.Default.Get("opencode")
	registry := harness.NewRegistry(failingSyntheticHarness{opencode}, opencode)
	body := `{"schema":"kei.policy-bundle/v1","bundle_id":"b","bundle_version":1,"policy_revision":1,"audience":{"installation_id":"runtime-id","org_id":"org-id","workspace_id":"workspace-id"},"not_after":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `","harnesses":[],"policy_set":{"policies":[]}}`
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		b := body
		if r.URL.Path == "/api/v1/runtime/whoami" {
			b = `{"id":"runtime-id","org_id":"org-id","platform":"cli"}`
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(b))}, nil
	})}
	var out, stderr bytes.Buffer
	code := syncHarnessBundle(t.Context(), runtimeConfig{ControlPlaneURL: "https://synthetic.invalid", RuntimeToken: "test"}, "", false, false, &out, &stderr, client, registry, env, time.Now)
	if code != 1 || !strings.Contains(stderr.String(), "harness sync: synthetic_failure: apply_failed") || strings.Contains(stderr.String(), "sensitive synthetic detail") {
		t.Errorf("exit=%d stderr=%q", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "opencode", "opencode.json")); err != nil {
		t.Errorf("later tool was not synced: %v", err)
	}
}

func TestUnsupportedCursorRemovesStaleAllow(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0700); err != nil {
		t.Fatal(err)
	}
	env := harness.Env{Home: home, Getenv: func(string) string { return "" }}
	version := 1
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		data := `{"id":"runtime-id","org_id":"org-id","platform":"cli"}`
		if req.URL.Path != "/api/v1/runtime/whoami" {
			policies := `{"id":"p","src_pattern":"*","dst_pattern":"shell:git","effect":"permit","enabled":true}`
			if version == 2 {
				policies = `{"id":"p","src_pattern":"*","dst_pattern":"shell:git","effect":"deny","enabled":true},{"id":"q","src_pattern":"*","dst_pattern":"shell:helm upgrade","effect":"deny","enabled":true}`
			}
			data = fmt.Sprintf(`{"schema":"kei.policy-bundle/v1","bundle_id":"b","bundle_version":%d,"policy_revision":%d,"audience":{"installation_id":"runtime-id","org_id":"org-id","workspace_id":"workspace-id"},"not_after":%q,"harnesses":[],"policy_set":{"policies":[%s]}}`, version, version, time.Now().Add(time.Hour).UTC().Format(time.RFC3339), policies)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(data))}, nil
	})}
	cfg := runtimeConfig{ControlPlaneURL: "https://synthetic.invalid", RuntimeToken: "test"}
	var out, errout bytes.Buffer
	if code := syncHarnessBundle(t.Context(), cfg, "cursor", false, false, &out, &errout, client, harness.Default, env, time.Now); code != 0 {
		t.Fatalf("initial sync=%d %s", code, errout.String())
	}
	version = 2
	out.Reset()
	errout.Reset()
	if code := checkHarnessDrift(t.Context(), cfg, "", true, &out, &errout, client, harness.Default, env, time.Now); code != 1 || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), "Shell(git:*)") {
		t.Errorf("json check exit=%d out=%s err=%s", code, out.String(), errout.String())
	}
	if os.Geteuid() != 0 {
		dir := filepath.Join(home, ".cursor")
		if err := os.Chmod(dir, 0500); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		errout.Reset()
		code := syncHarnessBundle(t.Context(), cfg, "", false, false, &out, &errout, client, harness.Default, env, time.Now)
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if code != 1 || !strings.Contains(out.String(), "Shell(git:*)") || !strings.Contains(out.String(), filepath.Join(dir, "cli-config.json")) || !strings.Contains(out.String(), "by hand") {
			t.Errorf("failed removal exit=%d out=%s err=%s", code, out.String(), errout.String())
		}
	}
	out.Reset()
	errout.Reset()
	if code := syncHarnessBundle(t.Context(), cfg, "", false, false, &out, &errout, client, harness.Default, env, time.Now); code != 0 || !strings.Contains(out.String(), "removed old allow rule Shell(git:*)") {
		t.Errorf("sync exit=%d out=%s err=%s", code, out.String(), errout.String())
	}
	out.Reset()
	errout.Reset()
	if code := checkHarnessDrift(t.Context(), cfg, "", true, &out, &errout, client, harness.Default, env, time.Now); code != 0 || !json.Valid(out.Bytes()) || strings.Contains(out.String(), "Shell(git:*)") {
		t.Errorf("clean check exit=%d out=%s err=%s", code, out.String(), errout.String())
	}
}

type renderFailSyntheticHarness struct{ harness.Harness }

func (f renderFailSyntheticHarness) Kind() string            { return "bad_render" }
func (f renderFailSyntheticHarness) Detect(harness.Env) bool { return true }
func (f renderFailSyntheticHarness) Render(harness.Bundle) (harness.Rendered, error) {
	return harness.Rendered{}, errors.New("sensitive synthetic policy")
}

func TestSyncReportsRenderAndHTTPFailuresAndContinues(t *testing.T) {
	home := t.TempDir()
	for _, dir := range []string{filepath.Join(home, ".config", "opencode"), filepath.Join(home, ".codex")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	env := harness.Env{Home: home, Getenv: func(string) string { return "" }}
	oc, _ := harness.Default.Get("opencode")
	codex, _ := harness.Default.Get("codex")
	reg := harness.NewRegistry(renderFailSyntheticHarness{oc}, oc, codex)
	body := `{"schema":"kei.policy-bundle/v1","bundle_id":"b","bundle_version":1,"policy_revision":1,"audience":{"installation_id":"runtime-id","org_id":"org-id","workspace_id":"workspace-id"},"not_after":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `","harnesses":[],"policy_set":{"policies":[]}}`
	reports := 0
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		status := 200
		data := body
		if req.URL.Path == "/api/v1/runtime/whoami" {
			data = `{"id":"runtime-id","org_id":"org-id","platform":"cli"}`
		}
		if req.URL.Path == "/api/v1/runtime/harnesses:reportSync" {
			reports++
			if reports == 1 {
				status = 503
				data = "sensitive response"
			}
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(data))}, nil
	})}
	var out, stderr bytes.Buffer
	code := syncHarnessBundle(t.Context(), runtimeConfig{ControlPlaneURL: "https://synthetic.invalid", RuntimeToken: "test"}, "", false, false, &out, &stderr, client, reg, env, time.Now)
	if code != 1 || reports != 2 || !strings.Contains(stderr.String(), "bad_render: render_failed:") || !strings.Contains(stderr.String(), "opencode: report_failed: HTTP 503") || strings.Contains(stderr.String(), "sensitive") {
		t.Fatalf("exit=%d reports=%d stderr=%q", code, reports, stderr.String())
	}
}

func TestSyncRegisteredReportFailureContinues(t *testing.T) {
	home := t.TempDir()
	for _, dir := range []string{filepath.Join(home, ".config", "opencode"), filepath.Join(home, ".codex")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	env := harness.Env{Home: home, Getenv: func(string) string { return "" }}
	oc, _ := harness.Default.Get("opencode")
	codex, _ := harness.Default.Get("codex")
	reg := harness.NewRegistry(oc, codex)
	body := `{"schema":"kei.policy-bundle/v1","bundle_id":"b","bundle_version":1,"policy_revision":1,"audience":{"installation_id":"runtime-id","org_id":"org-id","workspace_id":"workspace-id"},"not_after":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `","harness_match_semantics":"kei.harness-match/v1","harnesses":[{"agent_id":"agent-1","kind":"opencode"}],"policy_set":{"policies":[]}}`
	reports := 0
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		status := 200
		data := body
		if req.URL.Path == "/api/v1/runtime/whoami" {
			data = `{"id":"runtime-id","org_id":"org-id","platform":"cli"}`
		}
		if req.Method == http.MethodPatch {
			status = 403
			data = "sensitive response"
		}
		if req.URL.Path == "/api/v1/runtime/harnesses:reportSync" {
			reports++
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(data))}, nil
	})}
	var out, stderr bytes.Buffer
	code := syncHarnessBundle(t.Context(), runtimeConfig{ControlPlaneURL: "https://synthetic.invalid", RuntimeToken: "test"}, "", false, false, &out, &stderr, client, reg, env, time.Now)
	if code != 1 || reports != 1 || !strings.Contains(stderr.String(), "opencode: report_failed: HTTP 403") || strings.Contains(stderr.String(), "sensitive") {
		t.Fatalf("exit=%d reports=%d stderr=%q", code, reports, stderr.String())
	}
}

func TestSyncFailureDetailsExcludeSensitiveMessages(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{&os.PathError{Op: "open", Path: "/tmp/synthetic", Err: os.ErrPermission}, "/tmp/synthetic: permission denied"},
		{&syncReportStatusError{Status: 429}, "HTTP 429"},
		{errors.New("sensitive policy contents"), "operation failed"},
		{fmt.Errorf("wrapped: %w", context.DeadlineExceeded), "request timed out"},
	}
	for _, tc := range cases {
		got := safeSyncDetail(tc.err)
		if got != tc.want || strings.Contains(got, "sensitive") {
			t.Errorf("detail=%q want=%q", got, tc.want)
		}
	}
}

// These JSON ledgers and native stores use the shape written by v0.10.3.
func TestHarnessSyncV0103Upgrade(t *testing.T) {
	tests := []struct {
		name      string
		cursor    bool
		bundles   []string
		versions  []int
		wantDeny  bool
		keepAllow bool
	}{
		{name: "drop legacy allow", bundles: []string{`[]`}, versions: []int{2}},
		{name: "legacy allow becomes deny", bundles: []string{`[{"id":"p","src_pattern":"*","dst_pattern":"shell:lint","effect":"deny","enabled":true}]`}, versions: []int{2}, wantDeny: true},
		{name: "two policy changes", bundles: []string{`[{"id":"p","src_pattern":"*","dst_pattern":"shell:lint","effect":"permit","enabled":true}]`, `[{"id":"p","src_pattern":"*","dst_pattern":"shell:lint","effect":"deny","enabled":true}]`, `[]`}, versions: []int{2, 3, 4}},
		{name: "cursor old bundle", cursor: true, bundles: []string{`[{"id":"p","src_pattern":"*","dst_pattern":"shell:git","effect":"deny","enabled":true},{"id":"q","src_pattern":"*","dst_pattern":"shell:helm upgrade","effect":"deny","enabled":true}]`}, versions: []int{2}},
		{name: "cursor permitted allow", cursor: true, bundles: []string{`[{"id":"p","src_pattern":"*","dst_pattern":"shell:git","effect":"permit","enabled":true},{"id":"q","src_pattern":"*","dst_pattern":"shell:helm upgrade","effect":"deny","enabled":true}]`}, versions: []int{2}, keepAllow: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			env := harness.Env{Home: home, Getenv: func(string) string { return "" }, Getwd: func() (string, error) { return home, nil }}
			kind := "opencode"
			path := filepath.Join(home, ".config", "opencode", "opencode.json")
			config := `{"permission":{"bash":{"lint":"allow","lint *":"allow","usercmd":"allow"}}}`
			allow := "lint"
			if tc.cursor {
				kind = "cursor"
				path = filepath.Join(home, ".cursor", "cli-config.json")
				config = `{"permissions":{"allow":["Shell(git:*)","Shell(git:*)","Shell(usercmd:*)"],"deny":[]}}`
				allow = "Shell(git:*)"
			}
			ledgerPath := filepath.Join(home, ".config", "kei", "harness-sync", kind+".json")
			for _, dir := range []string{filepath.Dir(path), filepath.Dir(ledgerPath)} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(path, []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			// v0.10.3 keeps only the backup from its most recent write; it can
			// already contain the old managed allow after two earlier syncs.
			if tc.name == "two policy changes" {
				if err := os.WriteFile(path+".kei-backup-20261219T000000.000000000Z", []byte(config), 0600); err != nil {
					t.Fatal(err)
				}
			}
			expiry := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
			digest := sha256.Sum256([]byte(config))
			ledger := map[string]any{"harness_id": kind, "kind": kind, "bundle_version": 1, "bundle_digest": "sha256:" + strings.Repeat("a", 64), "not_after": expiry, "files": map[string]any{path: map[string]any{"hash": fmt.Sprintf("%x", digest), "content": []byte(config), "allow_entries": []string{allow}}}}
			data, err := json.Marshal(ledger)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(ledgerPath, data, 0600); err != nil {
				t.Fatal(err)
			}
			version := 1
			policies := `[]`
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				body := `{"id":"runtime-id","org_id":"org-id","platform":"cli"}`
				if req.URL.Path != "/api/v1/runtime/whoami" {
					body = fmt.Sprintf(`{"schema":"kei.policy-bundle/v1","bundle_id":"b","bundle_version":%d,"policy_revision":%d,"audience":{"installation_id":"runtime-id","org_id":"org-id","workspace_id":"workspace-id"},"not_after":%q,"harnesses":[],"policy_set":{"policies":%s}}`, version, version, expiry, policies)
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			cfg := runtimeConfig{ControlPlaneURL: "https://synthetic.invalid", RuntimeToken: "test"}
			for i := range tc.bundles {
				version, policies = tc.versions[i], tc.bundles[i]
				var first, firstLedger []byte
				for run := 0; run < 2; run++ {
					var out, errout bytes.Buffer
					code := syncHarnessBundle(t.Context(), cfg, "", false, false, &out, &errout, client, harness.Default, env, time.Now)
					if code != 0 {
						t.Errorf("version %d run %d exit=%d stderr=%s", version, run, code, errout.String())
						break
					}
					got, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					ledgerData, readErr := os.ReadFile(ledgerPath)
					if readErr != nil {
						t.Fatal(readErr)
					}
					if run == 0 {
						first, firstLedger = got, ledgerData
					} else if !bytes.Equal(first, got) || !bytes.Equal(firstLedger, ledgerData) || strings.Contains(out.String(), "removed old allow rule") {
						t.Errorf("version %d repeat changed config, ledger, or removal notices", version)
					}
					if tc.cursor {
						if strings.Contains(string(got), `"Shell(git:*)"`) != tc.keepAllow {
							t.Errorf("version %d cursor allow incorrect: %s", version, got)
						}
					} else if policies == `[]` {
						if strings.Contains(string(got), `"lint`) {
							t.Errorf("version %d legacy allow persisted: %s", version, got)
						}
					}
					if !strings.Contains(string(got), "usercmd") {
						t.Errorf("user rule lost: %s", got)
					}
					if tc.wantDeny && !strings.Contains(string(got), `"lint": "deny"`) {
						t.Errorf("deny missing: %s", got)
					}
					expectNotice := (tc.cursor && !tc.keepAllow) || (!tc.cursor && ((tc.name == "two policy changes" && version == 3) || (tc.name != "two policy changes" && version == 2)))
					if run == 0 && expectNotice && !strings.Contains(out.String(), "removed old allow rule") {
						t.Errorf("missing removal notice: %s", out.String())
					}
				}
				var out, errout bytes.Buffer
				if code := checkHarnessDrift(t.Context(), cfg, "", true, &out, &errout, client, harness.Default, env, time.Now); code != 0 {
					t.Errorf("version %d check exit=%d out=%s stderr=%s", version, code, out.String(), errout.String())
				}
			}
		})
	}
}

type checkFailSyntheticHarness struct{ harness.Harness }

func (f checkFailSyntheticHarness) Kind() string            { return "broken" }
func (f checkFailSyntheticHarness) Detect(harness.Env) bool { return true }
func (f checkFailSyntheticHarness) CheckDrift(harness.Env, harness.Rendered) (harness.Drift, error) {
	return harness.Drift{}, errors.New("synthetic detail")
}
func TestHarnessCheckReportsToolErrorsAndContinues(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".config", "opencode"), 0700); err != nil {
		t.Fatal(err)
	}
	env := harness.Env{Home: home, Getenv: func(string) string { return "" }}
	oc, _ := harness.Default.Get("opencode")
	reg := harness.NewRegistry(checkFailSyntheticHarness{oc}, renderFailSyntheticHarness{oc}, oc)
	body := `{"schema":"kei.policy-bundle/v1","bundle_id":"b","bundle_version":1,"policy_revision":1,"audience":{"installation_id":"runtime-id","org_id":"org-id","workspace_id":"workspace-id"},"not_after":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `","harnesses":[],"policy_set":{"policies":[]}}`
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		data := body
		if req.URL.Path == "/api/v1/runtime/whoami" {
			data = `{"id":"runtime-id","org_id":"org-id","platform":"cli"}`
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(data))}, nil
	})}
	var out, stderr bytes.Buffer
	code := checkHarnessDrift(t.Context(), runtimeConfig{ControlPlaneURL: "https://synthetic.invalid", RuntimeToken: "test"}, "", true, &out, &stderr, client, reg, env, time.Now)
	var report harness.DriftReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON: %s", out.String())
	}
	if code != 1 || len(report.Harnesses) != 3 || report.Harnesses[0].Kind != "broken" || report.Harnesses[0].Status != harness.DriftError || report.Harnesses[1].Kind != "bad_render" || report.Harnesses[1].Status != harness.DriftError || report.Harnesses[2].Kind != "opencode" {
		t.Fatalf("exit=%d report=%+v stderr=%s", code, report, stderr.String())
	}
}

func TestSyncedHarnessInvalidJSONNamesPathAndLine(t *testing.T) {
	for _, tc := range []struct{ kind, dir, file, entry string }{{"claude_code", ".claude", "settings.json", "Bash(git:*)"}, {"cursor", ".cursor", "cli-config.json", "Shell(git:*)"}} {
		t.Run(tc.kind, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, tc.dir, tc.file)
			ledgerPath := filepath.Join(home, ".config", "kei", "harness-sync", tc.kind+".json")
			for _, dir := range []string{filepath.Dir(path), filepath.Dir(ledgerPath)} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			broken := []byte("{\n INVALID_SECRET\n}")
			if err := os.WriteFile(path, broken, 0600); err != nil {
				t.Fatal(err)
			}
			ledger := map[string]any{"harness_id": tc.kind, "kind": tc.kind, "bundle_version": 1, "files": map[string]any{path: map[string]any{"content": []byte(`{}`), "allow_entries": []string{tc.entry}}}}
			data, _ := json.Marshal(ledger)
			if err := os.WriteFile(ledgerPath, data, 0600); err != nil {
				t.Fatal(err)
			}
			expiry := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
			body := fmt.Sprintf(`{"schema":"kei.policy-bundle/v1","bundle_id":"b","bundle_version":2,"policy_revision":2,"audience":{"installation_id":"runtime-id","org_id":"org-id","workspace_id":"workspace-id"},"not_after":%q,"harnesses":[],"policy_set":{"policies":[{"id":"p","src_pattern":"*","dst_pattern":"shell:git","effect":"deny","enabled":true}]}}`, expiry)
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				result := body
				if req.URL.Path == "/api/v1/runtime/whoami" {
					result = `{"id":"runtime-id","org_id":"org-id","platform":"cli"}`
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(result))}, nil
			})}
			env := harness.Env{Home: home, Getenv: func(string) string { return "" }}
			var out, stderr bytes.Buffer
			code := syncHarnessBundle(t.Context(), runtimeConfig{ControlPlaneURL: "https://synthetic.invalid", RuntimeToken: "test"}, tc.kind, false, false, &out, &stderr, client, harness.Default, env, time.Now)
			if code != 1 || !strings.Contains(stderr.String(), path) || !strings.Contains(stderr.String(), "invalid JSON at line 2") || strings.Contains(stderr.String(), "INVALID_SECRET") {
				t.Fatalf("exit=%d stderr=%q", code, stderr.String())
			}
		})
	}
}

func TestHarnessCheckNeverSyncedDoesNotTriggerSync(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".config", "opencode"), 0700); err != nil {
		t.Fatal(err)
	}
	env := harness.Env{Home: home, Getenv: func(string) string { return "" }}
	expiry := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	body := fmt.Sprintf(`{"schema":"kei.policy-bundle/v1","bundle_id":"b","bundle_version":1,"policy_revision":1,"audience":{"installation_id":"runtime-id","org_id":"org-id","workspace_id":"workspace-id"},"not_after":%q,"harnesses":[],"policy_set":{"policies":[{"id":"p","src_pattern":"*","dst_pattern":"shell:lint","effect":"deny","enabled":true}]}}`, expiry)
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		result := body
		if req.URL.Path == "/api/v1/runtime/whoami" {
			result = `{"id":"runtime-id","org_id":"org-id","platform":"cli"}`
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(result))}, nil
	})}
	var out, stderr bytes.Buffer
	code := checkHarnessDrift(t.Context(), runtimeConfig{ControlPlaneURL: "https://synthetic.invalid", RuntimeToken: "test"}, "", true, &out, &stderr, client, harness.Default, env, time.Now)
	var report harness.DriftReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if code != 0 || report.Drift || len(report.Harnesses) != 1 || report.Harnesses[0].Status != harness.DriftNotSynced {
		t.Fatalf("exit=%d report=%+v stderr=%s", code, report, stderr.String())
	}
}

func TestHarnessSyncUsesRememberedFolderInBackground(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("OPENCODE_CONFIG", "")
	xdg := filepath.Join(home, "custom")
	if err := os.MkdirAll(xdg, 0700); err != nil {
		t.Fatal(err)
	}
	defaultFile := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(defaultFile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(defaultFile, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if err := harness.RememberOpenCodeFolders(harness.Env{Home: home, Getenv: os.Getenv}, true); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	if err := harness.RememberOpenCodeFolders(harness.Env{Home: home, Getenv: os.Getenv}, false); err != nil {
		t.Fatal(err)
	}
	server := opencodeSyncServer(t)
	var out, stderr bytes.Buffer
	if code := syncHarnessBundle(t.Context(), runtimeConfig{ControlPlaneURL: server.URL, RuntimeToken: "synthetic"}, "opencode", false, false, &out, &stderr, server.Client(), harness.Default, harness.OSEnv(), time.Now); code != 0 {
		t.Fatalf("sync exit %d: %s", code, stderr.String())
	}
	data, err := os.ReadFile(filepath.Join(xdg, "opencode", "opencode.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "git push") {
		t.Fatal("custom target missing policy")
	}
	data, err = os.ReadFile(defaultFile)
	if err != nil || string(data) != "{}" {
		t.Fatalf("default changed: %q %v", data, err)
	}
}
