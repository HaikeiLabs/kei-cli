package app

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBotBindPreflight(t *testing.T) {
	const id = "12345678-1234-1234-1234-123456789012"
	tests := []struct {
		name, status, want              string
		bindStatus, wantCalls, wantCode int
	}{
		{"no agent", `{"id":"` + id + `","status":"pending","workspace_id":"workspace-1"}`, "no agent yet: run kei bot credential --installation " + id + " --workspace workspace-1", 204, 0, 1},
		{"no workspace", `{"id":"` + id + `","status":"pending"}`, "--workspace W", 204, 0, 1},
		{"no heartbeat", `{"id":"` + id + `","status":"pending","agent_id":"agent-1"}`, "no heartbeat yet: start kei-proxy with that credential, then rerun bind", 204, 0, 1},
		{"bind route 404", `{"id":"` + id + `","status":"pending","agent_id":"agent-1","last_heartbeat_at":"2026-12-17T00:00:00Z"}`, "installation not found or not visible in this org", 404, 1, 1},
		{"ready", `{"id":"` + id + `","status":"pending","agent_id":"agent-1","last_heartbeat_at":"2026-12-17T00:00:00Z"}`, "Bound runtime installation", 204, 1, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+testCLIToken {
					t.Error("missing authorization")
				}
				switch r.Method {
				case http.MethodGet:
					fmt.Fprint(w, tc.status)
				case http.MethodPost:
					calls++
					w.WriteHeader(tc.bindStatus)
				default:
					t.Errorf("unexpected method %s", r.Method)
				}
			}))
			defer server.Close()
			t.Setenv("KEI_WEB_URL", server.URL)
			store := &memoryCredentialStore{token: testCLIToken, server: server.URL}
			var out, errout bytes.Buffer
			code := runBotBindCommand([]string{"--installation", id}, &out, &errout, server.Client(), store)
			if code != tc.wantCode || !strings.Contains(out.String()+errout.String(), tc.want) || calls != tc.wantCalls {
				t.Errorf("code=%d output=%q bind calls=%d; want code=%d message=%q calls=%d", code, out.String()+errout.String(), calls, tc.wantCode, tc.want, tc.wantCalls)
			}
		})
	}
}
