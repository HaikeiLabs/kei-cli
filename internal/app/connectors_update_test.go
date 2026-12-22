package app

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

const githubConnectorWithCapabilities = `{"id":"` + testConnectorID + `","provider":"github","capabilities":[{"name":"repo.read","action":"read","legacy_extension":"preserve-me"}]}`

const githubOperationCapabilities = `{"connector_provider":{"id":"github","operation_capabilities":[
{"name":"github.git.refs.get","action":"read","description":"Get a Git ref"},
{"name":"github.git.blobs.create","action":"create","description":"Create a Git blob"},
{"name":"github.git.trees.create","action":"create","description":"Create a Git tree"},
{"name":"github.git.commits.create","action":"create","description":"Create a Git commit"},
{"name":"github.git.refs.create","action":"create","description":"Create a Git ref"}
]}}`

func TestConnectorsUpdateAddsManifestOperationsWithoutReplacingExisting(t *testing.T) {
	var patched consoleRequest
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		switch {
		case r.Method == http.MethodGet && r.Path == "/api/v1/data-connectors/"+testConnectorID:
			_, _ = w.Write([]byte(githubConnectorWithCapabilities))
		case r.Method == http.MethodPatch && r.Path == "/api/v1/data-connectors/"+testConnectorID:
			patched = r
			_, _ = w.Write([]byte(`{"id":"` + testConnectorID + `"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	})
	fakeCatalogDetails["github"] = githubOperationCapabilities
	t.Cleanup(func() { delete(fakeCatalogDetails, "github") })

	const add = "github.git.refs.get,github.git.blobs.create,github.git.trees.create,github.git.commits.create,github.git.refs.create"
	code, stdout, stderr := runConnectors(t, server, store, "", "update", testConnectorID, "--workspace", "Main", "--add-capabilities", add, "--yes")
	if code != 0 || stderr != "" {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if fake.count() != 2 {
		t.Fatalf("recorded requests=%d, want GET and PATCH", fake.count())
	}
	if patched.Method != http.MethodPatch {
		t.Fatalf("method=%q, want PATCH", patched.Method)
	}
	query, err := url.ParseQuery(patched.Query)
	if err != nil {
		t.Fatal(err)
	}
	if query.Get("update_mask") != "capabilities" || query.Get("workspace_id") != testWorkspaceID {
		t.Fatalf("query=%q, want update_mask=capabilities and scoped workspace", patched.Query)
	}
	if len(patched.Body) != 1 {
		t.Fatalf("PATCH body includes fields beyond capabilities: %#v", patched.Body)
	}
	capabilities, ok := patched.Body["capabilities"].([]any)
	if !ok || len(capabilities) != 6 {
		t.Fatalf("capabilities=%#v, want existing declaration plus five operations", patched.Body["capabilities"])
	}
	first, ok := capabilities[0].(map[string]any)
	if !ok || first["name"] != "repo.read" || first["legacy_extension"] != "preserve-me" {
		t.Fatalf("existing declaration was not preserved: %#v", capabilities[0])
	}
	gotNames := make([]string, 0, len(capabilities))
	for _, raw := range capabilities {
		capability, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("capability is not an object: %#v", raw)
		}
		name, _ := capability["name"].(string)
		gotNames = append(gotNames, name)
	}
	wantNames := []string{"repo.read", "github.git.refs.get", "github.git.blobs.create", "github.git.trees.create", "github.git.commits.create", "github.git.refs.create"}
	if !reflect.DeepEqual(gotNames, wantNames) {
		t.Fatalf("capability names=%v, want %v", gotNames, wantNames)
	}
	if !strings.Contains(stdout, "Policies and bindings were not changed") {
		t.Fatalf("success output should distinguish declarations from grants: %q", stdout)
	}
}

func TestConnectorsUpdateReplacesDeclaredCapabilities(t *testing.T) {
	var patched consoleRequest
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		switch {
		case r.Method == http.MethodGet && r.Path == "/api/v1/data-connectors/"+testConnectorID:
			_, _ = w.Write([]byte(githubConnectorWithCapabilities))
		case r.Method == http.MethodPatch && r.Path == "/api/v1/data-connectors/"+testConnectorID:
			patched = r
			_, _ = w.Write([]byte(`{"id":"` + testConnectorID + `"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	})
	fakeCatalogDetails["github"] = githubOperationCapabilities
	t.Cleanup(func() { delete(fakeCatalogDetails, "github") })

	code, _, stderr := runConnectors(t, server, store, "", "update", testConnectorID, "--workspace", "Main", "--capabilities", "github.git.refs.get", "--yes")
	if code != 0 || stderr != "" {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	capabilities, ok := patched.Body["capabilities"].([]any)
	if !ok || len(capabilities) != 1 {
		t.Fatalf("capabilities=%#v, want exactly the replacement declaration", patched.Body["capabilities"])
	}
	capability, _ := capabilities[0].(map[string]any)
	if capability["name"] != "github.git.refs.get" || capability["action"] != "read" {
		t.Fatalf("replacement capability=%#v", capability)
	}
}

func TestConnectorsUpdateRemovesOnlyRequestedCapability(t *testing.T) {
	var patched consoleRequest
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		switch {
		case r.Method == http.MethodGet && r.Path == "/api/v1/data-connectors/"+testConnectorID:
			_, _ = w.Write([]byte(`{"id":"` + testConnectorID + `","provider":"github","capabilities":[{"name":"repo.read","action":"read"},{"name":"unknown.read","action":"read"}]}`))
		case r.Method == http.MethodPatch && r.Path == "/api/v1/data-connectors/"+testConnectorID:
			patched = r
			_, _ = w.Write([]byte(`{"id":"` + testConnectorID + `"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	})

	code, stdout, stderr := runConnectors(t, server, store, "", "update", testConnectorID, "--workspace", "Main", "--remove-capabilities", "repo.read", "--yes")
	if code != 0 || stderr != "" {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	capabilities, ok := patched.Body["capabilities"].([]any)
	if !ok || len(capabilities) != 1 {
		t.Fatalf("capabilities=%#v, want the unrelated unknown declaration retained", patched.Body["capabilities"])
	}
	remaining, _ := capabilities[0].(map[string]any)
	if remaining["name"] != "unknown.read" {
		t.Fatalf("remaining capability=%#v, want unknown.read", remaining)
	}
}

func TestConnectorsUpdateRequiresConfirmationBeforePatch(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Method == http.MethodGet && r.Path == "/api/v1/data-connectors/"+testConnectorID {
			_, _ = w.Write([]byte(githubConnectorWithCapabilities))
			return
		}
		t.Errorf("unexpected request %s %s", r.Method, r.Path)
		w.WriteHeader(http.StatusTeapot)
	})
	fakeCatalogDetails["github"] = githubOperationCapabilities
	t.Cleanup(func() { delete(fakeCatalogDetails, "github") })

	code, _, stderr := runConnectors(t, server, store, "", "update", testConnectorID, "--workspace", "Main", "--add-capabilities", "github.git.refs.get")
	if code != 2 || !strings.Contains(stderr, "pass --yes to confirm") {
		t.Fatalf("exit=%d stderr=%q, want confirmation required", code, stderr)
	}
	if fake.count() != 1 {
		t.Fatalf("requests=%d, want only the read-only connector lookup", fake.count())
	}
}

func TestConnectorsUpdateRejectsUnknownOperationBeforePatch(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Method == http.MethodGet && r.Path == "/api/v1/data-connectors/"+testConnectorID {
			_, _ = w.Write([]byte(githubConnectorWithCapabilities))
			return
		}
		t.Errorf("unexpected request %s %s", r.Method, r.Path)
		w.WriteHeader(http.StatusTeapot)
	})
	fakeCatalogDetails["github"] = githubOperationCapabilities
	t.Cleanup(func() { delete(fakeCatalogDetails, "github") })

	code, _, stderr := runConnectors(t, server, store, "", "update", testConnectorID, "--workspace", "Main", "--add-capabilities", "github.git.unknown.create", "--yes")
	if code != 1 || !strings.Contains(stderr, "is not declared by provider") {
		t.Fatalf("exit=%d stderr=%q, want undeclared operation refusal", code, stderr)
	}
	if fake.count() != 1 {
		t.Fatalf("requests=%d, want only the read-only connector lookup", fake.count())
	}
}

func TestConnectorsUpdateRejectsConflictingModes(t *testing.T) {
	var stdout, stderr strings.Builder
	code := runConnectorsCommand([]string{"update", testConnectorID, "--capabilities", "repo.read", "--add-capabilities", "repo.write"}, &stdout, &stderr, strings.NewReader(""), nil, nil)
	if code != 2 || !strings.Contains(stderr.String(), "cannot be combined") {
		t.Fatalf("exit=%d stderr=%q, want conflicting options rejected", code, stderr.String())
	}
}

func TestConnectorsUpdateJSONOutputListsDeclaredCapabilities(t *testing.T) {
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		switch {
		case r.Method == http.MethodGet && r.Path == "/api/v1/data-connectors/"+testConnectorID:
			_, _ = w.Write([]byte(githubConnectorWithCapabilities))
		case r.Method == http.MethodPatch && r.Path == "/api/v1/data-connectors/"+testConnectorID:
			_, _ = w.Write([]byte(`{"id":"` + testConnectorID + `"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	})
	fakeCatalogDetails["github"] = githubOperationCapabilities
	t.Cleanup(func() { delete(fakeCatalogDetails, "github") })

	code, stdout, stderr := runConnectors(t, server, store, "", "update", testConnectorID, "--workspace", "Main", "--add-capabilities", "github.git.refs.get", "--yes", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	var got connectorCapabilitiesResult
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("invalid JSON output %q: %v", stdout, err)
	}
	if got.ID != testConnectorID || !reflect.DeepEqual(got.Capabilities, []string{"repo.read", "github.git.refs.get"}) {
		t.Fatalf("JSON result=%+v", got)
	}
}
