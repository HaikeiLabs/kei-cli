package app

// Tests for kei workspaces get and update, and for kei workspaces use
// accepting an ID (HAI-1457). The fake server mirrors the catalog: the org
// workspaces list for name-or-ID resolution and the org PATCH route
// /api/v1/organizations/{org}/workspaces/{ws}. There is no delete here:
// `kei workspaces delete` is removed from the CLI until the server stops
// leaving agents, groups and policies behind when a workspace is deleted.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// scratchWorkspaceID is the ID of a second, non-default workspace used for
// update tests.
const scratchWorkspaceID = "33333333-3333-3333-3333-333333333333"

// workspaceListWithScratchResponse is the catalog's GET .../workspaces body
// with a second, non-default workspace.
const workspaceListWithScratchResponse = `[{"id":"` + testWorkspaceID + `","org_id":"org-1","name":"Main","is_default":true,"created_at":"2026-12-01T10:00:00Z","updated_at":"2026-12-02T10:00:00Z","agent_count":2,"installation_count":1},{"id":"` + scratchWorkspaceID + `","org_id":"org-1","name":"Scratch","is_default":false,"created_at":"2026-12-01T10:00:00Z","updated_at":"2026-12-02T10:00:00Z","agent_count":0,"installation_count":0}]`

// workspaceUpdateResponse is the PATCH .../workspaces/{ws}?update_mask=name
// response: the renamed workspace row.
const workspaceUpdateResponse = `{"id":"` + scratchWorkspaceID + `","org_id":"org-1","name":"Renamed","is_default":false,"created_at":"2026-12-01T10:00:00Z","updated_at":"2026-12-19T10:00:00Z"}`

// letteredWorkspaceID is a workspace UUID containing hex letters, so the
// uppercase, undashed and {braced} forms the server accepts are
// distinguishable from the canonical row the org workspaces list stores.
const letteredWorkspaceID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"

// workspaceListLetterIDResponse is the org workspaces list with a single
// workspace carrying that ID.
const workspaceListLetterIDResponse = `[{"id":"` + letteredWorkspaceID + `","org_id":"org-1","name":"Main","is_default":true,"created_at":"2026-12-01T10:00:00Z","updated_at":"2026-12-02T10:00:00Z","agent_count":2,"installation_count":1}]`

// letteredUpdateResponse is the PATCH response renaming that workspace.
const letteredUpdateResponse = `{"id":"` + letteredWorkspaceID + `","org_id":"org-1","name":"Renamed","is_default":true,"created_at":"2026-12-01T10:00:00Z","updated_at":"2026-12-19T10:00:00Z"}`

// TestWorkspacesTypedIDVariantsResolve covers get, update and use accepting
// a WORKSPACE typed in the UUID forms the server accepts (uppercase,
// undashed, {braced}): resolution matches on the parsed canonical form, so
// the commands find the workspace instead of erroring 'not found'.
func TestWorkspacesTypedIDVariantsResolve(t *testing.T) {
	cases := []struct {
		name  string
		typed string
		run   func(*httptest.Server, *memoryCredentialStore, *bytes.Buffer, *bytes.Buffer) int
		check func(*testing.T, *httptest.Server, string)
	}{
		{
			name:  "get braced",
			typed: "{" + strings.ToUpper(letteredWorkspaceID) + "}",
			run: func(server *httptest.Server, store *memoryCredentialStore, stdout, stderr *bytes.Buffer) int {
				return runWorkspaceCommand([]string{"get", "{" + strings.ToUpper(letteredWorkspaceID) + "}"}, stdout, stderr, strings.NewReader(""), server.Client(), store)
			},
			check: func(t *testing.T, server *httptest.Server, out string) {
				if !strings.Contains(out, "Main") || !strings.Contains(out, letteredWorkspaceID) {
					t.Fatalf("get output = %q", out)
				}
			},
		},
		{
			name:  "update uppercase",
			typed: strings.ToUpper(letteredWorkspaceID),
			run: func(server *httptest.Server, store *memoryCredentialStore, stdout, stderr *bytes.Buffer) int {
				return runWorkspaceCommand([]string{"update", strings.ToUpper(letteredWorkspaceID), "--name", "Renamed"}, stdout, stderr, strings.NewReader(""), server.Client(), store)
			},
			check: func(t *testing.T, server *httptest.Server, out string) {
				if !strings.Contains(out, "Renamed workspace Main") {
					t.Fatalf("update output = %q", out)
				}
			},
		},
		{
			name:  "use undashed",
			typed: strings.ReplaceAll(letteredWorkspaceID, "-", ""),
			run: func(server *httptest.Server, store *memoryCredentialStore, stdout, stderr *bytes.Buffer) int {
				return runWorkspaceCommand([]string{"use", strings.ReplaceAll(letteredWorkspaceID, "-", "")}, stdout, stderr, strings.NewReader(""), server.Client(), store)
			},
			check: func(t *testing.T, server *httptest.Server, out string) {
				if !strings.Contains(out, "Main") {
					t.Fatalf("use output = %q", out)
				}
				if saved, err := loadCurrentWorkspace(server.URL); err != nil || saved != "Main" {
					t.Fatalf("saved current workspace = %q (err %v), want Main", saved, err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/api/v1/organizations/org-1/workspaces":
					requireOrgWorkspacesList(t, r)
					_, _ = w.Write([]byte(workspaceListLetterIDResponse))
				case r.URL.Path == "/api/v1/organizations/org-1/workspaces/"+letteredWorkspaceID:
					if r.Method != http.MethodPatch {
						t.Fatalf("request = %s, want PATCH", r.Method)
					}
					if got := r.URL.Query().Get("update_mask"); got != "name" {
						t.Fatalf("update_mask = %q, want name", got)
					}
					_, _ = w.Write([]byte(letteredUpdateResponse))
				default:
					t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
			})
			var stdout, stderr bytes.Buffer
			if code := tc.run(server, store, &stdout, &stderr); code != 0 {
				t.Fatalf("exit=%d, stderr=%s", code, stderr.String())
			}
			tc.check(t, server, stdout.String())
		})
	}
}

// respondGetServer serves the org workspaces list plus the routes a command
// mutates: name the route key ("patch") for what it should answer with; nil
// fails the test as an unexpected request. There is deliberately no billing
// case: kei workspaces get reads the resolved row alone, so a billing
// request would fail the test.
func respondGetServer(t *testing.T, extra map[string]func(w http.ResponseWriter, r *http.Request)) (*httptest.Server, *memoryCredentialStore) {
	t.Helper()
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListWithScratchResponse))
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

func TestWorkspacesGetShowsWorkspace(t *testing.T) {
	server, store := respondGetServer(t, nil)
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"get", "Main"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d, stderr=%s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{"Main", testWorkspaceID, "org-1", "true"} {
		if !strings.Contains(out, want) {
			t.Fatalf("get output missing %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"Plan", "Seats", "billing", "Stripe", "Subscription"} {
		if strings.Contains(out, not) {
			t.Fatalf("get output should not show organization billing data (%q):\n%s", not, out)
		}
	}
}

func TestWorkspacesGetByWorkspaceID(t *testing.T) {
	server, store := respondGetServer(t, nil)
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"get", testWorkspaceID}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d, stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Main") {
		t.Fatalf("get by ID output missing the workspace name:\n%s", stdout.String())
	}
}

func TestWorkspacesGetJSON(t *testing.T) {
	server, store := respondGetServer(t, nil)
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"get", "Main", "--json"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d, stderr=%s", code, stderr.String())
	}
	raw := stdout.String()
	var got struct {
		ID        string `json:"id"`
		OrgID     string `json:"org_id"`
		Name      string `json:"name"`
		IsDefault bool   `json:"is_default"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("decode get --json output: %v\n%s", err, raw)
	}
	if got.ID != testWorkspaceID || got.OrgID != "org-1" || got.Name != "Main" || !got.IsDefault {
		t.Fatalf("unexpected get --json output: %+v", got)
	}
	for _, not := range []string{"plan", "seats", "billing_email", "stripe_customer_id", "subscription_status"} {
		if strings.Contains(raw, not) {
			t.Fatalf("get --json output should not include billing key %q:\n%s", not, raw)
		}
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

func TestWorkspacesUpdateRenamesWorkspace(t *testing.T) {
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
	// --json must refresh the saved current workspace too, so the refresh
	// runs before the JSON output, not after an early return.
	if err := saveCurrentWorkspace(server.URL, "Scratch"); err != nil {
		t.Fatal(err)
	}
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
	if saved, err := loadCurrentWorkspace(server.URL); err != nil || saved != "Renamed" {
		t.Fatalf("saved current workspace = %q (err %v), want Renamed after --json", saved, err)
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

func TestWorkspacesUseAcceptsID(t *testing.T) {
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
