package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// An ephemeral bot is a job-scoped runtime, such as a CI runner, that
// heartbeats only while a job runs.

func TestBotUpdateSetsEphemeral(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		wantMask string
		wantBody map[string]any
		wantOut  string
	}{
		{
			name:     "positional installation, flag on",
			args:     []string{updateInstallationID, "--ephemeral"},
			wantMask: "ephemeral",
			wantBody: map[string]any{"ephemeral": true},
			wantOut:  "ephemeral",
		},
		{
			name:     "flag off",
			args:     []string{updateInstallationID, "--ephemeral=false"},
			wantMask: "ephemeral",
			wantBody: map[string]any{"ephemeral": false},
			wantOut:  "not ephemeral",
		},
		{
			name:     "name and flag together",
			args:     []string{"--installation", updateInstallationID, "--name", "CI runner", "--ephemeral"},
			wantMask: "display_name,ephemeral",
			wantBody: map[string]any{"display_name": "CI runner", "ephemeral": true},
			wantOut:  "CI runner",
		},
		{
			name:     "name only keeps the old request",
			args:     []string{updateInstallationID, "--name", "Renamed"},
			wantMask: "display_name",
			wantBody: map[string]any{"display_name": "Renamed"},
			wantOut:  "Renamed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr, calls := runBotUpdateTest(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPatch || r.URL.Path != "/api/v1/organizations/org-1/runtime-installations/"+updateInstallationID {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
				}
				if got := r.URL.Query().Get("update_mask"); got != tc.wantMask {
					t.Errorf("update_mask = %q, want %q", got, tc.wantMask)
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				if len(body) != len(tc.wantBody) {
					t.Errorf("body = %v, want %v", body, tc.wantBody)
				}
				for key, want := range tc.wantBody {
					if body[key] != want {
						t.Errorf("body[%s] = %v, want %v", key, body[key], want)
					}
				}
				_, _ = w.Write([]byte(`{"id":"` + updateInstallationID + `"}`))
			}, tc.args...)
			if code != 0 || stderr != "" || calls != 1 {
				t.Fatalf("code=%d stderr=%q calls=%d", code, stderr, calls)
			}
			if !strings.Contains(stdout, tc.wantOut) {
				t.Fatalf("stdout = %q, want it to mention %q", stdout, tc.wantOut)
			}
		})
	}
}

func TestBotUpdateEphemeralValidatesBeforeRequest(t *testing.T) {
	for _, args := range [][]string{
		{updateInstallationID},
		{"not-a-uuid", "--ephemeral"},
		{updateInstallationID, "--installation", "00000000-0000-4000-8000-000000000043", "--ephemeral"},
		{updateInstallationID, "extra", "--ephemeral"},
	} {
		code, _, stderr, calls := runBotUpdateTest(t, func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected request %s", r.URL)
		}, args...)
		if code != 2 || stderr == "" || calls != 0 {
			t.Errorf("args=%v code=%d stderr=%q calls=%d, want validation failure without request", args, code, stderr, calls)
		}
	}
}

func TestBotListShowsEphemeral(t *testing.T) {
	body := `{"runtime_installations":[` +
		`{"id":"inst-ci","workspace_ids":[],"platform":"cli","display_name":"Sandbox E2E","status":"active","ephemeral":true,"created_at":"2026-01-01T00:00:00Z"},` +
		`{"id":"inst-desk","workspace_ids":[],"platform":"cli","display_name":"Laptop","status":"active","ephemeral":false,"created_at":"2026-01-01T00:00:00Z"}` +
		`],"next_page_token":""}`
	handler := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }

	code, stdout, stderr, _ := runBotListTest(t, handler)
	if code != 0 || stderr != "" {
		t.Fatalf("code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "EPHEMERAL") {
		t.Fatalf("table has no EPHEMERAL column: %s", stdout)
	}
	for _, line := range strings.Split(stdout, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "inst-ci":
			if !strings.Contains(line, " yes ") {
				t.Errorf("ephemeral row does not say yes: %q", line)
			}
		case "inst-desk":
			if !strings.Contains(line, " no ") {
				t.Errorf("non-ephemeral row does not say no: %q", line)
			}
		}
	}

	code, stdout, _, _ = runBotListTest(t, handler, "--json")
	if code != 0 || !strings.Contains(stdout, `"ephemeral": true`) || !strings.Contains(stdout, `"ephemeral": false`) {
		t.Fatalf("JSON output missing ephemeral: code=%d %s", code, stdout)
	}
}

func TestBotStatusShowsEphemeral(t *testing.T) {
	installationID := "12345678-1234-1234-1234-123456789012"
	store := &memoryCredentialStore{token: testCLIToken}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"` + installationID + `","platform":"cli","status":"active","binding_status":"verified","ephemeral":true}`))
	}))
	defer server.Close()
	t.Setenv("KEI_WEB_URL", server.URL)
	store.server = server.URL
	var stdout, stderr bytes.Buffer
	if code := runBotStatusCommand([]string{"--installation", installationID}, &stdout, &stderr, server.Client(), store); code != 0 {
		t.Fatalf("status exit = %d, stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"ephemeral":true`) {
		t.Fatalf("status output missing ephemeral: %s", stdout.String())
	}
}
