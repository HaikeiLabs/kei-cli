package app

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

const otherConnectorID = "44444444-4444-4444-4444-444444444444"

// connectorListJSON is the workspace's connector collection: two connectors
// share the name "shared", one is named "crm".
const connectorListJSON = `[
{"id":"` + testConnectorID + `","name":"crm","provider":"http_api","status":"suspended"},
{"id":"` + otherConnectorID + `","name":"shared","provider":"github","status":"active"},
{"id":"55555555-5555-5555-5555-555555555555","name":"shared","provider":"linear","status":"active"}
]`

// statusConsole answers the connector list, a GET of testConnectorID, and a
// status PATCH that echoes the requested status back.
func statusConsole(t *testing.T) (*fakeConsole, func(stdin string, args ...string) (int, string, string)) {
	t.Helper()
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		switch {
		case r.Method == http.MethodGet && r.Path == "/api/v1/data-connectors":
			_, _ = w.Write([]byte(connectorListJSON))
		case r.Method == http.MethodGet && r.Path == "/api/v1/data-connectors/"+testConnectorID:
			_, _ = w.Write([]byte(`{"id":"` + testConnectorID + `","name":"crm","provider":"http_api","status":"suspended"}`))
		case r.Method == http.MethodPatch && r.Path == "/api/v1/data-connectors/"+testConnectorID:
			status, _ := r.Body["status"].(string)
			_, _ = w.Write([]byte(`{"id":"` + testConnectorID + `","name":"crm","provider":"http_api","status":"` + status + `"}`))
		case r.Method == http.MethodDelete && r.Path == "/api/v1/data-connectors/"+testConnectorID:
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	})
	return fake, func(stdin string, args ...string) (int, string, string) {
		return runConnectors(t, server, store, stdin, args...)
	}
}

func lastPatch(t *testing.T, fake *fakeConsole) consoleRequest {
	t.Helper()
	fake.mu.Lock()
	defer fake.mu.Unlock()
	for i := len(fake.requests) - 1; i >= 0; i-- {
		if fake.requests[i].Method == http.MethodPatch {
			return fake.requests[i]
		}
	}
	t.Fatalf("no PATCH request recorded: %#v", fake.requests)
	return consoleRequest{}
}

// TestConnectorsEnableByID: enable is an AIP field update, PATCH with
// update_mask=status and a body carrying only status=active.
func TestConnectorsEnableByID(t *testing.T) {
	fake, run := statusConsole(t)
	code, stdout, stderr := run("", "enable", testConnectorID, "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	patch := lastPatch(t, fake)
	if patch.Path != "/api/v1/data-connectors/"+testConnectorID {
		t.Fatalf("PATCH path=%q", patch.Path)
	}
	query, err := url.ParseQuery(patch.Query)
	if err != nil {
		t.Fatal(err)
	}
	if query.Get("update_mask") != "status" || query.Get("workspace_id") != testWorkspaceID {
		t.Fatalf("query=%q, want update_mask=status and the workspace", patch.Query)
	}
	if len(patch.Body) != 1 || patch.Body["status"] != "active" {
		t.Fatalf("body=%#v, want only status=active", patch.Body)
	}
	if !strings.Contains(stdout, testConnectorID) || !strings.Contains(stdout, "enabled") {
		t.Fatalf("stdout=%q, want the connector ID and enabled", stdout)
	}
}

// TestConnectorsDisableByName: disable resolves a name within the workspace,
// then PATCHes status=suspended after confirmation.
func TestConnectorsDisableByName(t *testing.T) {
	fake, run := statusConsole(t)
	code, stdout, stderr := run("", "disable", "crm", "--workspace", "Main", "--yes")
	if code != 0 {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	patch := lastPatch(t, fake)
	if patch.Path != "/api/v1/data-connectors/"+testConnectorID || patch.Body["status"] != "suspended" || len(patch.Body) != 1 {
		t.Fatalf("PATCH %s body=%#v, want status=suspended on %s", patch.Path, patch.Body, testConnectorID)
	}
	if !strings.Contains(stdout, "disabled") {
		t.Fatalf("stdout=%q, want disabled", stdout)
	}
}

// TestConnectorsDisableNeedsConfirmation: without --yes (and no terminal),
// disable sends nothing.
func TestConnectorsDisableNeedsConfirmation(t *testing.T) {
	fake, run := statusConsole(t)
	code, _, stderr := run("", "disable", testConnectorID, "--workspace", "Main")
	if code != 2 || !strings.Contains(stderr, "--yes") {
		t.Fatalf("exit=%d stderr=%q, want 2 asking for --yes", code, stderr)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	for _, r := range fake.requests {
		if r.Method == http.MethodPatch {
			t.Fatalf("disable sent a PATCH without confirmation")
		}
	}
}

func TestConnectorsEnableRequiresConnector(t *testing.T) {
	fake, run := statusConsole(t)
	code, _, stderr := run("", "enable", "--workspace", "Main")
	if code != 2 || !strings.Contains(stderr, "connector name or ID") || fake.count() != 0 {
		t.Fatalf("exit=%d stderr=%q requests=%d", code, stderr, fake.count())
	}
}

// TestConnectorsAmbiguousNameListsIDs: every command that takes a connector
// refuses a name two connectors share, lists their IDs, and writes nothing.
func TestConnectorsAmbiguousNameListsIDs(t *testing.T) {
	for _, args := range [][]string{
		{"enable", "shared"},
		{"disable", "shared", "--yes"},
		{"get", "shared"},
		{"delete", "shared", "--yes"},
		{"update", "shared", "--add-capabilities", "x", "--yes"},
		{"test", "shared"},
		{"manifests", "list", "shared"},
	} {
		fake, run := statusConsole(t)
		code, _, stderr := run("", append(args, "--workspace", "Main")...)
		if code == 0 || !strings.Contains(stderr, "shared") || !strings.Contains(stderr, otherConnectorID) || !strings.Contains(stderr, "55555555-5555-5555-5555-555555555555") {
			t.Errorf("%v: exit=%d stderr=%q, want an error naming both IDs", args, code, stderr)
		}
		if n := fake.count(); n != 1 {
			t.Errorf("%v: requests=%d, want only the list", args, n)
		}
	}
}

// TestConnectorsNameResolvesForEveryCommand: a unique name reaches the same
// connector-ID path as the ID would.
func TestConnectorsNameResolvesForEveryCommand(t *testing.T) {
	for _, tc := range []struct {
		args       []string
		wantMethod string
	}{
		{[]string{"get", "crm"}, http.MethodGet},
		{[]string{"delete", "crm", "--yes"}, http.MethodDelete},
		{[]string{"enable", "crm"}, http.MethodPatch},
	} {
		fake, run := statusConsole(t)
		code, stdout, stderr := run("", append(tc.args, "--workspace", "Main")...)
		if code != 0 {
			t.Errorf("%v: exit=%d stdout=%q stderr=%q", tc.args, code, stdout, stderr)
			continue
		}
		fake.mu.Lock()
		last := fake.requests[len(fake.requests)-1]
		fake.mu.Unlock()
		if last.Method != tc.wantMethod || last.Path != "/api/v1/data-connectors/"+testConnectorID {
			t.Errorf("%v: last request %s %s, want %s on %s", tc.args, last.Method, last.Path, tc.wantMethod, testConnectorID)
		}
	}
}

func TestConnectorsUnknownNameNotFound(t *testing.T) {
	fake, run := statusConsole(t)
	code, _, stderr := run("", "enable", "nope", "--workspace", "Main")
	if code != 1 || !strings.Contains(stderr, `"nope"`) || !strings.Contains(stderr, "not found") {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	if fake.count() != 1 {
		t.Fatalf("requests=%d, want only the list", fake.count())
	}
}

// TestConnectorsEnableErrorIsTerminalSafe: server text (the error message
// and a resolved name) is printed without control characters.
func TestConnectorsEnableErrorIsTerminalSafe(t *testing.T) {
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":403,"status":"PERMISSION_DENIED","message":"org admin required\u001b[31m"}}`))
	})
	code, stdout, stderr := runConnectors(t, server, store, "", "enable", testConnectorID, "--workspace", "Main")
	if code != 1 || !strings.Contains(stderr, "org admin required") || !strings.Contains(stderr, "403") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if strings.ContainsRune(stderr, '\x1b') {
		t.Fatalf("stderr carries a control character: %q", stderr)
	}
}

// TestConnectorsNameLookupRejectsNonUUIDListID: an ID from the connector list
// is used only if it parses as a UUID; a control sequence in it is never
// printed or sent.
func TestConnectorsNameLookupRejectsNonUUIDListID(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Method != http.MethodGet || r.Path != "/api/v1/data-connectors" {
			t.Errorf("unexpected request %s %s", r.Method, r.Path)
			w.WriteHeader(http.StatusTeapot)
			return
		}
		_, _ = w.Write([]byte(`[{"id":"\u001b[31mevil\u001b[0m","name":"crm","provider":"http_api","status":"active"}]`))
	})
	code, stdout, stderr := runConnectors(t, server, store, "", "disable", "crm", "--workspace", "Main", "--yes")
	if code != 1 {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want 1", code, stdout, stderr)
	}
	if strings.ContainsRune(stdout+stderr, '\x1b') {
		t.Fatalf("output carries a control character: stdout=%q stderr=%q", stdout, stderr)
	}
	if !strings.Contains(stderr, "invalid connector ID") {
		t.Fatalf("stderr=%q, want an invalid connector ID error", stderr)
	}
	if fake.count() != 1 {
		t.Fatalf("requests=%d, want only the list", fake.count())
	}
}

// TestConnectorsNameLookupNormalizesListID: a list ID that parses as a UUID
// is used in its canonical form.
func TestConnectorsNameLookupNormalizesListID(t *testing.T) {
	upper := strings.ToUpper("abcdef01-2345-6789-abcd-ef0123456789")
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		switch {
		case r.Method == http.MethodGet && r.Path == "/api/v1/data-connectors":
			_, _ = w.Write([]byte(`[{"id":"{` + upper + `}","name":"crm","provider":"http_api","status":"suspended"}]`))
		case r.Method == http.MethodPatch:
			_, _ = w.Write([]byte(`{"id":"abcdef01-2345-6789-abcd-ef0123456789","name":"crm","status":"active"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	})
	code, stdout, stderr := runConnectors(t, server, store, "", "enable", "crm", "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if patch := lastPatch(t, fake); patch.Path != "/api/v1/data-connectors/abcdef01-2345-6789-abcd-ef0123456789" {
		t.Fatalf("PATCH path=%q, want the canonical UUID", patch.Path)
	}
}

// TestConnectorsNameLookupReachesConnectorPath: update, connect, reconnect
// and manifests resolve a unique name and send their first connector request
// to the resolved ID.
func TestConnectorsNameLookupReachesConnectorPath(t *testing.T) {
	for _, args := range [][]string{
		{"update", "crm", "--add-capabilities", "x", "--yes"},
		{"connect", "crm", "--no-browser"},
		{"reconnect", "crm", "--no-browser", "--keep-secret"},
		{"manifests", "list", "crm"},
	} {
		fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
			if r.Method == http.MethodGet && r.Path == "/api/v1/data-connectors" {
				_, _ = w.Write([]byte(connectorListJSON))
				return
			}
			w.WriteHeader(http.StatusTeapot)
			_, _ = w.Write([]byte(`{"error":{"code":418,"message":"stop here"}}`))
		})
		_, _, stderr := runConnectors(t, server, store, "", append(args, "--workspace", "Main")...)
		fake.mu.Lock()
		requests := append([]consoleRequest(nil), fake.requests...)
		fake.mu.Unlock()
		if len(requests) < 2 || requests[0].Path != "/api/v1/data-connectors" || !strings.HasPrefix(requests[1].Path, "/api/v1/data-connectors/"+testConnectorID) {
			t.Errorf("%v: requests=%#v stderr=%q, want the list then a request on %s", args, requests, stderr, testConnectorID)
		}
	}
}
