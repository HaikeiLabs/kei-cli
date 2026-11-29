package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HaikeiLabs/kei-cli/internal/updatecheck"
)

func writeRuntimeUpdateConfig(t *testing.T, baseURL string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".config", "kei.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	contents := fmt.Sprintf("control_plane_url: %q\nruntime_token: %q\nharness_url: %q\n", baseURL, "synthetic-runtime-token", "http://127.0.0.1:8088")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadRuntimeUpdateInstructionsAuthenticated(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/runtime/update-instructions" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer synthetic-runtime-token" {
			t.Errorf("authorization header missing")
		}
		_, _ = w.Write([]byte(`{"desired_runtime_release":"v1.2.3","runtime_update_mode":"notify","min_runtime_version":"v1.0.0","version_reporter_id":"primary-runtime"}`))
	}))
	defer server.Close()
	config := runtimeConfig{ControlPlaneURL: server.URL, RuntimeToken: "synthetic-runtime-token", HarnessURL: "http://127.0.0.1:8088"}
	got, err := readRuntimeUpdateInstructions(context.Background(), server.Client(), config)
	if err != nil {
		t.Fatal(err)
	}
	if got.DesiredRelease == nil || *got.DesiredRelease != "v1.2.3" || got.UpdateMode != "notify" || got.MinimumVersion == nil || *got.MinimumVersion != "v1.0.0" || got.VersionReporterID != "primary-runtime" {
		t.Fatalf("instructions = %+v", got)
	}
}

func TestRuntimeUpdateInspectionUsesProxyRuntimeVersions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"desired_runtime_release":"v1.2.3","runtime_update_mode":"report","min_runtime_version":"v1.0.0"}`))
	}))
	defer server.Close()
	writeRuntimeUpdateConfig(t, server.URL)
	oldResolve, oldLocal := resolveLatestRuntimeRelease, localProxyRuntimeVersion
	resolveLatestRuntimeRelease = func(*http.Client) (string, string, error) { return "1.4.0", "1.3.0", nil }
	localProxyRuntimeVersion = func() string { return "1.2.0" }
	t.Cleanup(func() { resolveLatestRuntimeRelease, localProxyRuntimeVersion = oldResolve, oldLocal })
	var stdout, stderr bytes.Buffer
	code := runRuntimeUpdateCommand([]string{"inspect"}, &stdout, &stderr, server.Client())
	if code != 0 {
		t.Fatalf("exit %d stderr %q", code, stderr.String())
	}
	for _, expected := range []string{"Minimum desired kei-proxy version: v1.2.3", "Current kei-proxy version: 1.2.0", "Latest bundled kei-proxy version: 1.3.0", "Minimum runtime version: v1.0.0", "Update mode: report"} {
		if !strings.Contains(stdout.String(), expected) {
			t.Errorf("output missing %q:\n%s", expected, stdout.String())
		}
	}
	if strings.Contains(stdout.String(), "apply") || strings.Contains(stdout.String(), "1.4.0") {
		t.Fatalf("inspection output exposes bundle/CLI release or implies an automatic apply: %s", stdout.String())
	}
}

func TestDesiredProxyVersionNoticeIsRateLimitedAndExplicit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"desired_runtime_release":"v0.2.0","runtime_update_mode":"notify"}`))
	}))
	defer server.Close()
	writeRuntimeUpdateConfig(t, server.URL)
	stubUpdateCheck(t, updatecheck.Versions{}, nil, "", nil)
	updateCheckStdoutTTY = func(any) bool { return true }
	oldResolve, oldLocal := resolveLatestRuntimeRelease, localProxyRuntimeVersion
	resolveLatestRuntimeRelease = func(*http.Client) (string, string, error) { return "0.3.0", "0.2.5", nil }
	localProxyRuntimeVersion = func() string { return "0.1.0" }
	t.Cleanup(func() { resolveLatestRuntimeRelease, localProxyRuntimeVersion = oldResolve, oldLocal })
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	finish := startDesiredReleaseNotice("bot", []string{"status"}, &stdout, &stderr, "9.9.9")
	finish()
	want := "Desired kei-proxy version 0.2.0 — apply explicitly with: kei upgrade apply --version 0.3.0"
	if !strings.Contains(stderr.String(), want) {
		t.Fatalf("notice = %q, want target and explicit apply command", stderr.String())
	}
	stderr.Reset()
	startDesiredReleaseNotice("bot", []string{"status"}, &stdout, &stderr, "9.9.9")()
	if stderr.Len() != 0 {
		t.Fatalf("second same-target notice was not throttled: %q", stderr.String())
	}
}

func TestDesiredReleaseNoticeIgnoresOldServer404(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	writeRuntimeUpdateConfig(t, server.URL)
	stubUpdateCheck(t, updatecheck.Versions{}, nil, "", nil)
	updateCheckStdoutTTY = func(any) bool { return true }
	var stdout, stderr bytes.Buffer
	startDesiredReleaseNotice("bot", []string{"status"}, &stdout, &stderr, "0.1.0")()
	if stderr.Len() != 0 {
		t.Fatalf("old server caused notice output or failure: %q", stderr.String())
	}
}

func TestRuntimeUpdateReportUsesServerDesignatedReporterAndRuntimeBearer(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer synthetic-runtime-token" {
			t.Errorf("runtime bearer missing")
		}
		switch r.URL.Path {
		case "/api/v1/runtime/update-instructions":
			if r.Method != http.MethodGet {
				t.Errorf("instructions method = %s", r.Method)
			}
			_, _ = w.Write([]byte(`{"desired_runtime_release":null,"runtime_update_mode":"report","version_reporter_id":"primary-runtime"}`))
		case "/api/v1/runtime:heartbeat":
			if r.Method != http.MethodPost {
				t.Errorf("report method = %s", r.Method)
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["version_reporter_id"] != "primary-runtime" || body["update_target_state"] != "failed" || body["update_error_code"] != "verification_failed" {
				t.Errorf("report body = %#v", body)
			}
			if len(body) != 3 {
				t.Errorf("report contains non-bounded fields: %#v", body)
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	config := runtimeConfig{ControlPlaneURL: server.URL, RuntimeToken: "synthetic-runtime-token", HarnessURL: "http://127.0.0.1:8088"}
	report := runtimeUpdateReport{UpdateTargetState: "failed", UpdateErrorCode: "verification_failed"}
	if err := reportRuntimeUpdateFromControlPlane(context.Background(), server.Client(), config, report); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("instructions/report calls = %d, want 2", calls)
	}
}

func TestRuntimeUpdateReportSkipsWhenServerHasNoDesignation(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/runtime/update-instructions" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"desired_runtime_release":null,"runtime_update_mode":"report"}`))
	}))
	defer server.Close()
	config := runtimeConfig{ControlPlaneURL: server.URL, RuntimeToken: "synthetic-runtime-token", HarnessURL: "http://127.0.0.1:8088"}
	if err := reportRuntimeUpdateFromControlPlane(context.Background(), server.Client(), config, runtimeUpdateReport{UpdateTargetState: "applied"}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("missing designation should only fetch instructions, got %d calls", calls)
	}
}

func TestLegacyReporterIDConfigIsIgnored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kei.yaml")
	contents := `control_plane_url: "https://runtime.example"
runtime_token: "token"
harness_url: "http://127.0.0.1:8088"
version_reporter_id: "stale-local-copy"
`
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := loadRuntimeConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveRuntimeConfig(path, config); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), "version_reporter_id") {
		t.Fatalf("legacy reporter ID was written back: %s", saved)
	}
}

func TestDesiredNoticeRateLimitExpiresAndResetsForNewTarget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notice.json")
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	if err := recordDesiredNotice(path, "1.2.3", now); err != nil {
		t.Fatal(err)
	}
	if desiredNoticeAllowed(path, "1.2.3", now.Add(time.Hour)) {
		t.Fatal("same target allowed before rate limit elapsed")
	}
	if !desiredNoticeAllowed(path, "1.2.3", now.Add(25*time.Hour)) {
		t.Fatal("same target remained throttled after a day")
	}
	if !desiredNoticeAllowed(path, "1.2.4", now.Add(time.Hour)) {
		t.Fatal("new desired target was throttled by prior target")
	}
	var state desiredNoticeState
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &state) != nil || state.Target != "1.2.3" {
		t.Fatalf("unexpected state: %+v err=%v", state, err)
	}
}
