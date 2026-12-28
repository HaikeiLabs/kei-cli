package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const transcriptTestWorkspace = "11111111-1111-4111-8111-111111111111"
const transcriptTestSession = "22222222-2222-4222-8222-222222222222"
const transcriptTestOperation = "33333333-3333-4333-8333-333333333333"
const transcriptTestRequest = "44444444-4444-4444-8444-444444444444"

func transcriptTestConsole(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *memoryCredentialStore) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	t.Setenv("KEI_WEB_URL", server.URL)
	return server, &memoryCredentialStore{server: server.URL, token: testToken("org-1")}
}

func TestTranscriptsLeafHelpIsSuccessful(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runTranscriptsCommand([]string{"purge", "session", "--help"}, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, &memoryCredentialStore{})
	if code != 0 || !strings.Contains(stdout.String(), "SESSION_ID") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestTranscriptsStatusReadsWorkspaceSettings(t *testing.T) {
	server, store := transcriptTestConsole(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/organizations/org-1/workspaces/"+transcriptTestWorkspace+"/transcript-settings" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer "+testToken("org-1") {
			t.Error("authorization header missing")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"state":"enabled","capture_epoch":7,"enabled_by":"user-1"}`))
	})
	var stdout, stderr bytes.Buffer
	code := runTranscriptsCommand([]string{"status", "--workspace", transcriptTestWorkspace}, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	if code != 0 || !strings.Contains(stdout.String(), "Transcript capture: enabled") || !strings.Contains(stdout.String(), "Capture epoch: 7") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestTranscriptsDisableStatesThatHistoryRemains(t *testing.T) {
	server, store := transcriptTestConsole(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/organizations/org-1/workspaces/"+transcriptTestWorkspace+"/transcript-settings" {
			_, _ = w.Write([]byte(`{"state":"disabled","capture_epoch":7}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/organizations/org-1/workspaces" {
			_, _ = w.Write([]byte(`[{"id":"` + transcriptTestWorkspace + `","name":"Main"}]`))
			return
		}
		if r.Method != http.MethodPatch || r.URL.Path != "/api/v1/organizations/org-1/workspaces/"+transcriptTestWorkspace+"/transcript-settings" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if got := r.URL.Query().Get("update_mask"); got != "state" {
			t.Errorf("update_mask = %q", got)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["state"] != "disabled" {
			t.Errorf("body = %#v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"state":"disabled","capture_epoch":8}`))
	})
	var stdout, stderr bytes.Buffer
	code := runTranscriptsCommand([]string{"disable", "--workspace", transcriptTestWorkspace, "--confirm-workspace", "Main", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	if code != 0 || !strings.Contains(stderr.String(), "does not delete stored transcripts") || !strings.Contains(stdout.String(), "Stored transcripts were not deleted") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestTranscriptsEnableRequiresNoticeVersionAndSendsIt(t *testing.T) {
	server, store := transcriptTestConsole(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/organizations/org-1/workspaces/"+transcriptTestWorkspace+"/transcript-settings" {
			_, _ = w.Write([]byte(`{"state":"disabled","capture_epoch":1}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/organizations/org-1/workspaces" {
			_, _ = w.Write([]byte(`[{"id":"` + transcriptTestWorkspace + `","name":"Main"}]`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/organizations/org-1/feature-flags" {
			_, _ = w.Write([]byte(`{"flags":{"transcript_capture":true}}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/organizations/org-1/transcript-entitlement-projection" {
			_, _ = w.Write([]byte(`{"transcript_capture":true,"retention_days":90}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/organizations/org-1/audit-encryption-keys" {
			_, _ = w.Write([]byte(`{"audit_encryption_keys":[{"key_id":"managed-1","state":"active","kind":"kei_managed"}]}`))
			return
		}
		if r.Method != http.MethodPatch || r.URL.Query().Get("update_mask") != "state,terms_version" {
			t.Errorf("request = %s %s?%s", r.Method, r.URL.Path, r.URL.RawQuery)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["state"] != "enabled" || body["terms_version"] != "notice-v1" {
			t.Errorf("body = %#v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"state":"enabled","capture_epoch":9}`))
	})
	var stdout, stderr bytes.Buffer
	args := []string{"enable", "--workspace", transcriptTestWorkspace, "--confirm-workspace", "Main", "--terms-version", "notice-v1", "--yes"}
	code := runTranscriptsCommand(args, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	if code != 0 || !strings.Contains(stderr.String(), "recorded and encrypted") || !strings.Contains(stderr.String(), "Retention: 90 days") || !strings.Contains(stderr.String(), "Price: unavailable") || !strings.Contains(stdout.String(), "Transcript capture is enabled") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestTranscriptsEnableMismatchedWorkspaceConfirmationMakesNoWrite(t *testing.T) {
	requests := 0
	server, store := transcriptTestConsole(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/transcript-settings") {
			_, _ = w.Write([]byte(`{"state":"disabled"}`))
			return
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/workspaces") {
			_, _ = w.Write([]byte(`[{"id":"` + transcriptTestWorkspace + `","name":"Main"}]`))
			return
		}
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
	})
	var stdout, stderr bytes.Buffer
	args := []string{"enable", "--workspace", transcriptTestWorkspace, "--confirm-workspace", "Wrong", "--terms-version", "notice-v1", "--yes"}
	code := runTranscriptsCommand(args, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	if code != 2 || requests != 2 || !strings.Contains(stderr.String(), "confirmation mismatch") {
		t.Fatalf("exit=%d requests=%d stderr=%q", code, requests, stderr.String())
	}
}

func TestTranscriptsEnableRequiresNoticeVersion(t *testing.T) {
	var requests int
	server, store := transcriptTestConsole(t, func(w http.ResponseWriter, r *http.Request) { requests++ })
	var stdout, stderr bytes.Buffer
	code := runTranscriptsCommand([]string{"enable", "--workspace", transcriptTestWorkspace, "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	if code != 2 || requests != 0 || !strings.Contains(stderr.String(), "--terms-version") {
		t.Fatalf("exit=%d requests=%d stderr=%q", code, requests, stderr.String())
	}
}

func TestTranscriptsPurgeUsesTypedScopeAndRequestID(t *testing.T) {
	server, store := transcriptTestConsole(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/organizations/org-1/workspaces/"+transcriptTestWorkspace+"/sessions/"+transcriptTestSession+"/transcript:purge" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["request_id"] != transcriptTestRequest {
			t.Errorf("body = %#v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"` + transcriptTestOperation + `","state":"fenced"}`))
	})
	var stdout, stderr bytes.Buffer
	args := []string{"purge", "session", transcriptTestSession, "--workspace", transcriptTestWorkspace, "--request-id", transcriptTestRequest, "--confirm-scope", "session " + transcriptTestSession, "--yes"}
	code := runTranscriptsCommand(args, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	if code != 0 || !strings.Contains(stdout.String(), transcriptTestOperation) || !strings.Contains(stderr.String(), transcriptTestRequest) || !strings.Contains(stderr.String(), "cannot recall ciphertext already downloaded") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestTranscriptsPurgeRejectsMismatchedTypedScopeBeforeRequest(t *testing.T) {
	var requests int
	server, store := transcriptTestConsole(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
	})
	var stdout, stderr bytes.Buffer
	args := []string{"purge", "workspace", transcriptTestWorkspace, "--request-id", transcriptTestRequest, "--confirm-scope", "workspace wrong", "--yes"}
	code := runTranscriptsCommand(args, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	if code != 2 || requests != 0 || !strings.Contains(stderr.String(), "must exactly match") {
		t.Fatalf("exit=%d requests=%d stderr=%q", code, requests, stderr.String())
	}
}

func TestTranscriptsOrganizationPurgeSurfacesOwnerGate(t *testing.T) {
	server, store := transcriptTestConsole(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"code":403,"message":"organization owner is required","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"PERMISSION_DENIED"}]}}`, http.StatusForbidden)
	})
	var stdout, stderr bytes.Buffer
	args := []string{"purge", "organization", "--request-id", transcriptTestRequest, "--confirm-scope", "organization org-1", "--yes"}
	code := runTranscriptsCommand(args, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	if code != 1 || !strings.Contains(stderr.String(), "organization owner is required") || !strings.Contains(stderr.String(), "organization-wide purge additionally requires an organization owner") {
		t.Fatalf("exit=%d stderr=%q", code, stderr.String())
	}
}

func TestTranscriptsOperationReadsWorkspaceStatus(t *testing.T) {
	server, store := transcriptTestConsole(t, func(w http.ResponseWriter, r *http.Request) {
		want := "/api/v1/organizations/org-1/workspaces/" + transcriptTestWorkspace + "/operations/" + transcriptTestOperation
		if r.Method != http.MethodGet || r.URL.Path != want {
			t.Errorf("request = %s %s, want GET %s", r.Method, r.URL.Path, want)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"` + transcriptTestOperation + `","state":"verifying","metadata":{"verified_sessions":2}}`))
	})
	var stdout, stderr bytes.Buffer
	args := []string{"operation", "get", transcriptTestOperation, "--workspace", transcriptTestWorkspace}
	code := runTranscriptsCommand(args, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	if code != 0 || !strings.Contains(stdout.String(), "State: verifying") || !strings.Contains(stdout.String(), "verified_sessions") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}
