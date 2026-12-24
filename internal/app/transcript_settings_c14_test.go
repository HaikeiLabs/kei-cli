package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestTranscriptsEnableWaitsForManagedKey(t *testing.T) {
	old := managedTranscriptKeyPollInterval
	managedTranscriptKeyPollInterval = time.Millisecond
	t.Cleanup(func() { managedTranscriptKeyPollInterval = old })
	calls := 0
	server, store := transcriptTestConsole(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet || r.URL.Query().Get("purpose") != "transcript" {
			t.Errorf("request = %s %s?%s", r.Method, r.URL.Path, r.URL.RawQuery)
		}
		if calls == 1 {
			_, _ = w.Write([]byte(`{"audit_encryption_keys":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"audit_encryption_keys":[{"key_id":"managed","kind":"kei_managed","state":"ACTIVE"}]}`))
	})
	api, ok := openTranscriptAPI("test", &bytes.Buffer{}, server.Client(), store)
	if !ok {
		t.Fatal("could not open fake API")
	}
	ready, err := waitForManagedTranscriptKey(api)
	if err != nil || !ready || calls != 2 {
		t.Fatalf("ready=%t calls=%d err=%v", ready, calls, err)
	}
}

func TestTranscriptsEnableFailsClosedWhenFlagIsOff(t *testing.T) {
	var paths []string
	server, store := transcriptTestConsole(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces/" + transcriptTestWorkspace + "/transcript-settings":
			_, _ = w.Write([]byte(`{"state":"disabled"}`))
		case "/api/v1/organizations/org-1/workspaces":
			_, _ = w.Write([]byte(`[{"id":"` + transcriptTestWorkspace + `","name":"Main"}]`))
		case "/api/v1/organizations/org-1/feature-flags":
			_, _ = w.Write([]byte(`{"flags":{"transcript_capture":false}}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	args := []string{"enable", "--workspace", transcriptTestWorkspace, "--confirm-workspace", "Main", "--terms-version", "notice-v1", "--yes"}
	code := runTranscriptsCommand(args, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	if code != 1 || !strings.Contains(stderr.String(), "feature flag is off") || len(paths) != 3 {
		t.Fatalf("exit=%d paths=%v stderr=%q", code, paths, stderr.String())
	}
}

func TestTranscriptsEnableWithoutKeiKeyNeedsDisclosureAndCustomerKey(t *testing.T) {
	const disclosure = "If you lose your keys, Kei cannot recover these transcripts."
	requests := 0
	server, store := transcriptTestConsole(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces/" + transcriptTestWorkspace + "/transcript-settings":
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(`{"state":"disabled"}`))
				return
			}
			if r.Method == http.MethodPatch {
				if r.URL.Query().Get("update_mask") != "state,terms_version,kei_key_enabled" {
					t.Errorf("update_mask = %q", r.URL.Query().Get("update_mask"))
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				if body["kei_key_enabled"] != false {
					t.Errorf("kei_key_enabled = %#v", body["kei_key_enabled"])
				}
				_, _ = w.Write([]byte(`{"state":"enabled","capture_epoch":2,"kei_key_enabled":false}`))
				return
			}
		case "/api/v1/organizations/org-1/workspaces":
			_, _ = w.Write([]byte(`[{"id":"` + transcriptTestWorkspace + `","name":"Main"}]`))
		case "/api/v1/organizations/org-1/feature-flags":
			_, _ = w.Write([]byte(`{"flags":{"transcript_capture":true}}`))
		case "/api/v1/organizations/org-1/transcript-entitlement-projection":
			_, _ = w.Write([]byte(`{"transcript_capture":true,"retention_days":30}`))
		case "/api/v1/organizations/org-1/audit-encryption-keys":
			_, _ = w.Write([]byte(`{"audit_encryption_keys":[{"key_id":"customer","kind":"customer","state":"active"}]}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	})
	base := []string{"enable", "--workspace", transcriptTestWorkspace, "--confirm-workspace", "Main", "--terms-version", "notice-v1", "--no-kei-key", "--confirm-key-disclosure", disclosure, "--yes"}
	var stdout, stderr bytes.Buffer
	code := runTranscriptsCommand(base, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	if code != 0 || !strings.Contains(stdout.String(), "Transcript capture is enabled") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	// The exact disclosure cannot be bypassed by --yes.
	requests = 0
	server2, store2 := transcriptTestConsole(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		if strings.HasSuffix(r.URL.Path, "/transcript-settings") {
			_, _ = w.Write([]byte(`{"state":"disabled"}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/workspaces") {
			_, _ = w.Write([]byte(`[{"id":"` + transcriptTestWorkspace + `","name":"Main"}]`))
			return
		}
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
	})
	bad := append([]string(nil), base...)
	bad[len(bad)-2] = "wrong"
	stdout.Reset()
	stderr.Reset()
	code = runTranscriptsCommand(bad, &stdout, &stderr, strings.NewReader(""), server2.Client(), store2)
	if code != 2 || requests != 2 || !strings.Contains(stderr.String(), "confirm-key-disclosure") {
		t.Fatalf("exit=%d requests=%d stderr=%q", code, requests, stderr.String())
	}
}
