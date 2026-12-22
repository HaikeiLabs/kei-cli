package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testPolicyID = "44444444-4444-4444-4444-444444444444"

func runPolicies(t *testing.T, server *httptest.Server, store credentialStore, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runPoliciesCommand(args, &stdout, &stderr, strings.NewReader(stdin), server.Client(), store)
	return code, stdout.String(), stderr.String()
}

// --- List ---

func TestPoliciesList(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"policies":[
			{"id":"` + testPolicyID + `","org_id":"org-1","workspace_id":"` + testWorkspaceID + `","name":"allow-git","src_pattern":"harness:claude","dst_pattern":"shell:git","effect":"permit","priority":100,"enabled":true,"approval_required":false,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"},
			{"id":"55555555-5555-5555-5555-555555555555","org_id":"org-1","workspace_id":"` + testWorkspaceID + `","name":"deny-rm","src_pattern":"harness:claude","dst_pattern":"shell:rm","effect":"deny","priority":200,"enabled":true,"approval_required":false,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}
		],"next_page_token":""}`))
	})
	code, stdout, stderr := runPolicies(t, server, store, "", "list", "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	req := fake.only(t)
	if req.Method != http.MethodGet || req.Path != typedPoliciesPath() || !strings.Contains(req.Query, "page_size=") {
		t.Fatalf("request = %s %s?%s", req.Method, req.Path, req.Query)
	}
	if strings.Contains(req.Query, "workspace_id=") {
		t.Fatalf("query = %q; the typed workspace path already carries the workspace", req.Query)
	}
	if req.Auth != "Bearer "+workspaceTestToken() {
		t.Fatalf("Authorization = %q", req.Auth)
	}
	for _, want := range []string{testPolicyID, "allow-git", "harness:claude", "shell:git", "permit", "deny-rm", "deny"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("list output missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "PRIORITY") {
		t.Errorf("list output still has a PRIORITY column (ADR-038 D-1):\n%s", stdout)
	}
}

func TestPoliciesListJSON(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"policies":[{"id":"` + testPolicyID + `","name":"allow-git","effect":"permit","approval_required":false}],"next_page_token":""}`))
	})
	code, stdout, stderr := runPolicies(t, server, store, "", "list", "--workspace", "Main", "--json")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, testPolicyID) {
		t.Fatalf("JSON output missing policy id:\n%s", stdout)
	}
	_ = fake
}

func TestPoliciesListPagination(t *testing.T) {
	calls := 0
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		calls++
		if calls == 1 {
			_, _ = w.Write([]byte(`{"policies":[
				{"id":"` + testPolicyID + `","org_id":"org-1","workspace_id":"` + testWorkspaceID + `","name":"page1","src_pattern":"harness:a","dst_pattern":"shell:x","effect":"permit","priority":1,"enabled":true,"approval_required":false,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}
			],"next_page_token":"cursor2"}`))
			return
		}
		_, _ = w.Write([]byte(`{"policies":[
				{"id":"55555555-5555-5555-5555-555555555555","org_id":"org-1","workspace_id":"` + testWorkspaceID + `","name":"page2","src_pattern":"harness:b","dst_pattern":"shell:y","effect":"deny","priority":2,"enabled":true,"approval_required":false,"created_at":"2026-01-02T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}
			],"next_page_token":""}`))
	})
	code, stdout, stderr := runPolicies(t, server, store, "", "list", "--workspace", "Main", "--page-size", "1")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if calls != 2 {
		t.Fatalf("expected 2 requests, got %d", calls)
	}
	if fake.requests[0].Query != "page_size=1" {
		t.Fatalf("page 1 query = %q", fake.requests[0].Query)
	}
	if !strings.Contains(fake.requests[1].Query, "page_token=cursor2") {
		t.Fatalf("page 2 query = %q, missing page_token", fake.requests[1].Query)
	}
	if !strings.Contains(stdout, "page1") || !strings.Contains(stdout, "page2") {
		t.Fatalf("stdout missing both pages:\n%s", stdout)
	}
}

func TestPoliciesListEmpty(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"policies":[],"next_page_token":""}`))
	})
	code, stdout, stderr := runPolicies(t, server, store, "", "list", "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "No policies found") {
		t.Fatalf("empty list output = %q", stdout)
	}
	_ = fake
}

func TestPoliciesListBareArray(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`[
			{"id":"` + testPolicyID + `","org_id":"org-1","workspace_id":"` + testWorkspaceID + `","name":"allow-git","src_pattern":"harness:claude","dst_pattern":"shell:git","effect":"permit","priority":100,"enabled":true,"approval_required":false,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"},
			{"id":"55555555-5555-5555-5555-555555555555","org_id":"org-1","workspace_id":"` + testWorkspaceID + `","name":"deny-rm","src_pattern":"harness:claude","dst_pattern":"shell:rm","effect":"deny","priority":200,"enabled":true,"approval_required":false,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}
		]`))
	})
	code, stdout, stderr := runPolicies(t, server, store, "", "list", "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	req := fake.only(t)
	if req.Method != http.MethodGet || req.Path != typedPoliciesPath() {
		t.Fatalf("request = %s %s", req.Method, req.Path)
	}
	for _, want := range []string{testPolicyID, "allow-git", "deny-rm"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("list output missing %q:\n%s", want, stdout)
		}
	}
}

// --- Get ---

func TestPoliciesGet(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","org_id":"org-1","workspace_id":"` + testWorkspaceID + `","name":"allow-git","description":"Allow git","src_pattern":"harness:claude","dst_pattern":"shell:git","effect":"permit","priority":100,"enabled":true,"approval_required":false,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`))
	})
	code, stdout, stderr := runPolicies(t, server, store, "", "get", testPolicyID, "--workspace", "Main")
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

func TestPoliciesGetJSON(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","name":"allow-git","effect":"permit","approval_required":false}`))
	})
	code, stdout, stderr := runPolicies(t, server, store, "", "get", testPolicyID, "--workspace", "Main", "--json")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, testPolicyID) {
		t.Fatalf("JSON output missing policy id:\n%s", stdout)
	}
	_ = fake
}

func TestPoliciesGetByName(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Path == typedPoliciesPath() && r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"policies":[{"id":"` + testPolicyID + `","name":"allow-git","effect":"permit","approval_required":false}],"next_page_token":""}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","name":"allow-git","effect":"permit","approval_required":false}`))
	})
	code, stdout, stderr := runPolicies(t, server, store, "", "get", "allow-git", "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if fake.count() != 2 {
		t.Fatalf("expected 2 requests (list + get), got %d", fake.count())
	}
	if !strings.Contains(fake.requests[1].Path, testPolicyID) {
		t.Fatalf("second request should use resolved UUID, path=%s", fake.requests[1].Path)
	}
	if !strings.Contains(stdout, testPolicyID) {
		t.Fatalf("output missing policy id:\n%s", stdout)
	}
}

func TestPoliciesGetNameNotFound(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"policies":[],"next_page_token":""}`))
	})
	code, _, stderr := runPolicies(t, server, store, "", "get", "nonexistent", "--workspace", "Main")
	if code != 1 || !strings.Contains(stderr, "no policy found") || fake.count() != 1 {
		t.Fatalf("exit = %d stderr=%q requests=%d", code, stderr, fake.count())
	}
}

func TestPoliciesGetNameAmbiguous(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"policies":[
			{"id":"` + testPolicyID + `","name":"duplicate","effect":"permit","approval_required":false},
			{"id":"55555555-5555-5555-5555-555555555555","name":"duplicate","effect":"deny","approval_required":false}
		],"next_page_token":""}`))
	})
	code, _, stderr := runPolicies(t, server, store, "", "get", "duplicate", "--workspace", "Main")
	if code != 1 || !strings.Contains(stderr, "multiple policies") || fake.count() != 1 {
		t.Fatalf("exit = %d stderr=%q requests=%d", code, stderr, fake.count())
	}
}

// --- Create ---

func TestPoliciesCreate(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","org_id":"org-1","workspace_id":"` + testWorkspaceID + `","name":"allow-git","src_pattern":"harness:claude","dst_pattern":"shell:git","effect":"permit","priority":100,"enabled":true,"approval_required":false,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`))
	})
	code, stdout, stderr := runPolicies(t, server, store, "", "create", "--workspace", "Main",
		"--name", "allow-git", "--src-pattern", "harness:claude", "--dst-pattern", "shell:git", "--effect", "permit")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	req := fake.only(t)
	if req.Method != http.MethodPost || req.Path != typedPoliciesPath() || req.Query != "" {
		t.Fatalf("request = %s %s?%s", req.Method, req.Path, req.Query)
	}
	if req.Body["name"] != "allow-git" || req.Body["action"] != "permit" {
		t.Fatalf("body = %v", req.Body)
	}
	principal, ok := req.Body["principal"].(map[string]any)
	if !ok || principal["kind"] != "harness" || principal["value"] != "claude" {
		t.Fatalf("principal = %v; want {kind:harness value:claude}", req.Body["principal"])
	}
	target, ok := req.Body["target"].(map[string]any)
	if !ok || target["kind"] != "shell" || target["value"] != "git" {
		t.Fatalf("target = %v; want {kind:shell value:git}", req.Body["target"])
	}
	for _, legacy := range []string{"src_pattern", "dst_pattern", "effect"} {
		if _, present := req.Body[legacy]; present {
			t.Fatalf("body sends legacy field %q: %v", legacy, req.Body)
		}
	}
	if _, present := req.Body["priority"]; present {
		t.Fatalf("body sends priority, which the catalog ignores (ADR-038 D-1): %v", req.Body)
	}
	if !strings.Contains(stdout, testPolicyID) {
		t.Fatalf("create output missing policy id: %q", stdout)
	}
}

// --priority is deprecated and ignored (ADR-038 D-1: deny wins, no priority):
// it still parses, warns on stderr and is not sent.
func TestPoliciesCreateIgnoresDeprecatedPriorityFlag(t *testing.T) {
	fake, server, store := newFakeConsole(t, policyCreatedResponse)
	code, _, stderr := runPolicies(t, server, store, "", "create", "--workspace", "Main",
		"--name", "x", "--src-pattern", "harness:claude", "--dst-pattern", "shell:git", "--effect", "deny", "--priority", "100")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stderr, "--priority is deprecated and ignored") {
		t.Fatalf("stderr = %q, want the --priority deprecation warning", stderr)
	}
	if _, present := fake.only(t).Body["priority"]; present {
		t.Fatal("body sends priority")
	}
}

func TestPoliciesCreateRequiresFields(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	cases := map[string][]string{
		"missing name":        {"--src-pattern", "harness:claude", "--dst-pattern", "shell:git", "--effect", "permit"},
		"missing src-pattern": {"--name", "x", "--dst-pattern", "shell:git", "--effect", "permit"},
		"missing dst-pattern": {"--name", "x", "--src-pattern", "harness:claude", "--effect", "permit"},
		"missing effect":      {"--name", "x", "--src-pattern", "harness:claude", "--dst-pattern", "shell:git"},
		"invalid effect":      {"--name", "x", "--src-pattern", "harness:claude", "--dst-pattern", "shell:git", "--effect", "maybe"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			full := append([]string{"create", "--workspace", "Main"}, args...)
			code, _, stderr := runPolicies(t, server, store, "", full...)
			if code != 2 || stderr == "" {
				t.Fatalf("exit = %d stderr=%q, want 2 with an error", code, stderr)
			}
		})
	}
	if fake.count() != 0 {
		t.Fatal("an invalid create reached the console")
	}
}

// catalogPolicyBody mirrors the catalog's typed AIP create/update body
// (kei-policy-catalog internal/openapi/openapi.json, PolicyWriteRequest, as of
// HAI-621: the typed principal/target objects instead of src_pattern and
// dst_pattern). The catalog decodes it with DisallowUnknownFields, so a field
// the CLI sends that is not here is a 400 "invalid request body".
// agent_id is deliberately absent: the catalog rejects it on these paths
// (HAI-673), so a CLI that sent it would fail.
// selector_v2 and update_mask are accepted by the catalog; the policy create
// command sends selector_v2 for connector-bound tool and operation grants.
type catalogPolicyBody struct {
	Name        *string            `json:"name"`
	Description *string            `json:"description"`
	Principal   *map[string]string `json:"principal"`
	Target      *map[string]any    `json:"target"`
	Action      *string            `json:"action"`
	Priority    *int               `json:"priority"`
	Enabled     *bool              `json:"enabled"`
	SelectorV2  json.RawMessage    `json:"selector_v2"`
	UpdateMask  json.RawMessage    `json:"update_mask"`
}

func decodeCatalogPolicyBody(t *testing.T, raw string) catalogPolicyBody {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	var body catalogPolicyBody
	if err := dec.Decode(&body); err != nil {
		t.Fatalf("the catalog would reject this body with 400 invalid request body: %v\nbody: %s", err, raw)
	}
	return body
}

func policyCreatedResponse(w http.ResponseWriter, _ consoleRequest) {
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","name":"x","src_pattern":"harness:claude","dst_pattern":"shell:git","effect":"deny","agent_id":"` + testAgentID + `"}`))
}

// Every create and update flag together must produce a body the catalog's
// schema accepts.
func TestPolicyCreateSupportsExactOperationAndResourceSelectors(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		switch {
		case r.Method == http.MethodGet && r.Path == "/api/v1/data-connectors":
			_, _ = w.Write([]byte(`[{"id":"` + testConnectorID + `","name":"github"}]`))
		case r.Method == http.MethodPost && r.Path == typedPoliciesPath():
			decodeCatalogPolicyBody(t, r.Raw)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","name":"scoped"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	})
	code, _, stderr := runPolicy(t, server, store, "", "create", "--workspace", "Main",
		"--group", "autogroup:member", "--allow", "tool:github.create_fix_pr",
		"--connector", testConnectorID, "--capability", "github.git.trees.create",
		"--resource", "repos/HaikeiLabs/kei-console")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	var got map[string]any
	for _, req := range fake.requests {
		if req.Method == http.MethodPost && req.Path == typedPoliciesPath() {
			got = req.Body
		}
	}
	if got == nil {
		t.Fatal("no policy create request")
	}
	selector := got["selector_v2"].(map[string]any)
	for key, want := range map[string]any{
		"tool": "github.create_fix_pr", "connector_id": testConnectorID,
		"capability": "github.git.trees.create", "resource": "repos/HaikeiLabs/kei-console",
	} {
		if selector[key] != want {
			t.Errorf("selector_v2[%q]=%v, want %v", key, selector[key], want)
		}
	}
}

func TestPolicyCreateRequiresCapabilityAndResourceTogetherWithConnector(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	for _, extra := range [][]string{
		{"--connector", testConnectorID, "--capability", "github.git.trees.create"},
		{"--connector", testConnectorID, "--resource", "repos/HaikeiLabs/kei-console"},
		{"--capability", "github.git.trees.create", "--resource", "repos/HaikeiLabs/kei-console"},
	} {
		args := []string{"create", "--workspace", "Main", "--group", "autogroup:member", "--allow", "tool:github.create_fix_pr"}
		args = append(args, extra...)
		code, _, stderr := runPolicy(t, server, store, "", args...)
		if code != 2 || stderr == "" {
			t.Fatalf("args %v: exit=%d stderr=%q, want invalid usage", extra, code, stderr)
		}
	}
	if fake.count() != 0 {
		t.Fatal("invalid scoped policy create reached the console")
	}
}

func TestPoliciesRequestBodiesMatchCatalogSchema(t *testing.T) {
	fake, server, store := newFakeConsole(t, policyCreatedResponse)
	code, _, stderr := runPolicies(t, server, store, "", "create", "--workspace", "Main",
		"--name", "x", "--src-pattern", "harness:claude", "--dst-pattern", "shell:git", "--effect", "deny",
		"--description", "d")
	if code != 0 {
		t.Fatalf("create exit = %d stderr=%s", code, stderr)
	}
	decodeCatalogPolicyBody(t, fake.only(t).Raw)

	fake, server, store = newFakeConsole(t, policyCreatedResponse)
	code, _, stderr = runPolicies(t, server, store, "", "update", testPolicyID, "--workspace", "Main",
		"--name", "y", "--src-pattern", "harness:codex", "--dst-pattern", "shell:rm", "--effect", "permit",
		"--enabled=false", "--description", "e")
	if code != 0 {
		t.Fatalf("update exit = %d stderr=%s", code, stderr)
	}
	req := fake.only(t)
	decodeCatalogPolicyBody(t, req.Raw)
	q, _ := url.ParseQuery(req.Query)
	// The catalog's updatablePolicyFields names the effect "effect"; it
	// rejects "action" in update_mask (HAI-1456).
	if q.Get("update_mask") != "name,description,principal,target,effect,enabled" {
		t.Fatalf("update_mask = %q", q.Get("update_mask"))
	}

	fake, server, store = newFakeConsole(t, policyCreatedResponse)
	code, _, stderr = runPolicy(t, server, store, "", "update", testPolicyID, "--workspace", "Main",
		"--deny", "shell:rm", "--enabled", "false")
	if code != 0 {
		t.Fatalf("policy update exit = %d stderr=%s", code, stderr)
	}
	decodeCatalogPolicyBody(t, fake.only(t).Raw)
}

// --agent-id still parses so existing scripts keep working, but it is never
// sent: the catalog rejects agent_id (HAI-673) and agents get access through
// group membership.
func TestPoliciesAgentIDIsDeprecatedAndNotSent(t *testing.T) {
	const warning = "--agent-id is deprecated and ignored"
	fake, server, store := newFakeConsole(t, policyCreatedResponse)
	code, _, stderr := runPolicies(t, server, store, "", "create", "--workspace", "Main",
		"--name", "x", "--src-pattern", "harness:claude", "--dst-pattern", "shell:git", "--effect", "deny", "--agent-id", testAgentID)
	if code != 0 || !strings.Contains(stderr, warning) {
		t.Fatalf("create exit = %d stderr=%q, want 0 with %q", code, stderr, warning)
	}
	if _, present := fake.only(t).Body["agent_id"]; present {
		t.Fatalf("create body sends agent_id: %s", fake.only(t).Raw)
	}

	fake, server, store = newFakeConsole(t, policyCreatedResponse)
	code, _, stderr = runPolicies(t, server, store, "", "update", testPolicyID, "--workspace", "Main", "--name", "y", "--agent-id", testAgentID)
	if code != 0 || !strings.Contains(stderr, warning) {
		t.Fatalf("update exit = %d stderr=%q, want 0 with %q", code, stderr, warning)
	}
	req := fake.only(t)
	if _, present := req.Body["agent_id"]; present {
		t.Fatalf("update body sends agent_id: %s", req.Raw)
	}
	if q, _ := url.ParseQuery(req.Query); strings.Contains(q.Get("update_mask"), "agent_id") {
		t.Fatalf("update_mask = %q names agent_id", q.Get("update_mask"))
	}

	// An update that only passes --agent-id (or clears it) has nothing to send.
	for _, value := range []string{testAgentID, ""} {
		fake, server, store = newFakeConsole(t, failOnRequest(t))
		code, _, stderr = runPolicies(t, server, store, "", "update", testPolicyID, "--workspace", "Main", "--agent-id", value)
		if code != 2 || !strings.Contains(stderr, "requires at least one field") {
			t.Fatalf("update --agent-id %q exit = %d stderr=%q, want 2 requires at least one field", value, code, stderr)
		}
		if fake.count() != 0 {
			t.Fatal("an update with only --agent-id reached the console")
		}
	}
}

func TestPoliciesUpdate(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","name":"renamed","effect":"deny","priority":100,"enabled":true,"approval_required":false}`))
	})
	code, stdout, stderr := runPolicies(t, server, store, "", "update", testPolicyID, "--workspace", "Main", "--name", "renamed", "--effect", "deny")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	req := fake.only(t)
	if req.Method != http.MethodPatch || req.Path != typedPoliciesPath()+"/"+testPolicyID {
		t.Fatalf("request = %s %s", req.Method, req.Path)
	}
	q, _ := url.ParseQuery(req.Query)
	if q.Get("update_mask") != "name,effect" {
		t.Fatalf("query = %q, want update_mask=name,effect (the catalog rejects action in update_mask)", req.Query)
	}
	if req.Body["name"] != "renamed" || req.Body["action"] != "deny" {
		t.Fatalf("body = %v", req.Body)
	}
	for _, legacy := range []string{"src_pattern", "dst_pattern", "effect"} {
		if _, present := req.Body[legacy]; present {
			t.Fatalf("body contains legacy field %q, but --src-pattern/--dst-pattern were not set", legacy)
		}
	}
	if !strings.Contains(stdout, "renamed") {
		t.Fatalf("update output missing new name: %q", stdout)
	}
}

func TestPoliciesUpdateSendsOnlySetFlags(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","name":"x","effect":"permit","priority":50,"enabled":true,"approval_required":false}`))
	})
	_, _, stderr := runPolicies(t, server, store, "", "update", testPolicyID, "--workspace", "Main", "--enabled=false", "--priority", "50")
	if !strings.Contains(stderr, "Deprecated: use `kei policy`") {
		t.Fatalf("stderr = %q, want the deprecation notice", stderr)
	}
	if !strings.Contains(stderr, "--priority is deprecated and ignored") {
		t.Fatalf("stderr = %q, want the --priority deprecation warning", stderr)
	}
	req := fake.only(t)
	for _, field := range []string{"priority", "name", "principal", "target", "action", "description"} {
		if _, present := req.Body[field]; present {
			t.Fatalf("body contains %q, but only --enabled was set", field)
		}
	}
	q, _ := url.ParseQuery(req.Query)
	if q.Get("update_mask") != "enabled" {
		t.Fatalf("update_mask = %q, want enabled", q.Get("update_mask"))
	}
}

// --priority alone no longer updates anything.
func TestPoliciesUpdatePriorityAloneIsNotAnUpdate(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	code, _, stderr := runPolicies(t, server, store, "", "update", testPolicyID, "--workspace", "Main", "--priority", "50")
	if code != 2 || fake.count() != 0 || !strings.Contains(stderr, "requires at least one field") {
		t.Fatalf("exit = %d requests=%d stderr=%q", code, fake.count(), stderr)
	}
}

func TestPoliciesUpdateRequiresAtLeastOneField(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	code, _, stderr := runPolicies(t, server, store, "", "update", testPolicyID, "--workspace", "Main")
	if code != 2 || !strings.Contains(stderr, "at least one") || fake.count() != 0 {
		t.Fatalf("exit = %d stderr=%q requests=%d", code, stderr, fake.count())
	}
}

func TestPoliciesUpdateByName(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Path == typedPoliciesPath() && r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"policies":[{"id":"` + testPolicyID + `","name":"allow-git","effect":"permit","approval_required":false}],"next_page_token":""}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","name":"renamed","effect":"deny","approval_required":false}`))
	})
	code, stdout, stderr := runPolicies(t, server, store, "", "update", "allow-git", "--workspace", "Main", "--name", "renamed", "--effect", "deny")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if fake.count() != 2 {
		t.Fatalf("expected 2 requests (list + patch), got %d", fake.count())
	}
	if !strings.Contains(stdout, "renamed") {
		t.Fatalf("update output missing new name: %q", stdout)
	}
}

// --- Delete ---

func TestPoliciesDeleteRequiresYes(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	code, _, stderr := runPolicies(t, server, store, "", "delete", testPolicyID, "--workspace", "Main")
	if code != 2 || !strings.Contains(stderr, "--yes") || fake.count() != 0 {
		t.Fatalf("exit = %d stderr=%q requests=%d", code, stderr, fake.count())
	}
}

func TestPoliciesDelete(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		w.WriteHeader(http.StatusNoContent)
	})
	code, stdout, stderr := runPolicies(t, server, store, "", "delete", testPolicyID, "--workspace", "Main", "--yes")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	req := fake.only(t)
	if req.Method != http.MethodDelete || req.Path != typedPoliciesPath()+"/"+testPolicyID {
		t.Fatalf("request = %s %s", req.Method, req.Path)
	}
	if !strings.Contains(stdout, "deleted") {
		t.Fatalf("delete output = %q", stdout)
	}
}

func TestPoliciesDeleteByName(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Path == typedPoliciesPath() && r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"policies":[{"id":"` + testPolicyID + `","name":"allow-git","effect":"permit","approval_required":false}],"next_page_token":""}`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	code, stdout, stderr := runPolicies(t, server, store, "", "delete", "allow-git", "--workspace", "Main", "--yes")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if fake.count() != 2 {
		t.Fatalf("expected 2 requests (list + delete), got %d", fake.count())
	}
	if !strings.Contains(stdout, "deleted") {
		t.Fatalf("delete output = %q", stdout)
	}
}

// --- Workspace ---

func TestPoliciesWithoutWorkspaceAutoPicksDefault(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		w.WriteHeader(http.StatusTeapot)
	})
	for _, args := range [][]string{
		{"list"},
		{"get", testPolicyID},
		{"create", "--name", "x", "--src-pattern", "harness:claude", "--dst-pattern", "shell:git", "--effect", "permit"},
		{"update", testPolicyID, "--name", "x"},
		{"delete", testPolicyID, "--yes"},
	} {
		code, _, _ := runPolicies(t, server, store, "", args...)
		if code != 1 {
			t.Errorf("%v: exit = %d, want 1 (console contacted)", args, code)
		}
	}
	if fake.count() == 0 {
		t.Fatal("expected at least one console request (workspace was auto-picked)")
	}
}

func TestPoliciesResolveWorkspaceByName(t *testing.T) {
	fake, server, _ := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"policies":[],"next_page_token":""}`))
	})
	store := &memoryCredentialStore{server: server.URL, token: workspaceTestToken()}
	code, stdout, stderr := runPolicies(t, server, store, "", "list", "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if fake.count() != 1 || fake.requests[0].Path != typedPoliciesPath() || strings.Contains(fake.requests[0].Query, "workspace_id=") {
		t.Fatalf("requests = %#v", fake.requests)
	}
	if !strings.Contains(stdout, "No policies") {
		t.Fatalf("stdout = %q", stdout)
	}
}

// --- Auth ---

func TestPoliciesNotLoggedIn(t *testing.T) {
	_, server, _ := newFakeConsole(t, failOnRequest(t))
	code, _, stderr := runPolicies(t, server, &memoryCredentialStore{}, "", "list", "--workspace", "Main")
	if code != 1 || !strings.Contains(stderr, "kei login") {
		t.Fatalf("exit = %d stderr=%q", code, stderr)
	}
}

// --- Dispatch ---

func TestPoliciesCommandDispatch(t *testing.T) {
	tests := []struct {
		args []string
		code int
	}{
		{[]string{}, 0}, // help to stdout
		{[]string{"unknown"}, 2},
		{[]string{"list"}, 1}, // no token — workspace auto-picked, fails at credential
		{[]string{"get", "x"}, 1},
		{[]string{"delete", "x"}, 2},
	}
	store := &memoryCredentialStore{}
	for _, tt := range tests {
		var stdout, stderr bytes.Buffer
		if code := runPoliciesCommand(tt.args, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, store); code != tt.code {
			t.Errorf("policies %v exit = %d, want %d", tt.args, code, tt.code)
		}
	}
}

func TestPoliciesUsageListsSubcommands(t *testing.T) {
	var stdout bytes.Buffer
	PrintUsage(&stdout)
	if !strings.Contains(stdout.String(), "kei policies list|get|create|update|delete|import") {
		t.Fatalf("usage missing policies:\n%s", stdout.String())
	}
}

// --- Import ---

const testdataDir = "testdata"

func TestPoliciesImportCodexRealFixture(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	code, stdout, stderr := runPolicies(t, server, store, "", "import", "--from", "codex",
		"--file", filepath.Join(testdataDir, "codex-default.rules"), "--workspace", "Main", "--src", "harness:codex")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "Importing 74 policies") {
		t.Fatalf("want 74 policies, got:\n%s", stdout)
	}
	if !strings.Contains(stdout, "harness:codex") {
		t.Fatalf("missing src pattern:\n%s", stdout)
	}
	if !strings.Contains(stdout, "shell:git worktree add") {
		t.Fatalf("missing expected dst pattern:\n%s", stdout)
	}
	if !strings.Contains(stdout, "permit") {
		t.Fatalf("missing permit effect:\n%s", stdout)
	}
	if strings.Contains(stdout, "deny") {
		t.Fatalf("unexpected deny in all-allow fixture:\n%s", stdout)
	}
	if fake.count() != 0 {
		t.Fatal("dry run made API calls")
	}
}

func TestPoliciesImportOpenCodeRealFixture(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	code, stdout, stderr := runPolicies(t, server, store, "", "import", "--from", "opencode",
		"--file", filepath.Join(testdataDir, "opencode-permission.json"), "--workspace", "Main", "--src", "harness:opencode")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "Importing 28 policies") {
		t.Fatalf("want 28 policies (3 skill + 25 external_directory allows), got:\n%s", stdout)
	}
	if !strings.Contains(stdout, "skill:draft-plan") {
		t.Fatalf("missing skill pattern:\n%s", stdout)
	}
	if !strings.Contains(stdout, "path:/home/user/code/haikei") {
		t.Fatalf("missing path pattern:\n%s", stdout)
	}
	if !strings.Contains(stdout, "permit") {
		t.Fatalf("missing permit effect:\n%s", stdout)
	}
	if fake.count() != 0 {
		t.Fatal("dry run made API calls")
	}
}

func TestPoliciesImportClaudeRealFixture(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	code, stdout, stderr := runPolicies(t, server, store, "", "import", "--from", "claude",
		"--file", filepath.Join(testdataDir, "claude-automode.json"), "--workspace", "Main", "--src", "harness:claude_code")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "Importing 2 policies") {
		t.Fatalf("want 2 policies (2 trailing :* Bash entries; kubectl and helm skipped), got:\n%s", stdout)
	}
	if !strings.Contains(stdout, "shell:terraform destroy") {
		t.Fatalf("missing terraform deny:\n%s", stdout)
	}
	if !strings.Contains(stdout, "shell:git init") {
		t.Fatalf("missing git init deny:\n%s", stdout)
	}
	if !strings.Contains(stdout, "harness:claude_code") {
		t.Fatalf("missing claude_code src pattern:\n%s", stdout)
	}
	if strings.Contains(stdout, "kubectl") {
		t.Fatalf("kubectl mid-wildcard entry should be skipped:\n%s", stdout)
	}
	if strings.Contains(stdout, "helm:") {
		t.Fatalf("helm mid-wildcard entry should be skipped:\n%s", stdout)
	}
	if !strings.Contains(stderr, "skipping") || !strings.Contains(stderr, "kubectl:delete*") {
		t.Fatalf("stderr should warn about skipped kubectl entry: %q", stderr)
	}
	if !strings.Contains(stderr, "helm:*values-prod.yaml*") {
		t.Fatalf("stderr should warn about skipped helm entry: %q", stderr)
	}
	if fake.count() != 0 {
		t.Fatal("dry run made API calls")
	}
}

func TestPoliciesImportOutFlag(t *testing.T) {
	outFile := filepath.Join(t.TempDir(), "policies.json")
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	code, stdout, stderr := runPolicies(t, server, store, "", "import", "--from", "codex",
		"--file", filepath.Join(testdataDir, "codex-default.rules"), "--workspace", "Main", "--out", outFile, "--src", "harness:codex")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "Wrote 74 policies to") {
		t.Fatalf("stdout = %q", stdout)
	}
	data, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read output file: %v", err)
	}
	var policies []map[string]string
	if err := json.Unmarshal(data, &policies); err != nil {
		t.Fatalf("decode output JSON: %v", err)
	}
	if len(policies) != 74 {
		t.Fatalf("output file has %d policies, want 74", len(policies))
	}
	if policies[0]["src_pattern"] != "harness:codex" {
		t.Fatalf("first policy src_pattern = %q", policies[0]["src_pattern"])
	}
	if policies[0]["effect"] != "permit" {
		t.Fatalf("first policy effect = %q", policies[0]["effect"])
	}
	if fake.count() != 0 {
		t.Fatal("--out made API calls")
	}
}

func TestPoliciesImportSrcOverride(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	code, stdout, stderr := runPolicies(t, server, store, "", "import", "--from", "codex",
		"--file", filepath.Join(testdataDir, "codex-default.rules"), "--workspace", "Main",
		"--src", "harness:custom")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "harness:custom") {
		t.Fatalf("missing custom src pattern:\n%s", stdout)
	}
	if strings.Contains(stdout, "harness:codex") {
		t.Fatalf("should not contain default src pattern:\n%s", stdout)
	}
	if fake.count() != 0 {
		t.Fatal("dry run made API calls")
	}
}

func TestPoliciesImportApplyCreatesPolicies(t *testing.T) {
	created := 0
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Method == http.MethodPost && r.Path == typedPoliciesPath() {
			created++
			act, _ := r.Body["action"].(string)
			principal, _ := r.Body["principal"].(map[string]any)
			target, _ := r.Body["target"].(map[string]any)
			if act != "deny" && act != "permit" {
				t.Errorf("action = %q", act)
			}
			if principal["kind"] != "harness" || principal["value"] != "claude_code" {
				t.Errorf("principal = %v; want {kind:harness value:claude_code}", principal)
			}
			if _, ok := target["kind"]; !ok {
				t.Errorf("target missing kind: %v", target)
			}
			for _, legacy := range []string{"src_pattern", "dst_pattern", "effect"} {
				if _, present := r.Body[legacy]; present {
					t.Errorf("body sends legacy field %q: %v", legacy, r.Body)
				}
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","status":"ok"}`))
			return
		}
		t.Errorf("unexpected request %s %s", r.Method, r.Path)
		w.WriteHeader(http.StatusTeapot)
	})
	code, stdout, stderr := runPolicies(t, server, store, "y\n", "import", "--from", "claude",
		"--file", filepath.Join(testdataDir, "claude-automode.json"), "--workspace", "Main", "--apply", "--src", "harness:claude_code")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if created != 2 {
		t.Fatalf("created %d policies, want 2", created)
	}
	if !strings.Contains(stdout, "Created 2 policies") {
		t.Fatalf("stdout = %q", stdout)
	}
}

func TestPoliciesImportApplyDeclined(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		t.Errorf("unexpected request %s %s", r.Method, r.Path)
		w.WriteHeader(http.StatusTeapot)
	})
	code, stdout, stderr := runPolicies(t, server, store, "n\n", "import", "--from", "claude",
		"--file", filepath.Join(testdataDir, "claude-automode.json"), "--workspace", "Main", "--apply", "--src", "harness:claude_code")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "aborted") {
		t.Fatalf("stdout = %q, want aborted", stdout)
	}
	if fake.count() != 0 {
		t.Fatalf("requests = %d, want 0 (no API calls on decline)", fake.count())
	}
}

func TestPoliciesImportRequiresSrc(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	code, _, stderr := runPolicies(t, server, store, "", "import", "--from", "codex", "--workspace", "Main")
	if code != 2 || !strings.Contains(stderr, "--src") || fake.count() != 0 {
		t.Fatalf("exit = %d stderr=%q requests=%d", code, stderr, fake.count())
	}
}

func TestPoliciesImportRequiresFrom(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	code, _, stderr := runPolicies(t, server, store, "", "import", "--workspace", "Main")
	if code != 2 || !strings.Contains(stderr, "--from") || fake.count() != 0 {
		t.Fatalf("exit = %d stderr=%q requests=%d", code, stderr, fake.count())
	}
}

func TestPoliciesImportUnknownHarness(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	code, _, stderr := runPolicies(t, server, store, "", "import", "--from", "unknown", "--workspace", "Main")
	if code != 2 || !strings.Contains(stderr, "claude") || fake.count() != 0 {
		t.Fatalf("exit = %d stderr=%q requests=%d", code, stderr, fake.count())
	}
}

func TestPoliciesImportMissingFile(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	code, _, stderr := runPolicies(t, server, store, "", "import", "--from", "codex",
		"--file", "/nonexistent/path.rules", "--workspace", "Main", "--src", "harness:codex")
	if code != 1 || !strings.Contains(stderr, "not found") || fake.count() != 0 {
		t.Fatalf("exit = %d stderr=%q requests=%d", code, stderr, fake.count())
	}
}

// --- API error ---

// --- Policy JSON fields ---

func TestPolicyUnmarshalAcceptsEffect(t *testing.T) {
	var p policy
	if err := json.Unmarshal([]byte(`{"effect":"deny"}`), &p); err != nil {
		t.Fatal(err)
	}
	if p.Effect != "deny" {
		t.Fatalf("Effect = %q, want deny", p.Effect)
	}
}

func TestPolicyMarshalUsesEffect(t *testing.T) {
	p := policy{Effect: "deny"}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"effect":"deny"`) {
		t.Fatalf("JSON output missing effect field: %s", data)
	}
	if strings.Contains(string(data), `"action"`) {
		t.Fatalf("JSON output should not contain action field: %s", data)
	}
}

func TestPoliciesCreateSendsActionField(t *testing.T) {
	// The typed write body carries the decision in `action` (the typed API has
	// no separate `effect` field) and never the legacy pattern fields.
	var gotBody map[string]any
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		act, _ := r.Body["action"].(string)
		if act != "permit" && act != "deny" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"reason":"invalid_argument","message":"action must be 'permit' or 'deny'"}`))
			return
		}
		gotBody = r.Body
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","status":"ok"}`))
	})
	code, stdout, stderr := runPolicies(t, server, store, "", "create", "--workspace", "Main",
		"--name", "test", "--src-pattern", "harness:claude", "--dst-pattern", "shell:git", "--effect", "permit")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if gotBody == nil || gotBody["action"] != "permit" {
		t.Fatalf("body missing action field: %v", gotBody)
	}
	if _, present := gotBody["effect"]; present {
		t.Fatalf("body sends legacy effect field: %v", gotBody)
	}
	if !strings.Contains(stdout, testPolicyID) {
		t.Fatalf("create output missing policy id: %q", stdout)
	}
}

func TestPoliciesUpdateSendsActionField(t *testing.T) {
	var gotBody map[string]any
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		act, _ := r.Body["action"].(string)
		if act != "deny" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"reason":"invalid_argument","message":"action must be 'permit' or 'deny'"}`))
			return
		}
		gotBody = r.Body
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","name":"test","action":"deny","enabled":true}`))
	})
	code, _, stderr := runPolicies(t, server, store, "", "update", testPolicyID, "--workspace", "Main", "--effect", "deny")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if gotBody == nil || gotBody["action"] != "deny" {
		t.Fatalf("body missing action field: %v", gotBody)
	}
	if _, present := gotBody["effect"]; present {
		t.Fatalf("body sends legacy effect field: %v", gotBody)
	}
}

func TestPoliciesSurfacesAPIError(t *testing.T) {
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"reason":"invalid_argument","message":"effect must be permit or deny"}`))
	})
	code, _, stderr := runPolicies(t, server, store, "", "create", "--workspace", "Main",
		"--name", "x", "--src-pattern", "harness:claude", "--dst-pattern", "shell:git", "--effect", "permit")
	if code != 1 || !strings.Contains(stderr, "effect must be permit or deny") || !strings.Contains(stderr, "400") {
		t.Fatalf("exit = %d stderr=%q", code, stderr)
	}
}

func TestPoliciesImportPrintsDefaultScope(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	code, stdout, stderr := runPolicies(t, server, store, "", "import", "--from", "codex",
		"--file", filepath.Join(testdataDir, "codex-default.rules"), "--workspace", "Main", "--src", "harness:codex")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if want := "Scope: src harness:codex (only that harness; pass --src harness:* to share these rules with every harness)"; !strings.Contains(stdout, want) {
		t.Fatalf("stdout missing %q:\n%s", want, stdout)
	}
	if fake.count() != 0 {
		t.Fatal("dry run made API calls")
	}
}

func TestPoliciesImportSrcHarnessStarSharesRules(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	code, stdout, stderr := runPolicies(t, server, store, "", "import", "--from", "codex",
		"--file", filepath.Join(testdataDir, "codex-default.rules"), "--workspace", "Main",
		"--src", "harness:*")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "Scope: src harness:* (shared with every harness)") {
		t.Fatalf("missing shared scope line:\n%s", stdout)
	}
	if strings.Contains(stdout, "harness:codex") {
		t.Fatalf("default src still used:\n%s", stdout)
	}
	if fake.count() != 0 {
		t.Fatal("dry run made API calls")
	}
}
