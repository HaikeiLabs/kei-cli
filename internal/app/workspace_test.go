package app

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkspaceNameOrIDResolution(t *testing.T) {
	const id = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	const otherID = "bbbbbbbb-cccc-dddd-eeee-ffffffffffff"
	const idName = "{CCCCCCCC-DDDD-EEEE-FFFF-AAAAAAAAAAAA}"
	const unmatchedIDName = "{DDDDDDDD-EEEE-FFFF-AAAA-BBBBBBBBBBBB}"
	server, _ := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireOrgWorkspacesList(t, r)
		_, _ = io.WriteString(w, `[{"id":"`+id+`","name":"Main"},{"id":"`+otherID+`","name":"`+idName+`"},{"id":"cccccccc-dddd-eeee-ffff-aaaaaaaaaaaa","name":"`+unmatchedIDName+`"}]`)
	})
	for _, tc := range []struct{ value, want string }{
		{"Main", id}, {id, id}, {strings.ToUpper(id), id},
		{strings.ReplaceAll(id, "-", ""), id}, {"{" + id + "}", id},
		{idName, "cccccccc-dddd-eeee-ffff-aaaaaaaaaaaa"},
		{unmatchedIDName, "cccccccc-dddd-eeee-ffff-aaaaaaaaaaaa"},
	} {
		t.Run(tc.value, func(t *testing.T) {
			ws, err := resolveWorkspaceRow(context.Background(), server.Client(), server.URL, testToken("org-1"), tc.value)
			if err != nil || ws.ID != tc.want {
				t.Fatalf("resolve %q = %q, %v; want %q", tc.value, ws.ID, err, tc.want)
			}
		})
	}
	ws, err := resolveWorkspaceRow(context.Background(), server.Client(), server.URL, testToken("org-1"), strings.ToUpper(otherID))
	if err != nil || ws.ID != otherID { // ID wins even when typed in another form.
		t.Fatalf("ID precedence = %q, %v", ws.ID, err)
	}
}

func TestWorkspaceSelectionEmptyOrganization(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireOrgWorkspacesList(t, r)
		_, _ = io.WriteString(w, `[]`)
	})
	var out, errout bytes.Buffer
	rc := runBotCredentialCommand([]string{"--installation", testWorkspaceID, "--workspace", "prod"}, &out, &errout, server.Client(), store)
	if rc != 1 || !strings.Contains(errout.String(), "no workspaces found; use kei workspaces list") {
		t.Fatalf("exit = %d, stderr = %q", rc, errout.String())
	}
}

func TestBotCredentialUnknownLegacyWorkspaceID(t *testing.T) {
	const missing = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	credentialRequests := 0
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ":issueCredential") {
			credentialRequests++
			http.Error(w, "unexpected credential request", http.StatusInternalServerError)
			return
		}
		requireOrgWorkspacesList(t, r)
		_, _ = io.WriteString(w, workspaceListResponse)
	})
	t.Setenv("KEI_WORKSPACE_ID", missing)
	var out, errout bytes.Buffer
	rc := runBotCredentialCommand([]string{"--installation", testWorkspaceID}, &out, &errout, server.Client(), store)
	if rc != 1 || !strings.Contains(errout.String(), "kei workspaces list") || !strings.Contains(errout.String(), "deprecated") || credentialRequests != 0 {
		t.Fatalf("exit = %d, stderr = %q, credential requests = %d", rc, errout.String(), credentialRequests)
	}
}

func TestBotInitWorkspaceID(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			_, _ = io.WriteString(w, workspaceListResponse)
		case "/api/v1/organizations/org-1/runtime-installations":
			if !strings.Contains(readBody(t, r), `"workspace_id":"`+testWorkspaceID+`"`) {
				t.Error("installation request did not use the resolved workspace ID")
			}
			_, _ = io.WriteString(w, `{"id":"installation-123","platform":"cli","display_name":"test"}`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
	})
	var out, errout bytes.Buffer
	if rc := runBotInitCommand([]string{"--platform", "cli", "--name", "test", "--workspace", testWorkspaceID}, &out, &errout, server.Client(), store); rc != 0 {
		t.Fatalf("exit = %d, stderr = %q", rc, errout.String())
	}
}

func TestConnectWorkspaceID(t *testing.T) {
	server, store := connectConsole(t)
	t.Setenv("HOME", t.TempDir())
	var order []string
	steps := recordingConnectSteps(&order)
	init := steps.initInstallation
	steps.initInstallation = func(flow *connectFlow) error {
		if flow.workspaceID != testWorkspaceID {
			t.Errorf("workspace ID = %q", flow.workspaceID)
		}
		return init(flow)
	}
	var out, errout bytes.Buffer
	if rc := runConnectCommand([]string{"claude-code", "--workspace", testWorkspaceID, "--yes"}, &out, &errout, strings.NewReader(""), server.Client(), store, steps); rc != 0 || len(order) == 0 {
		t.Fatalf("exit = %d, stderr = %q, steps = %v", rc, errout.String(), order)
	}
}

func TestWorkspaceUnknownIDAcrossCommands(t *testing.T) {
	const missing = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireOrgWorkspacesList(t, r)
		_, _ = io.WriteString(w, workspaceListResponse)
	})
	for _, tc := range []struct {
		name string
		run  func(*bytes.Buffer, *bytes.Buffer) int
	}{
		{"bot credential", func(out, err *bytes.Buffer) int {
			return runBotCredentialCommand([]string{"--installation", testWorkspaceID, "--workspace", missing}, out, err, server.Client(), store)
		}},
		{"overview", func(out, err *bytes.Buffer) int {
			return runOverviewCommand([]string{"--workspace", missing}, out, err, server.Client(), store)
		}},
		{"groups list", func(out, err *bytes.Buffer) int {
			return runGroupsCommand([]string{"list", "--workspace", missing}, out, err, strings.NewReader(""), server.Client(), store)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errout bytes.Buffer
			if rc := tc.run(&out, &errout); rc != 1 || !strings.Contains(errout.String(), "workspace \""+missing+"\" not found; use kei workspaces list") {
				t.Fatalf("exit = %d, stderr = %q", rc, errout.String())
			}
		})
	}
}

func TestWorkspaceIDAcrossCommands(t *testing.T) {
	const installationID = "12345678-1234-1234-1234-123456789012"
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			_, _ = io.WriteString(w, workspaceListResponse)
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/overview":
			_, _ = io.WriteString(w, overviewExampleBody)
		case "/api/v1/organizations/org-1/runtime-installations/" + installationID + ":issueCredential":
			if !strings.Contains(readBody(t, r), `"workspace_id":"`+testWorkspaceID+`"`) {
				t.Error("credential request did not use the resolved workspace ID")
			}
			_, _ = io.WriteString(w, `{"runtime_token":"test-token"}`)
		case "/api/v1/groups":
			if r.URL.Query().Get("workspace_id") != testWorkspaceID {
				t.Errorf("workspace_id = %q", r.URL.Query().Get("workspace_id"))
			}
			_, _ = io.WriteString(w, testGroupsJSON())
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/groups/" + testGroupID + "/service-principals":
			_, _ = io.WriteString(w, `{"service_principals":[]}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusNotFound)
		}
	})
	for _, tc := range []struct {
		name string
		run  func(*bytes.Buffer, *bytes.Buffer) int
	}{
		{"bot credential", func(out, err *bytes.Buffer) int {
			return runBotCredentialCommand([]string{"--installation", installationID, "--workspace", testWorkspaceID}, out, err, server.Client(), store)
		}},
		{"overview", func(out, err *bytes.Buffer) int {
			return runOverviewCommand([]string{"--workspace", testWorkspaceID}, out, err, server.Client(), store)
		}},
		{"groups list", func(out, err *bytes.Buffer) int {
			return runGroupsCommand([]string{"list", "--workspace", testWorkspaceID}, out, err, strings.NewReader(""), server.Client(), store)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errout bytes.Buffer
			if rc := tc.run(&out, &errout); rc != 0 {
				t.Fatalf("exit = %d, stderr = %q", rc, errout.String())
			}
		})
	}
}

// newWorkspaceServer is a fake Kei host for the workspaces commands: the CLI
// token carries org-1, so every org-scoped request uses that id.
func newWorkspaceServer(t *testing.T, respond func(w http.ResponseWriter, r *http.Request)) (*httptest.Server, *memoryCredentialStore) {
	t.Helper()
	// The saved current-workspace file lives under HOME; every workspaces
	// test gets its own so tests cannot read (or refresh) the developer's
	// real saved workspace.
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respond(w, r)
	}))
	t.Cleanup(server.Close)
	t.Setenv("KEI_WEB_URL", server.URL)
	t.Setenv("KEI_WORKSPACE", "")
	t.Setenv("KEI_WORKSPACE_ID", "")
	return server, &memoryCredentialStore{server: server.URL, token: testToken("org-1")}
}

// requireOrgWorkspacesList asserts the org workspaces list request the
// name-or-ID resolver makes first.
func requireOrgWorkspacesList(t *testing.T, r *http.Request) {
	t.Helper()
	requireBearer(t, r)
	if r.Method != http.MethodGet || r.URL.Path != "/api/v1/organizations/org-1/workspaces" {
		t.Fatalf("request = %s %s", r.Method, r.URL.Path)
	}
}

// requireWorkspaceMembersRoute asserts the org-scoped workspace members route
// the members commands call after resolving WORKSPACE.
func requireWorkspaceMembersRoute(t *testing.T, r *http.Request, method string) {
	t.Helper()
	requireBearer(t, r)
	want := "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members"
	if r.Method != method || r.URL.Path != want {
		t.Fatalf("request = %s %s, want %s %s", r.Method, r.URL.Path, method, want)
	}
}

// workspaceListResponse is the catalog's GET .../workspaces body: one default
// workspace named Main.
const workspaceListResponse = `[{"id":"` + testWorkspaceID + `","org_id":"org-1","name":"Main","is_default":true,"created_at":"2026-12-01T10:00:00Z","updated_at":"2026-12-02T10:00:00Z","agent_count":2,"installation_count":1}]`

// readBody drains and returns a fake request's body.
func readBody(t *testing.T, r *http.Request) string {
	t.Helper()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("read request body: %v", err)
	}
	return string(body)
}

// workspaceMembersResponse is the catalog's GET .../members body. The second
// row has no email: the field is optional (omitempty).
const workspaceMembersResponse = `[
	{"workspace_id":"` + testWorkspaceID + `","user_id":"55555555-5555-5555-5555-555555555555","email":"ada@example.com","role":"member","joined_at":"2026-12-10T10:00:00Z"},
	{"workspace_id":"` + testWorkspaceID + `","user_id":"66666666-6666-6666-6666-666666666666","role":"admin","joined_at":"2026-12-11T10:00:00Z"}
]`

// workspaceMembersOtherResponse lists only the second row, so add tests can
// serve a members list that does not contain the user being added.
const workspaceMembersOtherResponse = `[
	{"workspace_id":"` + testWorkspaceID + `","user_id":"66666666-6666-6666-6666-666666666666","role":"admin","joined_at":"2026-12-11T10:00:00Z"}
]`

// variantAdminID is an admin member whose UUID contains hex letters, so the
// uppercase, undashed and {braced} forms the server accepts are
// distinguishable from the canonical form the members list stores.
const variantAdminID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"

// workspaceMembersVariantAdminResponse lists only that admin.
const workspaceMembersVariantAdminResponse = `[
	{"workspace_id":"` + testWorkspaceID + `","user_id":"` + variantAdminID + `","email":"grace@example.com","role":"admin","joined_at":"2026-12-11T10:00:00Z"}
]`

// requireMembersGet serves the members GET the add command makes before it
// writes, so it can refuse to overwrite an existing member's role.
func requireMembersGet(t *testing.T, w http.ResponseWriter, r *http.Request, body string) {
	t.Helper()
	requireWorkspaceMembersRoute(t, r, http.MethodGet)
	_, _ = w.Write([]byte(body))
}

func TestWorkspacesMembersListShowsMembers(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			requireWorkspaceMembersRoute(t, r, http.MethodGet)
			_, _ = w.Write([]byte(workspaceMembersResponse))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "list", "Main"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	out := stdout.String() + stderr.String()
	for _, want := range []string{
		"55555555-5555-5555-5555-555555555555", "ada@example.com", "member",
		"66666666-6666-6666-6666-666666666666", "admin", "2026-12-10T10:00:00Z",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("members list output missing %q: %q", want, out)
		}
	}
}

func TestWorkspacesMembersListJSON(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			requireWorkspaceMembersRoute(t, r, http.MethodGet)
			_, _ = w.Write([]byte(workspaceMembersResponse))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "list", testWorkspaceID, "--json"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		`"workspace_id":"` + testWorkspaceID + `"`,
		`"user_id":"55555555-5555-5555-5555-555555555555"`,
		`"email":"ada@example.com"`,
		`"role":"member"`,
		`"joined_at":"2026-12-10T10:00:00Z"`,
		`"user_id":"66666666-6666-6666-6666-666666666666"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("members list --json missing %q: %q", want, out)
		}
	}
}

func TestWorkspacesMembersListEmpty(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			requireWorkspaceMembersRoute(t, r, http.MethodGet)
			_, _ = w.Write([]byte(`[]`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "list", "Main"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "No members.") {
		t.Fatalf("empty members list output = %q, want a No members line", stdout.String())
	}
}

func TestWorkspacesMembersListJSONEmpty(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			requireWorkspaceMembersRoute(t, r, http.MethodGet)
			_, _ = w.Write([]byte(`[]`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "list", "Main", "--json"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "[]" {
		t.Fatalf("empty members list --json = %q, want []", stdout.String())
	}
}

func TestWorkspacesMembersListUnknownWorkspace(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireOrgWorkspacesList(t, r)
		_, _ = w.Write([]byte(workspaceListResponse))
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "list", "missing"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d, want 1; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "Main") || !strings.Contains(stderr.String(), testWorkspaceID) {
		t.Fatalf("unknown workspace error = %q, want available workspaces listed", stderr.String())
	}
}

func TestWorkspacesMembersListDuplicateNames(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireOrgWorkspacesList(t, r)
		_, _ = w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main"},{"id":"77777777-7777-7777-7777-777777777777","name":"Main"}]`))
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "list", "Main"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d, want 1; stderr=%s", code, stderr.String())
	}
	out := stderr.String()
	if !strings.Contains(out, "multiple workspaces match name") {
		t.Fatalf("duplicate name error = %q", out)
	}
	if !strings.Contains(out, testWorkspaceID) || !strings.Contains(out, "77777777-7777-7777-7777-777777777777") {
		t.Fatalf("duplicate name error = %q, want both workspace IDs", out)
	}
}

func TestWorkspacesMembersListBlankWorkspace(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "list", ""}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 2 {
		t.Fatalf("exit=%d, want 2; stderr=%s", code, stderr.String())
	}
}

func TestWorkspacesMembersListForbidden(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":403,"reason":"PERMISSION_DENIED","message":"caller is not a workspace member"}}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "list", "Main"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d, want 1; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "caller is not a workspace member") {
		t.Fatalf("403 message = %q", stderr.String())
	}
}

func TestWorkspacesMembersAddWithID(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			if r.Method == http.MethodGet {
				requireMembersGet(t, w, r, workspaceMembersOtherResponse)
				return
			}
			requireWorkspaceMembersRoute(t, r, http.MethodPost)
			if got := r.URL.Query().Get("update_mask"); got != "" {
				t.Fatalf("add sent update_mask %q", got)
			}
			body := readBody(t, r)
			if !strings.Contains(body, `"user_id":"55555555-5555-5555-5555-555555555555"`) || !strings.Contains(body, `"role":"member"`) {
				t.Fatalf("add body = %s", body)
			}
			_, _ = w.Write([]byte(`{"status":"added"}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "add", "Main", "55555555-5555-5555-5555-555555555555", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Added") || !strings.Contains(stdout.String(), "Main") {
		t.Fatalf("add output = %q", stdout.String())
	}
}

func TestWorkspacesMembersAddRoleAdmin(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			if r.Method == http.MethodGet {
				requireMembersGet(t, w, r, workspaceMembersOtherResponse)
				return
			}
			requireWorkspaceMembersRoute(t, r, http.MethodPost)
			body := readBody(t, r)
			if !strings.Contains(body, `"role":"admin"`) {
				t.Fatalf("add body = %s", body)
			}
			_, _ = w.Write([]byte(`{"status":"added"}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "add", "Main", "55555555-5555-5555-5555-555555555555", "--role", "admin", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
}

func TestWorkspacesMembersAddResolvesEmail(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/users":
			requireBearer(t, r)
			if r.URL.Query().Get("page_size") == "" {
				t.Fatalf("users list page_size missing: %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"users":[{"name":"users/55555555-5555-5555-5555-555555555555","email":"ada@example.com"}],"next_page_token":""}`))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			if r.Method == http.MethodGet {
				requireMembersGet(t, w, r, workspaceMembersOtherResponse)
				return
			}
			requireWorkspaceMembersRoute(t, r, http.MethodPost)
			body := readBody(t, r)
			if !strings.Contains(body, `"user_id":"55555555-5555-5555-5555-555555555555"`) {
				t.Fatalf("add body = %s", body)
			}
			_, _ = w.Write([]byte(`{"status":"added"}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "add", "Main", "ada@example.com", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "ada@example.com") {
		t.Fatalf("add output = %q", stdout.String())
	}
}

func TestWorkspacesMembersAddEmailUnknown(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/users":
			_, _ = w.Write([]byte(`{"users":[],"next_page_token":""}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "add", "Main", "nobody@example.com", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d, want 1; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "nobody@example.com") {
		t.Fatalf("unknown email error = %q", stderr.String())
	}
}

func TestWorkspacesMembersAddRequiresYes(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/users":
			_, _ = w.Write([]byte(`{"users":[{"name":"users/55555555-5555-5555-5555-555555555555","email":"ada@example.com"}],"next_page_token":""}`))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			if r.Method == http.MethodGet {
				requireMembersGet(t, w, r, workspaceMembersOtherResponse)
				return
			}
			t.Fatalf("add sent without --yes: %s %s", r.Method, r.URL.Path)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "add", "Main", "ada@example.com"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 2 {
		t.Fatalf("exit=%d, want 2; stderr=%s", code, stderr.String())
	}
}

func TestWorkspacesMembersAddValidatesRole(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "add", "Main", "55555555-5555-5555-5555-555555555555", "--role", "owner", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 2 {
		t.Fatalf("exit=%d, want 2; stderr=%s", code, stderr.String())
	}
}

func TestWorkspacesMembersAddBlankUser(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "add", "Main", "", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 2 {
		t.Fatalf("exit=%d, want 2; stderr=%s", code, stderr.String())
	}
}

func TestWorkspacesMembersAddForbidden(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			if r.Method == http.MethodGet {
				requireMembersGet(t, w, r, workspaceMembersOtherResponse)
				return
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":403,"reason":"PERMISSION_DENIED","message":"user is not a member of this organization"}}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "add", "Main", "55555555-5555-5555-5555-555555555555", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d, want 1; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "user is not a member of this organization") {
		t.Fatalf("403 message = %q", stderr.String())
	}
}

func TestWorkspacesMembersAddSeatConflict(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			if r.Method == http.MethodGet {
				requireMembersGet(t, w, r, workspaceMembersOtherResponse)
				return
			}
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":409,"reason":"FAILED_PRECONDITION","message":"organization seat capacity exceeded"}}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "add", "Main", "55555555-5555-5555-5555-555555555555", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d, want 1; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "seat capacity exceeded") {
		t.Fatalf("409 message = %q", stderr.String())
	}
}

// requireMembersGetForRole serves a members list containing the user being
// added, so the role-protection tests exercise the already-a-member path.
func requireMembersGetForRole(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	requireMembersGet(t, w, r, workspaceMembersResponse)
}

func TestWorkspacesMembersAddExistingMemberNoRoleNoWrite(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			if r.Method == http.MethodGet {
				requireMembersGetForRole(t, w, r)
				return
			}
			t.Fatalf("add wrote without confirmation of a role change: %s %s", r.Method, r.URL.Path)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	// ada is already a member (role member); without --role nothing changes.
	if code := runWorkspaceCommand([]string{"members", "add", "Main", "55555555-5555-5555-5555-555555555555", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "already a member") || !strings.Contains(out, "role member") {
		t.Fatalf("already-member output = %q", out)
	}
}

func TestWorkspacesMembersAddExistingMemberChangesRole(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/users":
			_, _ = w.Write([]byte(`{"users":[{"name":"users/55555555-5555-5555-5555-555555555555","email":"ada@example.com"}],"next_page_token":""}`))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			if r.Method == http.MethodGet {
				requireMembersGetForRole(t, w, r)
				return
			}
			requireWorkspaceMembersRoute(t, r, http.MethodPost)
			body := readBody(t, r)
			if !strings.Contains(body, `"user_id":"55555555-5555-5555-5555-555555555555"`) || !strings.Contains(body, `"role":"admin"`) {
				t.Fatalf("role change body = %s", body)
			}
			_, _ = w.Write([]byte(`{"status":"updated"}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	// ada is a member; --role admin changes her role after confirmation.
	if code := runWorkspaceCommand([]string{"members", "add", "Main", "ada@example.com", "--role", "admin", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if out := stdout.String(); !strings.Contains(out, "Changed role of ada@example.com") || !strings.Contains(out, "from member to admin") {
		t.Fatalf("role change output = %q", out)
	}
}

func TestWorkspacesMembersAddExistingMemberRoleChangeRequiresYes(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/users":
			_, _ = w.Write([]byte(`{"users":[{"name":"users/55555555-5555-5555-5555-555555555555","email":"ada@example.com"}],"next_page_token":""}`))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			if r.Method == http.MethodGet {
				requireMembersGetForRole(t, w, r)
				return
			}
			t.Fatalf("role change sent without --yes: %s %s", r.Method, r.URL.Path)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	// Non-terminal stdin without --yes never confirms; the prompt names the
	// role change (ada is a member, --role admin).
	if code := runWorkspaceCommand([]string{"members", "add", "Main", "ada@example.com", "--role", "admin"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 2 {
		t.Fatalf("exit=%d, want 2; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "from member to admin") {
		t.Fatalf("role change prompt = %q", stderr.String())
	}
}

func TestWorkspacesMembersAddExistingMemberSameRoleNoWrite(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			if r.Method == http.MethodGet {
				requireMembersGetForRole(t, w, r)
				return
			}
			t.Fatalf("wrote although the role already matches: %s %s", r.Method, r.URL.Path)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	// ada already has the requested role; nothing is written.
	if code := runWorkspaceCommand([]string{"members", "add", "Main", "55555555-5555-5555-5555-555555555555", "--role", "member", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if out := stdout.String(); !strings.Contains(out, "already has role member") {
		t.Fatalf("same-role output = %q", out)
	}
}

// TestWorkspacesMembersAddExistingMemberTypedIDVariantsNoWrite covers the
// demote hazard: the server accepts uppercase, undashed and {braced} UUIDs,
// but the members list stores canonical ones. An existing admin typed in a
// variant form must still be recognized, so no --role means nothing is sent.
func TestWorkspacesMembersAddExistingMemberTypedIDVariantsNoWrite(t *testing.T) {
	for name, typed := range map[string]string{
		"uppercase": strings.ToUpper(variantAdminID),
		"undashed":  strings.ReplaceAll(variantAdminID, "-", ""),
		"braced":    "{" + strings.ToUpper(variantAdminID) + "}",
	} {
		t.Run(name, func(t *testing.T) {
			server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/organizations/org-1/workspaces":
					requireOrgWorkspacesList(t, r)
					_, _ = w.Write([]byte(workspaceListResponse))
				case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
					if r.Method == http.MethodGet {
						requireMembersGet(t, w, r, workspaceMembersVariantAdminResponse)
						return
					}
					t.Fatalf("add demoted an admin typed as %s: %s %s", typed, r.Method, r.URL.Path)
				default:
					t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
			})
			var stdout, stderr bytes.Buffer
			// The admin is already a member; without --role nothing changes.
			if code := runWorkspaceCommand([]string{"members", "add", "Main", typed, "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
				t.Fatalf("exit=%d stderr=%s", code, stderr.String())
			}
			if out := stdout.String(); !strings.Contains(out, "already a member") || !strings.Contains(out, "role admin") {
				t.Fatalf("already-member output for %s = %q", typed, out)
			}
		})
	}
}

// TestWorkspacesMembersAddRoleChangeTypedIDSendsCanonical covers the wire
// form: the POST body carries the parsed canonical UUID, not the typed one.
func TestWorkspacesMembersAddRoleChangeTypedIDSendsCanonical(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			if r.Method == http.MethodGet {
				requireMembersGet(t, w, r, workspaceMembersVariantAdminResponse)
				return
			}
			requireWorkspaceMembersRoute(t, r, http.MethodPost)
			if body := readBody(t, r); !strings.Contains(body, `"user_id":"`+variantAdminID+`"`) {
				t.Fatalf("POST body should carry the canonical ID: %s", body)
			}
			_, _ = w.Write([]byte(`{"status":"updated"}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "add", "Main", strings.ToUpper(variantAdminID), "--role", "member", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if out := stdout.String(); !strings.Contains(out, "Changed role") || !strings.Contains(out, "from admin to member") {
		t.Fatalf("role change output = %q", out)
	}
}

// TestWorkspacesMembersAddWorkspaceIDTypedVariant covers the workspace side:
// a WORKSPACE positional typed as a {braced} UUID still resolves to the
// workspace row (resolveWorkspaceRow matches on the parsed canonical form).
func TestWorkspacesMembersAddWorkspaceIDTypedVariant(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			if r.Method == http.MethodGet {
				requireMembersGet(t, w, r, workspaceMembersOtherResponse)
				return
			}
			requireWorkspaceMembersRoute(t, r, http.MethodPost)
			if body := readBody(t, r); !strings.Contains(body, `"user_id":"55555555-5555-5555-5555-555555555555"`) {
				t.Fatalf("POST body = %s", body)
			}
			_, _ = w.Write([]byte(`{"status":"added"}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "add", "{" + strings.ToUpper(testWorkspaceID) + "}", "55555555-5555-5555-5555-555555555555", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if out := stdout.String(); !strings.Contains(out, "Added") || !strings.Contains(out, "Main") {
		t.Fatalf("add output = %q", out)
	}
}

func TestWorkspacesMembersAddEmailPartialDoesNotMatch(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/users":
			_, _ = w.Write([]byte(`{"users":[{"name":"users/55555555-5555-5555-5555-555555555555","email":"ada@example.com"}],"next_page_token":""}`))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			t.Fatalf("wrote for a partial email match: %s %s", r.Method, r.URL.Path)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	// "ada@example" is not an address in the list; only an exact match
	// (case-insensitive) resolves.
	if code := runWorkspaceCommand([]string{"members", "add", "Main", "ada@example", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d, want 1; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "no user with email") {
		t.Fatalf("partial email error = %q", stderr.String())
	}
}

func TestWorkspacesMembersAddEmailFoundOnSecondPage(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/users":
			if r.URL.Query().Get("page_token") == "p2" {
				_, _ = w.Write([]byte(`{"users":[{"name":"users/55555555-5555-5555-5555-555555555555","email":"ada@example.com"}],"next_page_token":""}`))
				return
			}
			_, _ = w.Write([]byte(`{"users":[{"name":"users/66666666-6666-6666-6666-666666666666","email":"bob@example.com"}],"next_page_token":"p2"}`))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			if r.Method == http.MethodGet {
				requireMembersGet(t, w, r, workspaceMembersOtherResponse)
				return
			}
			requireWorkspaceMembersRoute(t, r, http.MethodPost)
			body := readBody(t, r)
			if !strings.Contains(body, `"user_id":"55555555-5555-5555-5555-555555555555"`) {
				t.Fatalf("add body = %s", body)
			}
			_, _ = w.Write([]byte(`{"status":"added"}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	// The resolver follows next_page_token: ada is on page 2.
	if code := runWorkspaceCommand([]string{"members", "add", "Main", "ada@example.com", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Added") {
		t.Fatalf("add output = %q", stdout.String())
	}
}

func TestWorkspacesMembersAddEmailTwoMatches(t *testing.T) {
	server, store := newWorkspaceServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/organizations/org-1/workspaces":
			requireOrgWorkspacesList(t, r)
			_, _ = w.Write([]byte(workspaceListResponse))
		case "/api/v1/users":
			// Two users share the address (case differs); the resolver must
			// refuse to guess.
			_, _ = w.Write([]byte(`{"users":[{"name":"users/55555555-5555-5555-5555-555555555555","email":"Ada@example.com"},{"name":"users/66666666-6666-6666-6666-666666666666","email":"ada@example.com"}],"next_page_token":""}`))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/members":
			t.Fatalf("wrote for an ambiguous email: %s %s", r.Method, r.URL.Path)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceCommand([]string{"members", "add", "Main", "ada@example.com", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d, want 1; stderr=%s", code, stderr.String())
	}
	out := stderr.String()
	if !strings.Contains(out, "2 users match email") {
		t.Fatalf("ambiguous email error = %q", out)
	}
	if !strings.Contains(out, "55555555-5555-5555-5555-555555555555") || !strings.Contains(out, "66666666-6666-6666-6666-666666666666") {
		t.Fatalf("ambiguous email error = %q, want both user IDs", out)
	}
}
