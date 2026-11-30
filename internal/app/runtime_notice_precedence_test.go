package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/HaikeiLabs/kei-cli/internal/updatecheck"
)

func runNoticeWithRuntimeInstructions(t *testing.T, instructions, currentProxy string) (string, *updateCheckStubs) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/runtime/update-instructions" {
			t.Errorf("unexpected request path %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(instructions))
	}))
	t.Cleanup(server.Close)
	stubs := stubUpdateCheck(t, updatecheck.Versions{Kei: "0.4.0", Proxy: "0.12.0"}, nil, currentProxy, nil)
	writeRuntimeUpdateConfig(t, server.URL)
	oldResolve, oldLocal := resolveLatestRuntimeRelease, localProxyRuntimeVersion
	resolveLatestRuntimeRelease = func(*http.Client) (string, string, error) { return "0.6.2", "0.12.0", nil }
	localProxyRuntimeVersion = func() string { return currentProxy }
	t.Cleanup(func() { resolveLatestRuntimeRelease, localProxyRuntimeVersion = oldResolve, oldLocal })
	return runUpdateNotice("bot", []string{"list"}, "0.3.7"), stubs
}

func TestNotifyTargetSuppressesDailyLatestNotice(t *testing.T) {
	got, stubs := runNoticeWithRuntimeInstructions(t, `{"desired_runtime_release":"0.10.0","runtime_update_mode":"notify"}`, "0.9.0")
	if !strings.Contains(got, "Desired kei-proxy version 0.10.0") || strings.Contains(got, "is available") {
		t.Fatalf("notifying target should be the only notice, got %q", got)
	}
	if state := updatecheck.ReadState(stubs.statePath); !state.NotifiedAt.IsZero() {
		t.Fatalf("suppressed latest notice was recorded as shown: %+v", state)
	}
}

func TestNotifyTargetAlreadySatisfiedSuppressesLatestNotice(t *testing.T) {
	got, stubs := runNoticeWithRuntimeInstructions(t, `{"desired_runtime_release":"0.10.0","runtime_update_mode":"notify"}`, "0.10.0")
	if got != "" {
		t.Fatalf("compliant runtime received an update notice: %q", got)
	}
	if state := updatecheck.ReadState(stubs.statePath); !state.NotifiedAt.IsZero() {
		t.Fatalf("suppressed latest notice was recorded as shown: %+v", state)
	}
}

func TestReportModeKeepsDailyLatestNotice(t *testing.T) {
	got, _ := runNoticeWithRuntimeInstructions(t, `{"desired_runtime_release":"0.10.0","runtime_update_mode":"report"}`, "0.9.0")
	want := "kei 0.4.0 is available (you have 0.3.7; kei-proxy 0.9.0 -> 0.12.0) — run kei upgrade\n"
	if got != want {
		t.Fatalf("report mode notice = %q, want %q", got, want)
	}
}

func TestNotifyWithoutDesiredTargetKeepsDailyLatestNotice(t *testing.T) {
	got, _ := runNoticeWithRuntimeInstructions(t, `{"desired_runtime_release":null,"runtime_update_mode":"notify"}`, "0.9.0")
	if !strings.Contains(got, "kei 0.4.0 is available") {
		t.Fatalf("no desired target should retain daily latest notice, got %q", got)
	}
}
