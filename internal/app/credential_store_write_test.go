package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const (
	testDefaultWorkspaceID = "55555555-5555-5555-5555-555555555555"
	testStoreWorkspaces    = `[{"id":"` + testDefaultWorkspaceID + `","name":"Home","is_default":true},{"id":"` + testWorkspaceID + `","name":"Main"}]`
	testOverrideJSON       = `{"id":"66666666-6666-6666-6666-666666666666","org_id":"` + testProfileOrgID + `","workspace_id":"` + testWorkspaceID + `","secret_backend":"azure-key-vault","backend_config":{"key_vault_uri":"https://old.example"},"secret_name_prefix":"old-chat","status":"active"}`
	testInheritedJSON      = `{"id":"77777777-7777-7777-7777-777777777777","org_id":"` + testProfileOrgID + `","workspace_id":"` + testDefaultWorkspaceID + `","secret_backend":"aws-secrets-manager","backend_config":{"region":"us-east-1"},"secret_name_prefix":"org-chat","status":"active"}`
)

var workspacePutArgs = []string{"put", "--workspace", "Main", "--secret-backend", "gcp-secret-manager", "--backend-config", `{"project_id":"fake-project"}`, "--secret-name-prefix", "ws-chat"}

// storeConsole answers the workspace store's GET with effective ("" is 404)
// and a write with the given status and body.
func storeConsole(t *testing.T, effective string, status int, body string) (*fakeConsole, *memoryCredentialStore) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Method == http.MethodGet {
			if effective == "" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(effective))
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
	fake.workspacesJSON = testStoreWorkspaces
	return fake, store
}

func storeWrites(f *fakeConsole) []consoleRequest {
	var writes []consoleRequest
	for _, r := range f.all() {
		if r.Method != http.MethodGet {
			writes = append(writes, r)
		}
	}
	return writes
}

func runStore(store credentialStore, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = runCredentialStoreCommand(args, &out, &errOut, strings.NewReader(""), http.DefaultClient, store)
	return code, out.String(), errOut.String()
}

func TestCredentialStorePutWorkspace(t *testing.T) {
	for _, workspace := range []string{"Main", testWorkspaceID} {
		t.Run(workspace, func(t *testing.T) {
			fake, store := storeConsole(t, testInheritedJSON, http.StatusCreated, testOverrideJSON)
			args := append([]string{}, workspacePutArgs...)
			args[2] = workspace
			code, stdout, stderr := runStore(store, append(args, "--yes")...)
			if code != 0 {
				t.Fatalf("exit = %d, stderr=%s", code, stderr)
			}
			writes := storeWrites(fake)
			if len(writes) != 1 {
				t.Fatalf("writes = %v, want one", writes)
			}
			assertRequest(t, writes[0], http.MethodPatch, wsCredStorePath)
			var body map[string]any
			if err := json.Unmarshal([]byte(writes[0].Raw), &body); err != nil {
				t.Fatal(err)
			}
			config, _ := body["backend_config"].(map[string]any)
			if body["secret_backend"] != "gcp-secret-manager" || body["secret_name_prefix"] != "ws-chat" || body["status"] != "active" || config["project_id"] != "fake-project" {
				t.Errorf("body = %s", writes[0].Raw)
			}
			if !strings.Contains(stdout, "Main") || strings.Contains(stdout, "old.example") {
				t.Errorf("stdout = %q, want the workspace and no backend configuration", stdout)
			}
		})
	}
}

func TestCredentialStoreWorkspaceWriteJSON(t *testing.T) {
	_, store := storeConsole(t, testOverrideJSON, http.StatusOK, testOverrideJSON)
	code, stdout, stderr := runStore(store, append(append([]string{}, workspacePutArgs...), "--yes", "--json")...)
	var put struct {
		WorkspaceID   string `json:"workspace_id"`
		SecretBackend string `json:"secret_backend"`
	}
	if err := json.Unmarshal([]byte(stdout), &put); err != nil || code != 0 || put.WorkspaceID != testWorkspaceID || put.SecretBackend != "azure-key-vault" {
		t.Errorf("put: exit = %d, stdout=%q, stderr=%s", code, stdout, stderr)
	}
	if strings.Contains(stdout, "old.example") {
		t.Errorf("put prints the backend configuration: %q", stdout)
	}

	_, store = storeConsole(t, testOverrideJSON, http.StatusNoContent, "")
	code, stdout, stderr = runStore(store, "delete", "--workspace", "Main", "--yes", "--json")
	var deleted struct {
		WorkspaceID string `json:"workspace_id"`
		Status      string `json:"status"`
	}
	if err := json.Unmarshal([]byte(stdout), &deleted); err != nil || code != 0 || deleted.WorkspaceID != testWorkspaceID || deleted.Status != "deleted" {
		t.Errorf("delete: exit = %d, stdout=%q, stderr=%s", code, stdout, stderr)
	}
}

func TestCredentialStoreDeleteWorkspace(t *testing.T) {
	// 404 on the read is also what a disabled store of the workspace gives,
	// so the delete still goes out.
	for name, effective := range map[string]string{"active": testOverrideJSON, "not readable": ""} {
		t.Run(name, func(t *testing.T) {
			fake, store := storeConsole(t, effective, http.StatusNoContent, "")
			code, stdout, stderr := runStore(store, "delete", "--workspace", "Main", "--yes")
			if code != 0 || !strings.Contains(stdout, "Main") {
				t.Fatalf("exit = %d, stdout=%q, stderr=%s", code, stdout, stderr)
			}
			writes := storeWrites(fake)
			if len(writes) != 1 {
				t.Fatalf("writes = %v, want one", writes)
			}
			assertRequest(t, writes[0], http.MethodDelete, wsCredStorePath)
		})
	}
}

// Without --yes and without a terminal nothing is written, and the message
// says what would change and for whom.
func TestCredentialStoreWorkspaceWriteAsks(t *testing.T) {
	for _, tc := range []struct {
		name      string
		effective string
		args      []string
		want      []string
	}{
		{"new store", testInheritedJSON, workspacePutArgs, []string{"Main (" + testWorkspaceID + ")", "its own credential store", "gcp-secret-manager", "ws-chat", "stops using the organization's store", "--yes"}},
		{"replace", testOverrideJSON, workspacePutArgs, []string{"Replace the credential store of workspace Main", "azure-key-vault", "old-chat", "gcp-secret-manager", "ws-chat", "--yes"}},
		{"delete", testOverrideJSON, []string{"delete", "--workspace", "Main"}, []string{"Delete the credential store of workspace Main", "azure-key-vault", "old-chat", "organization's store", "--yes"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, store := storeConsole(t, tc.effective, http.StatusOK, testOverrideJSON)
			code, _, stderr := runStore(store, tc.args...)
			if code != 2 || len(storeWrites(fake)) != 0 {
				t.Errorf("exit = %d, writes = %v, want 2 and none", code, storeWrites(fake))
			}
			for _, want := range tc.want {
				if !strings.Contains(stderr, want) {
					t.Errorf("confirmation %q does not contain %q", stderr, want)
				}
			}
		})
	}
}

func TestCredentialStoreWorkspaceWriteRefused(t *testing.T) {
	put := func(workspace string) []string {
		args := append([]string{}, workspacePutArgs...)
		args[2] = workspace
		return append(args, "--yes")
	}
	del := func(workspace string) []string { return []string{"delete", "--workspace", workspace, "--yes"} }
	for _, tc := range []struct {
		name string
		args []string
		code int
		want string
	}{
		// The default workspace's store is the organization's own.
		{"put on the default workspace", put("Home"), 1, "organization's store"},
		{"delete on the default workspace", del("Home"), 1, "organization's store"},
		{"put on the default workspace by ID", put(testDefaultWorkspaceID), 1, "organization's store"},
		// An unset shell variable must not reach the organization's store.
		{"put with a blank workspace", put(""), 2, "--workspace"},
		{"delete with a blank workspace", del(" "), 2, "--workspace"},
		{"put on an unknown workspace", put("Nope"), 1, "not found"},
		{"delete without a store of its own", del("Main"), 1, "no credential store of its own"},
		{"delete with an argument", append(del("Main"), "extra"), 2, "positional"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, store := storeConsole(t, testInheritedJSON, http.StatusOK, testOverrideJSON)
			code, stdout, stderr := runStore(store, tc.args...)
			if code != tc.code || !strings.Contains(stderr, tc.want) || stdout != "" {
				t.Errorf("exit = %d, stdout=%q, stderr=%q, want %d and %q", code, stdout, stderr, tc.code, tc.want)
			}
			if writes := storeWrites(fake); len(writes) != 0 {
				t.Errorf("writes = %v, want none", writes)
			}
		})
	}
}

func TestCredentialStoreWorkspaceWriteErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   []string
		status int
		body   string
		want   string
	}{
		{"put conflict", append(append([]string{}, workspacePutArgs...), "--yes"), http.StatusConflict, `{"error":{"code":409,"message":"credential store configuration is immutable after credentials exist"}}`, "immutable after credentials exist"},
		{"delete of a store in use", []string{"delete", "--workspace", "Main", "--yes"}, http.StatusInternalServerError, `{"error":{"code":500,"message":"unable to delete credential store"}}`, "still holds credentials"},
		{"delete already gone", []string{"delete", "--workspace", "Main", "--yes"}, http.StatusNotFound, `{"error":{"code":404,"message":"credential store not found"}}`, "no credential store of its own"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, store := storeConsole(t, testOverrideJSON, tc.status, tc.body)
			code, stdout, stderr := runStore(store, tc.args...)
			if code != 1 || stdout != "" || !strings.Contains(stderr, tc.want) {
				t.Errorf("exit = %d, stdout=%q, stderr=%q, want 1 and %q", code, stdout, stderr, tc.want)
			}
		})
	}
	t.Run("read fails", func(t *testing.T) {
		fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) { w.WriteHeader(http.StatusBadGateway) })
		fake.workspacesJSON = testStoreWorkspaces
		if code, _, stderr := runStore(store, "delete", "--workspace", "Main", "--yes"); code != 1 || len(storeWrites(fake)) != 0 {
			t.Errorf("exit = %d, writes = %v, stderr=%q, want 1 and none", code, storeWrites(fake), stderr)
		}
	})
}

// Text from the server reaches the terminal without control characters.
func TestCredentialStoreWorkspaceWriteTerminalSafe(t *testing.T) {
	hostile := strings.ReplaceAll(testOverrideJSON, "old-chat", `old\u001b[2Jchat`)
	fake, store := storeConsole(t, hostile, http.StatusNoContent, "")
	fake.workspacesJSON = `[{"id":"` + testWorkspaceID + `","name":"Ma\u001b[31min"}]`
	code, stdout, stderr := runStore(store, "delete", "--workspace", testWorkspaceID)
	if code != 2 || strings.Contains(stdout+stderr, "\x1b") {
		t.Errorf("exit = %d, output has a control character: %q", code, stdout+stderr)
	}
}

func TestCredentialStorePutOrganizationUnchanged(t *testing.T) {
	fake, store := storeConsole(t, "", http.StatusCreated, testCredentialStoreJSON)
	code, _, stderr := runStore(store, append([]string{"put"}, credentialStorePutArgs...)...)
	if code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, stderr)
	}
	assertRequest(t, fake.only(t), http.MethodPatch, credStorePath)
}
