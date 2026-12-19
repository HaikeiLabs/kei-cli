package app

// Tests for kei workspaces get, update and delete, and for kei workspaces use
// accepting an ID (HAI-1457). The fake server mirrors the catalog: the org
// workspaces list for name-or-ID resolution, the billing GET
// /api/v1/workspaces/{org} whose {id} is an organization id, and the org
// PATCH/DELETE route /api/v1/organizations/{org}/workspaces/{ws}.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// scratchWorkspaceID is the ID of a second, non-default workspace used for
// update and delete tests.
const scratchWorkspaceID = "33333333-3333-3333-3333-333333333333"

// workspaceListWithScratchResponse is the catalog's GET .../workspaces body
// with a second, non-default workspace.
const workspaceListWithScratchResponse = `[{"id":"` + testWorkspaceID + `","org_id":"org-1","name":"Main","is_default":true,"created_at":"2026-12-01T10:00:00Z","updated_at":"2026-12-02T10:00:00Z","agent_count":2,"installation_count":1},{"id":"` + scratchWorkspaceID + `","org_id":"org-1","name":"Scratch","is_default":false,"created_at":"2026-12-01T10:00:00Z","updated_at":"2026-12-02T10:00:00Z","agent_count":0,"installation_count":0}]`

// workspaceBillingResponse is the billing GET /api/v1/workspaces/{org} body:
// the row is the ORGANIZATION's billing profile.
const workspaceBillingResponse = `{"id":"org-1","name":"Haikei","plan":"enterprise","seats":25,"billing_email":"billing@example.com","stripe_customer_id":"cus_123","subscription_status":"active","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`

// workspaceUpdateResponse is the PATCH .../workspaces/{ws}?update_mask=name
// response: the renamed workspace row.
const workspaceUpdateResponse = `{"id":"` + scratchWorkspaceID + `","org_id":"org-1","name":"Renamed","is_default":false,"created_at":"2026-12-01T10:00:00Z","updated_at":"2026-12-19T10:00:00Z"}`

// requireBillingRoute asserts the billing GET /api/v1/workspaces/{org}
// request: the {id} is the session organization id.
func requireBillingRoute(t *testing.T, r *http.Request) {
	t.Helper()
	requireBearer(t, r)
	if r.Method != http.MethodGet || r.URL.Path != "/api/v1/workspaces/org-1" {
		t.Fatalf("request = %s %s, want GET /api/v1/workspaces/org-1", r.Method, r.URL.Path)
	}
}

// respondGetServer serves the org workspaces list plus the routes a command
// fetches: name the route key ("billing", "patch", "delete") to what it
// should answer with; nil fails the test as an unexpected request.
func respondGetServer(t *testing.T, extra map[string]func(w http.ResponseWriter, r *http.Request)) (*httptest.Server, *memoryCredentialStore) {
	t.Helper()
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListWithScratchResponse))
		case r.URL.Path == "/api/v1/workspaces/org-1":
			if extra["billing"] == nil {
				t.Fatalf("unexpected billing request: %s %s", r.Method, r.URL.Path)
			}
			extra["billing"](w, r)
		case r.URL.Path == "/api/v1/organizations/org-1/workspaces/"+scratchWorkspaceID:
			if extra["scratch"] == nil {
				t.Fatalf("unexpected scratch request: %s %s", r.Method, r.URL.Path)
			}
			extra["scratch"](w, r)
		case r.URL.Path == "/api/v1/organizations/org-1/workspaces/"+testWorkspaceID:
			if extra["main"] == nil {
				t.Fatalf("unexpected main request: %s %s", r.Method, r.URL.Path)
			}
			extra["main"](w, r)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	return server, store
}

func TestWorkspacesGetShowsWorkspaceAndBilling(t *testing.T) {
	server, store := respondGetServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"billing": func(w http.ResponseWriter, r *http.Request) {
			requireBillingRoute(t, r)
			_, _ = w.Write([]byte(workspaceBillingResponse))
		},
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"get", "Main"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d, stderr=%s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{"Main", testWorkspaceID, "org-1", "enterprise", "25", "billing@example.com", "active"} {
		if !strings.Contains(out, want) {
			t.Fatalf("get output missing %q:\n%s", want, out)
		}
	}
}

func TestWorkspacesGetByWorkspaceID(t *testing.T) {
	server, store := respondGetServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"billing": func(w http.ResponseWriter, r *http.Request) {
			requireBillingRoute(t, r)
			_, _ = w.Write([]byte(workspaceBillingResponse))
		},
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"get", testWorkspaceID}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d, stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Main") {
		t.Fatalf("get by ID output missing the workspace name:\n%s", stdout.String())
	}
}

func TestWorkspacesGetJSON(t *testing.T) {
	server, store := respondGetServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"billing": func(w http.ResponseWriter, r *http.Request) {
			requireBillingRoute(t, r)
			_, _ = w.Write([]byte(workspaceBillingResponse))
		},
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"get", "Main", "--json"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d, stderr=%s", code, stderr.String())
	}
	var got struct {
		ID                 string `json:"id"`
		OrgID              string `json:"org_id"`
		Name               string `json:"name"`
		IsDefault          bool   `json:"is_default"`
		Plan               string `json:"plan"`
		Seats              int    `json:"seats"`
		BillingEmail       string `json:"billing_email"`
		StripeCustomerID   string `json:"stripe_customer_id"`
		SubscriptionStatus string `json:"subscription_status"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("decode get --json output: %v\n%s", err, stdout.String())
	}
	if got.ID != testWorkspaceID || got.OrgID != "org-1" || got.Name != "Main" || !got.IsDefault ||
		got.Plan != "enterprise" || got.Seats != 25 || got.BillingEmail != "billing@example.com" ||
		got.StripeCustomerID != "cus_123" || got.SubscriptionStatus != "active" {
		t.Fatalf("unexpected get --json output: %+v", got)
	}
}

func TestWorkspacesGetUnknownWorkspace(t *testing.T) {
	server, store := respondGetServer(t, nil)
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"get", "Nope"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d, want 1; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "Main") || !strings.Contains(stderr.String(), testWorkspaceID) {
		t.Fatalf("unknown-workspace error should list available workspaces: %q", stderr.String())
	}
}

func TestWorkspacesGetBlankWorkspace(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected request for a blank workspace: %s %s", r.Method, r.URL.Path)
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"get", "  "}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 2 {
		t.Fatalf("exit=%d, want 2; stderr=%s", code, stderr.String())
	}
}

func TestWorkspacesGetBillingForbidden(t *testing.T) {
	server, store := respondGetServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"billing": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"caller is not a member of this organization"}`))
		},
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"get", "Main"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d, want 1; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "caller is not a member of this organization") {
		t.Fatalf("403 message = %q", stderr.String())
	}
}

func TestWorkspacesGetBillingNotFound(t *testing.T) {
	server, store := respondGetServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"billing": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"workspace not found"}`))
		},
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"get", "Main"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d, want 1; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "workspace not found") {
		t.Fatalf("404 message = %q", stderr.String())
	}
}

func TestWorkspacesUpdateRenamesWorkspace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server, store := respondGetServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"scratch": func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPatch {
				t.Fatalf("request = %s, want PATCH", r.Method)
			}
			if got := r.URL.Query().Get("update_mask"); got != "name" {
				t.Fatalf("update_mask = %q, want name", got)
			}
			if body := readBody(t, r); body != `{"name":"Renamed"}` {
				t.Fatalf("PATCH body = %s", body)
			}
			requireBearer(t, r)
			_, _ = w.Write([]byte(workspaceUpdateResponse))
		},
	})
	// The renamed workspace is also the saved current one; the CLI should
	// refresh the saved name.
	if err := saveCurrentWorkspace(server.URL, "Scratch"); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"update", "Scratch", "--name", "Renamed"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d, stderr=%s", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "Scratch") || !strings.Contains(out, "Renamed") || !strings.Contains(out, scratchWorkspaceID) {
		t.Fatalf("update output should name old, new and the workspace ID:\n%s", out)
	}
	if got, err := loadCurrentWorkspace(server.URL); err != nil || got != "Renamed" {
		t.Fatalf("saved current workspace = %q (err %v), want Renamed", got, err)
	}
}

func TestWorkspacesUpdateJSON(t *testing.T) {
	server, store := respondGetServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"scratch": func(w http.ResponseWriter, r *http.Request) {
			if got := r.URL.Query().Get("update_mask"); got != "name" {
				t.Fatalf("update_mask = %q, want name", got)
			}
			_, _ = w.Write([]byte(workspaceUpdateResponse))
		},
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"update", "Scratch", "--name", "Renamed", "--json"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d, stderr=%s", code, stderr.String())
	}
	var got struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("decode update --json output: %v\n%s", err, stdout.String())
	}
	if got.ID != scratchWorkspaceID || got.Name != "Renamed" {
		t.Fatalf("unexpected update --json output: %+v", got)
	}
}

func TestWorkspacesUpdateRequiresName(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected request without --name: %s %s", r.Method, r.URL.Path)
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"update", "Scratch"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 2 {
		t.Fatalf("exit=%d, want 2; stderr=%s", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := runWorkspaceCommand([]string{"update", "Scratch", "--name", "   "}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 2 {
		t.Fatalf("blank --name exit=%d, want 2; stderr=%s", code, stderr.String())
	}
}

func TestWorkspacesUpdateConflict(t *testing.T) {
	server, store := respondGetServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"scratch": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"a workspace with this name already exists"}`))
		},
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"update", "Scratch", "--name", "Main"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d, want 1; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "a workspace with this name already exists") {
		t.Fatalf("409 message = %q", stderr.String())
	}
}

func TestWorkspacesDeleteConfirmsAndDeletes(t *testing.T) {
	// confirmWrite only reads y/N from a terminal; the confirm gate itself is
	// covered by TestWorkspacesDeleteRequiresYes. With --yes the delete goes
	// through and the success line names the workspace.
	server, store := respondGetServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"scratch": func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodDelete {
				t.Fatalf("request = %s, want DELETE", r.Method)
			}
			requireBearer(t, r)
			w.WriteHeader(http.StatusNoContent)
		},
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"delete", "Scratch", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d, stderr=%s", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "Scratch") || !strings.Contains(out, scratchWorkspaceID) {
		t.Fatalf("delete output should show the workspace name and ID:\n%s", out)
	}
}

func TestWorkspacesDeleteRequiresYes(t *testing.T) {
	server, store := respondGetServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"scratch": func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("delete sent without --yes: %s %s", r.Method, r.URL.Path)
		},
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"delete", "Scratch"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 2 {
		t.Fatalf("exit=%d, want 2; stderr=%s", code, stderr.String())
	}
	if t.Failed() {
		t.Fatal("a DELETE reached the fake server before --yes")
	}
	if !strings.Contains(stderr.String(), "Delete workspace") {
		t.Fatalf("confirm prompt = %q", stderr.String())
	}
}

func TestWorkspacesDeleteJSON(t *testing.T) {
	server, store := respondGetServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"scratch": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		},
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"delete", "Scratch", "--json", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d, stderr=%s", code, stderr.String())
	}
	var got map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("decode delete --json output: %v\n%s", err, stdout.String())
	}
	if got["id"] != scratchWorkspaceID || got["name"] != "Scratch" || got["status"] != "deleted" {
		t.Fatalf("unexpected delete --json output: %v", got)
	}
}

func TestWorkspacesDeleteRefusesDefaultWorkspace(t *testing.T) {
	server, store := respondGetServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"main": func(w http.ResponseWriter, r *http.Request) {
			t.Fatalf("delete sent for the default workspace: %s %s", r.Method, r.URL.Path)
		},
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"delete", "Main", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d, want 1; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "default workspace") {
		t.Fatalf("default-workspace message = %q", stderr.String())
	}
}

func TestWorkspacesDeleteForbidden(t *testing.T) {
	server, store := respondGetServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"scratch": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"caller is not an organization admin"}`))
		},
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"delete", "Scratch", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d, want 1; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "caller is not an organization admin") {
		t.Fatalf("403 message = %q", stderr.String())
	}
}

func TestWorkspacesDeleteNotFound(t *testing.T) {
	server, store := respondGetServer(t, map[string]func(w http.ResponseWriter, r *http.Request){
		"scratch": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"workspace not found"}`))
		},
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"delete", "Scratch", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d, want 1; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "workspace not found") {
		t.Fatalf("404 message = %q", stderr.String())
	}
}

func TestWorkspacesUseAcceptsID(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server, store := respondGetServer(t, nil)
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"use", scratchWorkspaceID}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d, stderr=%s", code, stderr.String())
	}
	if got, err := loadCurrentWorkspace(server.URL); err != nil || got != "Scratch" {
		t.Fatalf("saved current workspace = %q (err %v), want Scratch", got, err)
	}
	if !strings.Contains(stdout.String(), "Scratch") {
		t.Fatalf("use output should show the workspace name: %q", stdout.String())
	}
}

func TestWorkspacesUseBlank(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected request for a blank workspace: %s %s", r.Method, r.URL.Path)
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"use", ""}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 2 {
		t.Fatalf("exit=%d, want 2; stderr=%s", code, stderr.String())
	}
}
