package app

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
)

func TestAgentDeleteResolvesNameAndDeletesByID(t *testing.T) {
	server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents":
			if r.URL.Query().Get("org_id") != "org-1" {
				t.Fatalf("agent list query = %v", r.URL.Query())
			}
			_, _ = w.Write([]byte(`[{"id":"` + testMoveAgentID + `","name":"Default"}]`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/agents/"+testMoveAgentID:
			query := r.URL.Query()
			if query.Get("org_id") != "org-1" || query.Get("workspace_id") != testWorkspaceID {
				t.Fatalf("delete query = %v, want org_id=org-1 workspace_id=%s", query, testWorkspaceID)
			}
			_, _ = w.Write([]byte(`{"status":"deleted"}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runAgentDelete([]string{"Default", "--workspace", "Main", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Deleted agent Default") {
		t.Fatalf("delete output = %q", stdout.String())
	}
}

func TestAgentDeleteFallsBackToDefaultWorkspace(t *testing.T) {
	server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/organizations/org-1/workspaces":
			_, _ = w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents":
			_, _ = w.Write([]byte(`[{"id":"` + testMoveAgentID + `","name":"Default"}]`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/agents/"+testMoveAgentID:
			if got := r.URL.Query().Get("workspace_id"); got != testWorkspaceID {
				t.Fatalf("delete workspace_id = %q, want %q", got, testWorkspaceID)
			}
			_, _ = w.Write([]byte(`{"status":"deleted"}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runAgentDelete([]string{"Default", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Deleted agent Default") {
		t.Fatalf("delete output = %q", stdout.String())
	}
}

func TestAgentDeleteRequiresConfirmationBeforeDelete(t *testing.T) {
	server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r)
		if r.Method == http.MethodDelete {
			t.Errorf("DELETE issued without confirmation: %s", r.URL.String())
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/organizations/org-1/workspaces":
			_, _ = w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents":
			_, _ = w.Write([]byte(`[{"id":"` + testMoveAgentID + `","name":"Default"}]`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	})
	var stdout, stderr bytes.Buffer
	// stdin is not a terminal, so confirmWrite must refuse without --yes.
	if code := runAgentDelete([]string{"Default"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 2 {
		t.Fatalf("exit=%d want 2 stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "Delete agent Default") || !strings.Contains(stderr.String(), "--yes") {
		t.Fatalf("confirmation prompt = %q", stderr.String())
	}
}

func TestAgentDeletePrints409MessagePlainly(t *testing.T) {
	server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/organizations/org-1/workspaces":
			_, _ = w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents":
			_, _ = w.Write([]byte(`[{"id":"` + testMoveAgentID + `","name":"Default"}]`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/agents/"+testMoveAgentID:
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":409,"status":"FAILED_PRECONDITION","message":"agent still has 2 runtime installations; delete them first","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"FAILED_PRECONDITION","domain":"haikeilabs.com"}]}}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runAgentDelete([]string{"Default", "--workspace", "Main", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d want 1 stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "agent still has 2 runtime installations; delete them first") {
		t.Fatalf("409 message not printed plainly: %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "409") {
		t.Fatalf("409 status not shown: %q", stderr.String())
	}
}

func TestAgentDeleteJSONOutputPrintsAPIResponse(t *testing.T) {
	server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/organizations/org-1/workspaces":
			_, _ = w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents":
			_, _ = w.Write([]byte(`[{"id":"` + testMoveAgentID + `","name":"Default"}]`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/agents/"+testMoveAgentID:
			_, _ = w.Write([]byte(`{"status":"deleted"}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runAgentDelete([]string{testMoveAgentID, "--workspace", "Main", "--yes", "--json"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != `{"status":"deleted"}` {
		t.Fatalf("--json output = %q", stdout.String())
	}
	if strings.Contains(stderr.String(), "Deleted agent") {
		t.Fatalf("--json printed the human message: %q", stderr.String())
	}
}

func TestAgentDeleteMissingArgumentFailsBeforeNetwork(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runAgentDelete([]string{}, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, &memoryCredentialStore{token: testCLIToken}); code != 2 {
		t.Fatalf("exit=%d want 2", code)
	}
	if !strings.Contains(stderr.String(), "agents delete requires an agent ID or name") {
		t.Fatalf("usage error = %q", stderr.String())
	}
}
