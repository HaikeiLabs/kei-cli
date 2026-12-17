package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func runPolicy(t *testing.T, server *httptest.Server, store credentialStore, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runPolicyCommand(args, &stdout, &stderr, strings.NewReader(stdin), server.Client(), store)
	return code, stdout.String(), stderr.String()
}

// --- List (delegates to runPoliciesList) ---

func TestPolicyList(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"policies":[
			{"id":"` + testPolicyID + `","org_id":"org-1","workspace_id":"` + testWorkspaceID + `","name":"allow-git","principal":{"kind":"harness","value":"claude"},"target":{"kind":"shell","value":"git"},"action":"permit","priority":100,"enabled":true,"approval_required":false,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"},
			{"id":"55555555-5555-5555-5555-555555555555","org_id":"org-1","workspace_id":"` + testWorkspaceID + `","name":"deny-rm","principal":{"kind":"harness","value":"claude"},"target":{"kind":"shell","value":"rm"},"action":"deny","priority":200,"enabled":true,"approval_required":false,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}
		],"next_page_token":""}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "list", "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	req := fake.only(t)
	if req.Method != http.MethodGet || req.Path != typedPoliciesPath() || strings.Contains(req.Query, "workspace_id=") {
		t.Fatalf("request = %s %s?%s", req.Method, req.Path, req.Query)
	}
	if req.Auth != "Bearer "+workspaceTestToken() {
		t.Fatalf("Authorization = %q", req.Auth)
	}
	for _, want := range []string{testPolicyID, "allow-git", "harness:claude", "shell:git", "permit", "deny-rm", "deny"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("list output missing %q:\n%s", want, stdout)
		}
	}
}

func TestPolicyListJSON(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"policies":[{"id":"` + testPolicyID + `","name":"allow-git","effect":"permit","approval_required":false}],"next_page_token":""}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "list", "--workspace", "Main", "--json")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, testPolicyID) {
		t.Fatalf("JSON output missing policy id:\n%s", stdout)
	}
	_ = fake
}

// --- Get (delegates to runPoliciesGet) ---

func TestPolicyGet(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","org_id":"org-1","workspace_id":"` + testWorkspaceID + `","name":"allow-git","description":"Allow git","principal":{"kind":"harness","value":"claude"},"target":{"kind":"shell","value":"git"},"action":"permit","priority":100,"enabled":true,"approval_required":false,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "get", testPolicyID, "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	req := fake.only(t)
	if req.Method != http.MethodGet || req.Path != typedPoliciesPath()+"/"+testPolicyID || req.Query != "" {
		t.Fatalf("request = %s %s?%s", req.Method, req.Path, req.Query)
	}
	for _, want := range []string{testPolicyID, "allow-git", "harness:claude", "shell:git", "permit"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("get output missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "Priority") {
		t.Errorf("get output still prints a priority (ADR-038 D-1):\n%s", stdout)
	}
}

// --- Create ---

func TestPolicyCreate(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","org_id":"org-1","workspace_id":"` + testWorkspaceID + `","name":"shell:git / group:Engineering","principal":{"kind":"group","value":"Engineering"},"target":{"kind":"shell","value":"git"},"action":"permit","priority":100,"enabled":true,"approval_required":false,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "create", "--workspace", "Main",
		"--group", "Engineering", "--allow", "shell:git")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	req := fake.only(t)
	if req.Method != http.MethodPost || req.Path != typedPoliciesPath() || req.Query != "" {
		t.Fatalf("request = %s %s?%s", req.Method, req.Path, req.Query)
	}
	assertNoLegacyPolicyFields(t, req.Body, "policy create")
	principal, _ := req.Body["principal"].(map[string]any)
	if principal["kind"] != "group" || principal["value"] != "Engineering" {
		t.Errorf("principal = %v, want {kind:group value:Engineering}", req.Body["principal"])
	}
	target, _ := req.Body["target"].(map[string]any)
	if target["kind"] != "shell" || target["value"] != "git" {
		t.Errorf("target = %v, want {kind:shell value:git}", req.Body["target"])
	}
	if req.Body["action"] != "permit" {
		t.Errorf("action = %q, want permit", req.Body["action"])
	}
	if !strings.Contains(stdout, testPolicyID) {
		t.Fatalf("create output missing policy id: %q", stdout)
	}
}

// HAI-1442: --yes is a valid flag on kei policy create (it skips any
// confirmation; the create still happens). It used to fail with "flag
// provided but not defined: -yes" and create nothing.
func TestPolicyCreateAcceptsYes(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","org_id":"org-1","workspace_id":"` + testWorkspaceID + `","name":"shell:git / group:Engineering","principal":{"kind":"group","value":"Engineering"},"target":{"kind":"shell","value":"git"},"action":"permit","enabled":true}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "create", "--yes", "--workspace", "Main",
		"--group", "Engineering", "--allow", "shell:git")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	req := fake.only(t)
	if req.Method != http.MethodPost || req.Path != typedPoliciesPath() {
		t.Fatalf("request = %s %s?%s, want POST %s (--yes must not abort the create)", req.Method, req.Path, req.Query, typedPoliciesPath())
	}
	assertNoLegacyPolicyFields(t, req.Body, "policy create --yes")
	if req.Body["action"] != "permit" {
		t.Errorf("action = %v, want permit", req.Body["action"])
	}
	if !strings.Contains(stdout, testPolicyID) {
		t.Errorf("create output missing policy id:\n%s", stdout)
	}
}

func TestPolicyCreateDeny(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","org_id":"org-1","workspace_id":"` + testWorkspaceID + `","name":"shell:rm / group:Engineering","principal":{"kind":"group","value":"Engineering"},"target":{"kind":"shell","value":"rm"},"action":"deny","priority":100,"enabled":true,"approval_required":false,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "create", "--workspace", "Main",
		"--group", "Engineering", "--deny", "shell:rm")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	req := fake.only(t)
	assertNoLegacyPolicyFields(t, req.Body, "policy create deny")
	if req.Body["action"] != "deny" {
		t.Errorf("action = %q, want deny", req.Body["action"])
	}
	target, _ := req.Body["target"].(map[string]any)
	if target["kind"] != "shell" || target["value"] != "rm" {
		t.Errorf("target = %v, want {kind:shell value:rm}", req.Body["target"])
	}
	if !strings.Contains(stdout, testPolicyID) {
		t.Fatalf("create output missing policy id: %q", stdout)
	}
}

func TestPolicyCreateRequiresGroupAndEffect(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	cases := map[string][]string{
		"no group":        {"--allow", "shell:git"},
		"no effect":       {"--group", "Engineering"},
		"both allow+deny": {"--group", "Engineering", "--allow", "shell:git", "--deny", "shell:rm"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			full := append([]string{"create", "--workspace", "Main"}, args...)
			code, _, stderr := runPolicy(t, server, store, "", full...)
			if code != 2 || stderr == "" {
				t.Fatalf("exit = %d stderr=%q, want 2 with an error", code, stderr)
			}
		})
	}
	if fake.count() != 0 {
		t.Fatal("an invalid create reached the console")
	}
}

func TestPolicyCreateRejectsUserEmailAgent(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	cases := map[string]string{
		"user: source":  "user:alice",
		"email: source": "email:alice@example.com",
		"agent: source": "agent:abc-123",
	}
	for name, groupVal := range cases {
		t.Run(name, func(t *testing.T) {
			code, _, stderr := runPolicy(t, server, store, "", "create", "--workspace", "Main",
				"--group", groupVal, "--allow", "shell:git")
			if code != 2 || !strings.Contains(stderr, "kei access grant") {
				t.Fatalf("exit = %d stderr=%q, want 2 with message about kei access grant", code, stderr)
			}
		})
	}
	if fake.count() != 0 {
		t.Fatal("a rejected create reached the console")
	}
}

// --- Delete (delegates to runPoliciesDelete) ---

func TestPolicyDeleteRequiresYes(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	code, _, stderr := runPolicy(t, server, store, "", "delete", testPolicyID, "--workspace", "Main")
	if code != 2 || !strings.Contains(stderr, "--yes") || fake.count() != 0 {
		t.Fatalf("exit = %d stderr=%q requests=%d", code, stderr, fake.count())
	}
}

func TestPolicyDelete(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		w.WriteHeader(http.StatusNoContent)
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "delete", testPolicyID, "--workspace", "Main", "--yes")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	req := fake.only(t)
	if req.Method != http.MethodDelete || req.Path != typedPoliciesPath()+"/"+testPolicyID {
		t.Fatalf("request = %s %s", req.Method, req.Path)
	}
	if strings.Contains(req.Query, "workspace_id=") {
		t.Fatalf("query = %q; the typed workspace path already carries the workspace", req.Query)
	}
	if !strings.Contains(stdout, "deleted") {
		t.Fatalf("delete output = %q", stdout)
	}
}

// --- Test ---

func TestPolicyTest(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"decision":"permit","decided_by":"` + testPolicyID + `"}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "test", "--workspace", "Main",
		"--as", "user:alice", "shell:git")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	testReq := fake.only(t)
	if testReq.Method != http.MethodPost {
		t.Fatalf("method = %s, want POST", testReq.Method)
	}
	if testReq.Path != "/api/v1/organizations/org-1/workspaces/"+testWorkspaceID+"/policies:test" {
		t.Fatalf("path = %s, want the workspace policies:test endpoint", testReq.Path)
	}
	if testReq.Body["as"] != "user:alice" {
		t.Errorf("body as = %q, want user:alice", testReq.Body["as"])
	}
	if testReq.Body["target"] != "shell:git" {
		t.Errorf("body target = %q, want shell:git", testReq.Body["target"])
	}
	if !strings.Contains(stdout, "permit") {
		t.Errorf("stdout missing decision 'permit':\n%s", stdout)
	}
	if !strings.Contains(stdout, testPolicyID) {
		t.Errorf("stdout missing decided_by:\n%s", stdout)
	}
}

// HAI-1442: flags after the positional target must still parse. Go's flag
// package stops parsing at the first positional argument, so `kei policy test
// shell:git --as user:alice` used to drop --as and --workspace and fail with
// "policy test requires --as".
func TestPolicyTestFlagsAfterTarget(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"decision":"permit","decided_by":"` + testPolicyID + `"}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "test", "shell:git", "--workspace", "Main", "--as", "user:alice")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	testReq := fake.only(t)
	if testReq.Path != "/api/v1/organizations/org-1/workspaces/"+testWorkspaceID+"/policies:test" {
		t.Fatalf("path = %s, want the Main workspace policies:test endpoint (--workspace after the target was dropped)", testReq.Path)
	}
	if testReq.Body["as"] != "user:alice" {
		t.Errorf("body as = %q, want user:alice (--as after the target was dropped)", testReq.Body["as"])
	}
	if testReq.Body["target"] != "shell:git" {
		t.Errorf("body target = %q, want shell:git", testReq.Body["target"])
	}
	if !strings.Contains(stdout, "permit") {
		t.Errorf("stdout missing decision 'permit':\n%s", stdout)
	}
}

// HAI-1442: a 400 "not enabled in this organization and workspace" for
// --as sp:<id> gets the fix as a hint: bind the service principal first.
func TestPolicyTestServicePrincipalBindHint(t *testing.T) {
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":400,"status":"FAILED_PRECONDITION","message":"policy testing is not enabled in this organization and workspace"}}`))
	})
	code, _, stderr := runPolicy(t, server, store, "", "test", "--workspace", "Main", "--as", "sp:11111111-1111-1111-1111-111111111111", "shell:git")
	if code != 1 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stderr, "not enabled in this organization and workspace") {
		t.Errorf("stderr missing the API error:\n%s", stderr)
	}
	if !strings.Contains(stderr, "bind the service principal first") || !strings.Contains(stderr, "kei service-principals bind") {
		t.Errorf("stderr missing the service-principal bind hint:\n%s", stderr)
	}
}

func TestPolicyTestDeny(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"decision":"deny","decided_by":""}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "test", "--workspace", "Main",
		"--as", "user:alice", "shell:rm")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "deny") {
		t.Errorf("stdout missing decision 'deny':\n%s", stdout)
	}
	if !strings.Contains(stdout, "(none)") {
		t.Errorf("stdout missing the no-matching-rule marker:\n%s", stdout)
	}
	_ = fake
}

func TestPolicyTestWithReasonAndHint(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"decision":"deny","decided_by":"` + testPolicyID + `","reason_code":"restricted_tool","hint":"This tool is restricted to the Engineering group."}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "test", "--workspace", "Main",
		"--as", "user:bob", "shell:git")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "deny") {
		t.Errorf("stdout missing decision 'deny':\n%s", stdout)
	}
	if !strings.Contains(stdout, testPolicyID) {
		t.Errorf("stdout missing decided_by:\n%s", stdout)
	}
	if !strings.Contains(stdout, "restricted_tool") {
		t.Errorf("stdout missing reason_code:\n%s", stdout)
	}
	if !strings.Contains(stdout, "restricted to the Engineering") {
		t.Errorf("stdout missing hint:\n%s", stdout)
	}
	_ = fake
}

func TestPolicyTestJSONWithReasonAndHint(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"decision":"deny","decided_by":"` + testPolicyID + `","reason_code":"restricted_tool","hint":"This tool is restricted to the Engineering group."}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "test", "--workspace", "Main",
		"--as", "user:bob", "--json", "shell:git")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	var result struct {
		Decision   string  `json:"decision"`
		DecidedBy  string  `json:"decided_by"`
		ReasonCode *string `json:"reason_code"`
		Hint       *string `json:"hint"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if result.Decision != "deny" || result.DecidedBy != testPolicyID {
		t.Errorf("decision fields: %+v", result)
	}
	if result.ReasonCode == nil || *result.ReasonCode != "restricted_tool" {
		t.Errorf("reason_code: %v", result.ReasonCode)
	}
	if result.Hint == nil || *result.Hint != "This tool is restricted to the Engineering group." {
		t.Errorf("hint: %v", result.Hint)
	}
	_ = fake
}

func TestPolicyTestNoReasonOrHint(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"decision":"permit","decided_by":"` + testPolicyID + `"}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "test", "--workspace", "Main",
		"--as", "user:alice", "shell:git")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if strings.Contains(stdout, "Reason code:") {
		t.Errorf("stdout should not contain Reason code when absent:\n%s", stdout)
	}
	if strings.Contains(stdout, "Hint:") {
		t.Errorf("stdout should not contain Hint when absent:\n%s", stdout)
	}
	_ = fake
}

// --- Test with call context ---

func TestPolicyTestCallContextFlags(t *testing.T) {
	const connectorsJSON = `[` +
		`{"id":"` + testConnectorID + `","name":"linear","display_name":"Linear","slug":"linear","provider":"linear","status":"active"},` +
		`{"id":"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa","name":"other","provider":"http_api","status":"active"}` +
		`]`
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Method == http.MethodGet && r.Path == "/api/v1/data-connectors" {
			_, _ = w.Write([]byte(connectorsJSON))
			return
		}
		_, _ = w.Write([]byte(`{"decision":"deny","decided_by":"","reason_code":"no_grant_matched","hint":"No access grant covers this call."}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "test", "--workspace", "Main",
		"--as", "user:alice",
		"--agent", "55555555-5555-5555-5555-555555555555",
		"--connector", "linear",
		"--capability", "create_issue",
		"--resource-id", "issue-123",
		"--tool-args", `{"title":"Fix login"}`,
		"tool:create_issue")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if fake.count() != 2 {
		t.Fatalf("console requests = %d, want 2 (connector lookup + policies:test)", fake.count())
	}
	testReq := fake.requests[1]
	if testReq.Path != "/api/v1/organizations/org-1/workspaces/"+testWorkspaceID+"/policies:test" {
		t.Fatalf("path = %s", testReq.Path)
	}
	if testReq.Body["as"] != "user:alice" || testReq.Body["target"] != "tool:create_issue" {
		t.Errorf("body as/target = %v %v", testReq.Body["as"], testReq.Body["target"])
	}
	if testReq.Body["agent"] != "55555555-5555-5555-5555-555555555555" {
		t.Errorf("body agent = %v", testReq.Body["agent"])
	}
	if testReq.Body["connector"] != testConnectorID {
		t.Errorf("body connector = %v, want the resolved connector ID %s", testReq.Body["connector"], testConnectorID)
	}
	if testReq.Body["capability"] != "create_issue" {
		t.Errorf("body capability = %v", testReq.Body["capability"])
	}
	if testReq.Body["resource_id"] != "issue-123" {
		t.Errorf("body resource_id = %v", testReq.Body["resource_id"])
	}
	args, ok := testReq.Body["tool_args"].(map[string]any)
	if !ok || args["title"] != "Fix login" {
		t.Errorf("body tool_args = %v", testReq.Body["tool_args"])
	}
	if !strings.Contains(stdout, "no_grant_matched") {
		t.Errorf("stdout missing reason code:\n%s", stdout)
	}
}

func TestPolicyTestConnectorByIDAndName(t *testing.T) {
	const connectorsJSON = `[` +
		`{"id":"` + testConnectorID + `","name":"linear","display_name":"Linear","slug":"linear","provider":"linear","status":"active"}` +
		`]`
	for _, tc := range []struct {
		requested string
		want      string
	}{
		{testConnectorID, testConnectorID},
		{"linear", testConnectorID},
		{"Linear", testConnectorID},
	} {
		fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
			if r.Method == http.MethodGet && r.Path == "/api/v1/data-connectors" {
				_, _ = w.Write([]byte(connectorsJSON))
				return
			}
			_, _ = w.Write([]byte(`{"decision":"permit","decided_by":"` + testPolicyID + `"}`))
		})
		code, _, stderr := runPolicy(t, server, store, "", "test", "--workspace", "Main",
			"--as", "user:alice", "--connector", tc.requested, "tool:create_issue")
		if code != 0 {
			t.Fatalf("%q: exit = %d stderr=%s", tc.requested, code, stderr)
		}
		if got := fake.requests[1].Body["connector"]; got != tc.want {
			t.Errorf("%q: body connector = %v, want %s", tc.requested, got, tc.want)
		}
	}
}

func TestPolicyTestConnectorNotFound(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Method == http.MethodGet && r.Path == "/api/v1/data-connectors" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		t.Errorf("unexpected request %s %s", r.Method, r.Path)
		_, _ = w.Write([]byte(`{"decision":"permit"}`))
	})
	code, _, stderr := runPolicy(t, server, store, "", "test", "--workspace", "Main",
		"--as", "user:alice", "--connector", "missing", "tool:create_issue")
	if code != 1 || !strings.Contains(stderr, "not found in this workspace") {
		t.Fatalf("exit = %d stderr=%q", code, stderr)
	}
	if fake.count() != 1 {
		t.Fatalf("console requests = %d, want only the connector lookup", fake.count())
	}
}

func TestPolicyTestToolArgsInvalidJSON(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	code, _, stderr := runPolicy(t, server, store, "", "test", "--workspace", "Main",
		"--as", "user:alice", "--tool-args", "{not-json", "tool:create_issue")
	if code != 2 || !strings.Contains(stderr, "--tool-args must be a JSON object") || fake.count() != 0 {
		t.Fatalf("exit = %d stderr=%q requests=%d", code, stderr, fake.count())
	}
}

func TestPolicyTestOmitsOptionalFields(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"decision":"permit","decided_by":"` + testPolicyID + `"}`))
	})
	code, _, _ := runPolicy(t, server, store, "", "test", "--workspace", "Main",
		"--as", "group:Engineering", "shell:git")
	if code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if fake.count() != 1 {
		t.Fatalf("console requests = %d, want 1 (no connector lookup without --connector)", fake.count())
	}
	body := fake.only(t).Body
	for _, key := range []string{"agent", "connector", "capability", "resource_id", "tool_args"} {
		if _, present := body[key]; present {
			t.Errorf("body carries %q when the flag was not passed", key)
		}
	}
}

// --- Migration report ---

func TestPolicyMigrationReport(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{
			"standing_principals":[
				{"id":"` + testPolicyID + `","name":"allow-alice","src_pattern":"user:alice","dst_pattern":"shell:git","action":"permit","proposed_group":"migrated-user-alice","members":["user:alice"],"conversion":"autogroup"}
			],
			"wildcard_roles":[
				{"id":"55555555-5555-5555-5555-555555555555","name":"allow-any","src_pattern":"*","dst_pattern":"shell:read","action":"permit","proposed_source":"autogroup:member","needs_owner_decision":false}
			],
			"harness_sources":[
				{"id":"66666666-6666-6666-6666-666666666666","name":"allow-codex","src_pattern":"group:Engineering","dst_pattern":"harness:codex","action":"permit","harness_kind":"codex","condition":"when: {harness: \"codex\"}"}
			],
			"deny_wins_impact":[
				{"id":"77777777-7777-7777-7777-777777777777","name":"conflict-pair","src_pattern":"group:Engineering","dst_pattern":"shell:git","action":"permit","priority":100,"old_decision":"allow","new_decision":"deny","old_outranked":["88888888-8888-8888-8888-888888888888"]}
			],
			"rejected_rows":[
				{"id":"99999999-9999-9999-9999-999999999999","name":"invalid-rule","src_pattern":"user:unknown","dst_pattern":"shell:admin","action":"permit","reject_reason":"non_person_principal"}
			],
			"markdown":"# Policy migration dry run (ADR-038)\n\nRead-only.\n"
		}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "migration-report", "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	req := fake.only(t)
	if req.Method != http.MethodPost {
		t.Fatalf("method = %s, want POST", req.Method)
	}
	wantPath := "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/policies:migrationReport"
	if req.Path != wantPath {
		t.Fatalf("path = %s, want %s", req.Path, wantPath)
	}
	if req.Auth != "Bearer "+workspaceTestToken() {
		t.Fatalf("Authorization = %q", req.Auth)
	}
	// Verify the human summary mentions all categories.
	for _, want := range []string{"Standing principals to autogroups:", "1", "Wildcard/role to autogroups:", "1", "Harness scoping to conditions:", "1", "Deny-wins outcome changes:", "1", "Rows that would be rejected:", "1", "Total rows in report:", "5", "dry run"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output missing %q:\n%s", want, stdout)
		}
	}
	_ = fake
}

func TestPolicyMigrationReportJSON(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"standing_principals":[],"wildcard_roles":[],"harness_sources":[],"deny_wins_impact":[],"rejected_rows":[],"markdown":"# empty"}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "migration-report", "--workspace", "Main", "--json")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
		t.Fatalf("--json output is not valid JSON: %v\n%s", err, stdout)
	}
	if len(parsed) == 0 {
		t.Fatal("--json output is empty")
	}
	_ = fake
}

func TestPolicyMigrationReportUnknownPositional(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	code, _, stderr := runPolicy(t, server, store, "", "migration-report", "--workspace", "Main", "extra-arg")
	if code != 2 {
		t.Fatalf("exit = %d, want 2; stderr=%q", code, stderr)
	}
	_ = fake
}

// --- Dispatch ---

func TestPolicyCommandDispatch(t *testing.T) {
	tests := []struct {
		args []string
		code int
	}{
		{[]string{}, 0}, // help to stdout
		{[]string{"unknown"}, 2},
		{[]string{"list"}, 1}, // no token — workspace auto-picked, fails at credential
		{[]string{"get", "x"}, 1},
		{[]string{"delete", "x"}, 2},
		{[]string{"create"}, 2},
		{[]string{"test"}, 2},
		{[]string{"migration-report"}, 1}, // no token — workspace auto-picked, fails at credential
	}
	store := &memoryCredentialStore{}
	for _, tt := range tests {
		var stdout, stderr bytes.Buffer
		if code := runPolicyCommand(tt.args, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, store); code != tt.code {
			t.Errorf("policy %v exit = %d, want %d", tt.args, code, tt.code)
		}
	}
}

func TestPolicyUsageListedInHelp(t *testing.T) {
	var stdout bytes.Buffer
	PrintUsage(&stdout)
	if !strings.Contains(stdout.String(), "kei policy list|get|create|update|delete|test|explain|file|migration-report") {
		t.Fatalf("usage missing policy migration-report:\n%s", stdout.String())
	}
}

func TestPolicyWiredIntoMain(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Main("test", "policy", nil, &stdout, &stderr, strings.NewReader(""))
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (help to stdout); stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Usage:") {
		t.Fatalf("expected help in stdout, got: %s", stdout.String())
	}
}

// --- Deprecation ---

func TestPoliciesAliasShowsDeprecation(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"policies":[],"next_page_token":""}`))
	})
	code, stdout, stderr := runPolicies(t, server, store, "", "list", "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stderr, "kei policy") {
		t.Fatalf("deprecation notice missing from stderr: %q", stderr)
	}
	if !strings.Contains(stdout, "No policies") {
		t.Fatalf("stdout = %q", stdout)
	}
	_ = fake
}

// --- Import partial failure ---

func TestPoliciesImportPartialFailure(t *testing.T) {
	attempts := 0
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Method == http.MethodPost && r.Path == typedPoliciesPath() {
			attempts++
			if attempts == 1 {
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","name":"allow-x","principal":{"kind":"harness","value":"test"},"target":{"kind":"shell","value":"x"},"action":"permit","approval_required":false}`))
				return
			}
			// Second policy fails
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"reason":"invalid_argument","message":"bad policy"}`))
			return
		}
		t.Errorf("unexpected request %s %s", r.Method, r.Path)
		w.WriteHeader(http.StatusTeapot)
	})
	code, stdout, stderr := runPolicies(t, server, store, "y\ny\n", "import", "--from", "claude",
		"--file", filepath.Join(testdataDir, "claude-automode.json"), "--workspace", "Main", "--apply", "--src", "harness:claude_code")
	if code != 1 {
		t.Fatalf("exit = %d, want 1 (partial failure); stdout=%q stderr=%q", code, stdout, stderr)
	}
	if attempts != 2 {
		t.Fatalf("attempted %d policies, want 2 (stop at the first failure)", attempts)
	}
	if !strings.Contains(stderr, "failed") {
		t.Fatalf("stderr should mention failure: %q", stderr)
	}
}

// A joined shell line comes back with one result per stage; the text output
// lists every stage and names the one that decided the deny.
func TestPolicyTestShellStages(t *testing.T) {
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"decision":"deny","decided_by":"pol-deny","reason_code":"policy_deny",` +
			`"failing_stage":2,"stages":[` +
			`{"index":1,"command":"git status","decision":"permit","decided_by":"pol-permit"},` +
			`{"index":2,"command":"git push --force","decision":"deny","decided_by":"pol-deny","reason_code":"policy_deny"}]}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "test", "--workspace", "Main",
		"--as", "autogroup:member", "shell:git status && git push --force")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	for _, want := range []string{
		"Decision: deny",
		"Failing stage: 2",
		"1  permit    git status  (pol-permit)",
		"2  deny      git push --force  (pol-deny)",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
}

// A line the runtime's shell parser refuses names the construct.
func TestPolicyTestShellSyntaxCode(t *testing.T) {
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"decision":"deny","decided_by":"","reason_code":"unsupported_shell_syntax",` +
			`"syntax_code":"unsupported_glob","hint":"Kei cannot safely expand globs."}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "test", "--workspace", "Main",
		"--as", "autogroup:member", "shell:ls *.go")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "Shell syntax: unsupported_glob") {
		t.Errorf("stdout missing the syntax code:\n%s", stdout)
	}
}

// --json keeps the per-stage fields instead of dropping them.
func TestPolicyTestJSONKeepsStages(t *testing.T) {
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"decision":"deny","decided_by":"pol-deny","failing_stage":2,"syntax_code":"",` +
			`"stages":[{"index":1,"command":"git status","decision":"permit"},{"index":2,"command":"git push --force","decision":"deny"}]}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "test", "--workspace", "Main", "--json",
		"--as", "autogroup:member", "shell:git status && git push --force")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	var out struct {
		FailingStage int `json:"failing_stage"`
		Stages       []struct {
			Index   int    `json:"index"`
			Command string `json:"command"`
		} `json:"stages"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("decode --json output: %v\n%s", err, stdout)
	}
	if out.FailingStage != 2 || len(out.Stages) != 2 || out.Stages[1].Command != "git push --force" {
		t.Errorf("--json = %+v, want failing_stage 2 and both stages", out)
	}
}
