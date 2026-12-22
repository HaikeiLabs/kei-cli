package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	auditTestOrgID       = "11111111-1111-1111-1111-111111111111"
	auditTestWorkspaceID = "22222222-2222-2222-2222-222222222222"
	auditTestAgentID     = "33333333-3333-3333-3333-333333333333"
)

// auditTestServer serves the workspace and agent lists every audit command
// may resolve names against, and hands every other request to handler.
func auditTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("KEI_WORKSPACE", "")
	t.Setenv("KEI_WORKSPACE_ID", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testToken(auditTestOrgID) {
			t.Errorf("%s %s: authorization header = %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/organizations/"+auditTestOrgID+"/workspaces":
			_ = json.NewEncoder(w).Encode([]workspaceInfo{
				{ID: auditTestWorkspaceID, Name: "prod", IsDefault: true},
				{ID: "44444444-4444-4444-4444-444444444444", Name: "staging"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents":
			_ = json.NewEncoder(w).Encode([]map[string]string{{"id": auditTestAgentID, "name": "support-bot"}})
		default:
			handler(w, r)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("KEI_WEB_URL", server.URL)
	return server
}

func runAuditQueryTest(t *testing.T, handler http.HandlerFunc, args ...string) (int, string, string) {
	t.Helper()
	server := auditTestServer(t, handler)
	store := &memoryCredentialStore{server: server.URL, token: testToken(auditTestOrgID)}
	var stdout, stderr bytes.Buffer
	code := runAuditCommand(append([]string{"query"}, args...), &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	return code, stdout.String(), stderr.String()
}

const auditQueryBody = `{"decision":"allow","policy_id":"p-1","count":1,"has_more":false,"records":[
 {"span_id":"span-1","invoked_at":"2026-12-17T10:00:00Z","invoking_subject":"user:alice","tool_name":"github.issues.get",
  "decision":"deny","resources_touched":["repo:kei"],"framework":"claude_code",
  "user":{"id":"u-1","email":"alice@example.com","display_name":"Alice","source":"typed"},
  "agent":{"id":"33333333-3333-3333-3333-333333333333","display_name":"support-bot"}}]}`

func TestAuditQueryCallsAuditQueryRouteWithFilters(t *testing.T) {
	var got *http.Request
	code, stdout, stderr := runAuditQueryTest(t, func(w http.ResponseWriter, r *http.Request) {
		got = r
		_, _ = w.Write([]byte(auditQueryBody))
	}, "--workspace", "prod", "--decision", "deny", "--from", "2026-12-01T00:00:00Z", "--to", "2026-12-17T00:00:00Z",
		"--resource", "repo:kei", "--user", "alice@example.com", "--group", "support", "--origin", "interactive", "--limit", "25", "--offset", "50")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if got == nil || got.Method != http.MethodGet || got.URL.Path != "/api/v1/audit:query" {
		t.Fatalf("request = %v, want GET /api/v1/audit:query", got)
	}
	q := got.URL.Query()
	want := map[string]string{
		"workspace_id": auditTestWorkspaceID, "decision": "deny", "from": "2026-12-01T00:00:00Z", "to": "2026-12-17T00:00:00Z",
		"resource": "repo:kei", "user": "alice@example.com", "group": "support", "origin": "interactive", "limit": "25", "offset": "50",
	}
	for key, value := range want {
		if q.Get(key) != value {
			t.Errorf("query %s = %q, want %q", key, q.Get(key), value)
		}
	}
	for _, s := range []string{"TIME", "DECISION", "2026-12-17T10:00:00Z", "deny", "alice@example.com", "support-bot", "github.issues.get", "repo:kei"} {
		if !strings.Contains(stdout, s) {
			t.Errorf("stdout missing %q:\n%s", s, stdout)
		}
	}
}

func TestAuditQueryAcceptsWorkspaceID(t *testing.T) {
	var workspaceID string
	code, _, stderr := runAuditQueryTest(t, func(w http.ResponseWriter, r *http.Request) {
		workspaceID = r.URL.Query().Get("workspace_id")
		_, _ = w.Write([]byte(`{"records":[],"has_more":false}`))
	}, "--workspace", "44444444-4444-4444-4444-444444444444")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if workspaceID != "44444444-4444-4444-4444-444444444444" {
		t.Fatalf("workspace_id = %q", workspaceID)
	}
}

func TestAuditQueryDefaultsToDefaultWorkspace(t *testing.T) {
	var workspaceID string
	code, stdout, stderr := runAuditQueryTest(t, func(w http.ResponseWriter, r *http.Request) {
		workspaceID = r.URL.Query().Get("workspace_id")
		_, _ = w.Write([]byte(`{"records":[],"has_more":false}`))
	})
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if workspaceID != auditTestWorkspaceID {
		t.Fatalf("workspace_id = %q, want the default workspace", workspaceID)
	}
	if !strings.Contains(stdout, "No audit records found.") {
		t.Fatalf("stdout = %q", stdout)
	}
}

func TestAuditQueryResolvesAgentName(t *testing.T) {
	var agent string
	code, _, stderr := runAuditQueryTest(t, func(w http.ResponseWriter, r *http.Request) {
		agent = r.URL.Query().Get("agent")
		_, _ = w.Write([]byte(`{"records":[],"has_more":false}`))
	}, "--workspace", "prod", "--agent", "support-bot")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if agent != auditTestAgentID {
		t.Fatalf("agent = %q, want %q", agent, auditTestAgentID)
	}
}

func TestAuditQueryJSONPrintsRecords(t *testing.T) {
	code, stdout, stderr := runAuditQueryTest(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(auditQueryBody))
	}, "--workspace", "prod", "--json")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	var out struct {
		Records []map[string]any `json:"records"`
		HasMore bool             `json:"has_more"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if len(out.Records) != 1 || out.Records[0]["span_id"] != "span-1" {
		t.Fatalf("records = %v", out.Records)
	}
}

func TestAuditQueryHasMorePrintsNextOffset(t *testing.T) {
	code, stdout, stderr := runAuditQueryTest(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Replace(auditQueryBody, `"has_more":false`, `"has_more":true`, 1)))
	}, "--workspace", "prod", "--limit", "1", "--offset", "10")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "--offset 11") {
		t.Fatalf("stdout missing next-page hint:\n%s", stdout)
	}
}

func TestAuditQueryReportsPolicyDenial(t *testing.T) {
	code, _, stderr := runAuditQueryTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"decision":"deny","reason":"no audit:read permit","policy_id":""}`))
	}, "--workspace", "prod")
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(stderr, "denied") || !strings.Contains(stderr, "no audit:read permit") || !strings.Contains(stderr, "HTTP 403") {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestAuditQueryMaps4xx(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"bad filter", http.StatusBadRequest, `{"error":{"code":400,"message":"invalid audit query filter","status":"INVALID_ARGUMENT"}}`, "HTTP 400): invalid audit query filter"},
		{"workspace", http.StatusForbidden, `{"error":{"code":403,"message":"workspace is not accessible","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"WORKSPACE_IS_NOT_ACCESSIBLE"}]}}`, "WORKSPACE_IS_NOT_ACCESSIBLE"},
		{"expired", http.StatusUnauthorized, `{"error":{"code":401,"message":"invalid","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"INVALID_CLI_TOKEN"}]}}`, "run kei login again"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, _, stderr := runAuditQueryTest(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}, "--workspace", "prod")
			if code != 1 {
				t.Fatalf("exit = %d, want 1", code)
			}
			if !strings.Contains(stderr, "audit query") || !strings.Contains(stderr, tc.want) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr, tc.want)
			}
		})
	}
}

func TestAuditQueryRejectsBadFiltersBeforeCallingTheAPI(t *testing.T) {
	cases := [][]string{
		{"--decision", "maybe"},
		{"--from", "yesterday"},
		{"--to", "2026-13-01"},
		{"--origin", "robot"},
		{"--limit", "-1"},
		{"extra"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, _, stderr := runAuditQueryTest(t, func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}, args...)
			if code != 2 {
				t.Fatalf("exit = %d, want 2; stderr = %s", code, stderr)
			}
		})
	}
}

func TestAuditQueryNotLoggedIn(t *testing.T) {
	server := auditTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
	})
	var stdout, stderr bytes.Buffer
	code := runAuditCommand([]string{"query"}, &stdout, &stderr, strings.NewReader(""), server.Client(), &memoryCredentialStore{})
	if code != 1 || !strings.Contains(stderr.String(), "kei login") {
		t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
	}
}
