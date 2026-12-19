package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// testGetUpdateAgentJSON is the wire shape the catalog's wired
// GET /api/v1/agents/{id} returns (pkg/database.Agent). The update command's
// read-modify-write must round-trip every field the PUT accepts unchanged.
const testGetUpdateAgentJSON = `{"id":"` + testMoveAgentID + `","org_id":"org-1","name":"Bug Triage","description":"old desc","connection_id":"conn-123","model_profile_id":"mp-77777777-7777-7777-7777-777777777777","status":"ready","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z"}`

func TestAgentGetShowsAgentByID(t *testing.T) {
	server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r)
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/agents/"+testMoveAgentID {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
		query := r.URL.Query()
		if query.Get("org_id") != "org-1" || query.Get("workspace_id") != testWorkspaceID {
			t.Fatalf("get query = %v, want org_id=org-1 workspace_id=%s", query, testWorkspaceID)
		}
		_, _ = w.Write([]byte(testGetUpdateAgentJSON))
	})
	var stdout, stderr bytes.Buffer
	if code := runAgentGet([]string{testMoveAgentID, "--workspace", "Main"}, &stdout, &stderr, server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"ID:          " + testMoveAgentID,
		"Name:        Bug Triage",
		"Description: old desc",
		"Status:      ready",
		"Model profile: mp-77777777-7777-7777-7777-777777777777",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("get output = %q, want it to contain %q", out, want)
		}
	}
}

func TestAgentGetResolvesNameToID(t *testing.T) {
	server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents":
			if r.URL.Query().Get("org_id") != "org-1" {
				t.Fatalf("agent list query = %v", r.URL.Query())
			}
			_, _ = w.Write([]byte(`[{"id":"` + testMoveAgentID + `","name":"Bug Triage"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents/"+testMoveAgentID:
			_, _ = w.Write([]byte(testGetUpdateAgentJSON))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runAgentGet([]string{"Bug Triage"}, &stdout, &stderr, server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Name:        Bug Triage") {
		t.Fatalf("get output = %q", stdout.String())
	}
}

func TestAgentGetJSONPrintsAPIResponse(t *testing.T) {
	server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r)
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/agents/"+testMoveAgentID {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
		_, _ = w.Write([]byte(testGetUpdateAgentJSON))
	})
	var stdout, stderr bytes.Buffer
	if code := runAgentGet([]string{testMoveAgentID, "--json"}, &stdout, &stderr, server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != testGetUpdateAgentJSON {
		t.Fatalf("--json output = %q", stdout.String())
	}
}

func TestAgentGetMissingArgumentFailsBeforeNetwork(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runAgentGet([]string{}, &stdout, &stderr, http.DefaultClient, &memoryCredentialStore{token: testCLIToken}); code != 2 {
		t.Fatalf("exit=%d want 2", code)
	}
	if !strings.Contains(stderr.String(), "agents get requires an agent ID or name") {
		t.Fatalf("usage error = %q", stderr.String())
	}
}

func TestAgentGetMissingAgentReportsNotFound(t *testing.T) {
	server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r)
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":404,"message":"not found","status":"NOT_FOUND"}}`))
	})
	var stdout, stderr bytes.Buffer
	if code := runAgentGet([]string{testMoveAgentID}, &stdout, &stderr, server.Client(), store); code != 1 {
		t.Fatalf("exit=%d want 1 stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "agents get:") || !strings.Contains(stderr.String(), "404") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestAgentGetExpiredLoginSaysRunKeiLogin(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	t.Setenv("KEI_WEB_URL", server.URL)
	store := &memoryCredentialStore{server: server.URL, token: testToken("org-1")}
	var stdout, stderr bytes.Buffer
	client := newHTTPClient("1.2.3", "agents get", 30*time.Second)
	if code := runAgentGet([]string{testMoveAgentID}, &stdout, &stderr, client, store); code == 0 {
		t.Fatalf("exit = 0, want non-zero; stdout = %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "your kei login has expired or was revoked") || !strings.Contains(stderr.String(), "kei login") {
		t.Fatalf("stderr = %q, want the expired-login guidance", stderr.String())
	}
}

// TestAgentUpdateKeepsDescriptionAndModelProfile is the HAI-1451 contract:
// the PUT replaces the whole object, so updating only the name must echo
// every other writeable field — description and model profile included —
// back from the read.
func TestAgentUpdateKeepsDescriptionAndModelProfile(t *testing.T) {
	var putBody map[string]string
	server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents/"+testMoveAgentID:
			_, _ = w.Write([]byte(testGetUpdateAgentJSON))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/agents/"+testMoveAgentID:
			query := r.URL.Query()
			if query.Get("org_id") != "org-1" || query.Get("workspace_id") != testWorkspaceID {
				t.Fatalf("update query = %v, want org_id=org-1 workspace_id=%s", query, testWorkspaceID)
			}
			if err := json.NewDecoder(r.Body).Decode(&putBody); err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write([]byte(`{"status":"updated"}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runAgentUpdate([]string{testMoveAgentID, "--name", "Renamed", "--workspace", "Main"}, &stdout, &stderr, server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if putBody["name"] != "Renamed" {
		t.Fatalf("PUT name = %q, want %q", putBody["name"], "Renamed")
	}
	if putBody["description"] != "old desc" {
		t.Fatalf("PUT description = %q, want it unchanged", putBody["description"])
	}
	if putBody["model_profile_id"] != "mp-77777777-7777-7777-7777-777777777777" {
		t.Fatalf("PUT model_profile_id = %q, want it unchanged", putBody["model_profile_id"])
	}
	if putBody["connection_id"] != "conn-123" {
		t.Fatalf("PUT connection_id = %q, want it unchanged", putBody["connection_id"])
	}
	if !strings.Contains(stdout.String(), "Updated agent") {
		t.Fatalf("update output = %q", stdout.String())
	}
}

func TestAgentUpdateResolvesNameToIDAndReadsFirst(t *testing.T) {
	var sawRead bool
	server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents":
			_, _ = w.Write([]byte(`[{"id":"` + testMoveAgentID + `","name":"Bug Triage"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents/"+testMoveAgentID:
			sawRead = true
			_, _ = w.Write([]byte(testGetUpdateAgentJSON))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/agents/"+testMoveAgentID:
			if !sawRead {
				t.Fatalf("PUT arrived before the GET read")
			}
			_, _ = w.Write([]byte(`{"status":"updated"}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runAgentUpdate([]string{"Bug Triage", "--description", "Triages incoming bugs"}, &stdout, &stderr, server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Updated agent Bug Triage") {
		t.Fatalf("update output = %q", stdout.String())
	}
}

func TestAgentUpdateExplicitEmptyDescriptionClearsIt(t *testing.T) {
	var putBody map[string]string
	server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents/"+testMoveAgentID:
			_, _ = w.Write([]byte(testGetUpdateAgentJSON))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/agents/"+testMoveAgentID:
			if err := json.NewDecoder(r.Body).Decode(&putBody); err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write([]byte(`{"status":"updated"}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runAgentUpdate([]string{testMoveAgentID, "--description", ""}, &stdout, &stderr, server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if putBody["description"] != "" {
		t.Fatalf("PUT description = %q, want it cleared", putBody["description"])
	}
	if putBody["name"] != "Bug Triage" {
		t.Fatalf("PUT name = %q, want it unchanged", putBody["name"])
	}
	if putBody["model_profile_id"] != "mp-77777777-7777-7777-7777-777777777777" {
		t.Fatalf("PUT model_profile_id = %q, want it unchanged", putBody["model_profile_id"])
	}
}

func TestAgentUpdateRequiresAChange(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runAgentUpdate([]string{testMoveAgentID}, &stdout, &stderr, http.DefaultClient, &memoryCredentialStore{token: testCLIToken}); code != 2 {
		t.Fatalf("exit=%d want 2", code)
	}
	if !strings.Contains(stderr.String(), "agents update requires --name or --description") {
		t.Fatalf("usage error = %q", stderr.String())
	}
}

func TestAgentUpdateRejectsEmptyName(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runAgentUpdate([]string{testMoveAgentID, "--name", ""}, &stdout, &stderr, http.DefaultClient, &memoryCredentialStore{token: testCLIToken}); code != 2 {
		t.Fatalf("exit=%d want 2", code)
	}
	if !strings.Contains(stderr.String(), "--name must not be empty") {
		t.Fatalf("usage error = %q", stderr.String())
	}
}

func TestAgentUpdateMissingAgentReportsNotFound(t *testing.T) {
	server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r)
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents/"+testMoveAgentID {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":404,"message":"not found","status":"NOT_FOUND"}}`))
			return
		}
		t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
	})
	var stdout, stderr bytes.Buffer
	if code := runAgentUpdate([]string{testMoveAgentID, "--name", "Renamed"}, &stdout, &stderr, server.Client(), store); code != 1 {
		t.Fatalf("exit=%d want 1 stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "agents update:") || !strings.Contains(stderr.String(), "404") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestAgentUpdateExpiredLoginSaysRunKeiLogin(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	t.Setenv("KEI_WEB_URL", server.URL)
	store := &memoryCredentialStore{server: server.URL, token: testToken("org-1")}
	var stdout, stderr bytes.Buffer
	client := newHTTPClient("1.2.3", "agents update", 30*time.Second)
	if code := runAgentUpdate([]string{testMoveAgentID, "--name", "Renamed"}, &stdout, &stderr, client, store); code == 0 {
		t.Fatalf("exit = 0, want non-zero; stdout = %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "your kei login has expired or was revoked") || !strings.Contains(stderr.String(), "kei login") {
		t.Fatalf("stderr = %q, want the expired-login guidance", stderr.String())
	}
}

func TestAgentsGetUpdateHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runAgentsCommand([]string{"get", "-h"}, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, &memoryCredentialStore{}); code != 0 {
		t.Fatalf("get -h exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Usage: kei agents get AGENT [flags]") {
		t.Fatalf("get help = %q", stdout.String())
	}
	stdout.Reset()
	if code := runAgentsCommand([]string{"update", "-h"}, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, &memoryCredentialStore{}); code != 0 {
		t.Fatalf("update -h exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Usage: kei agents update AGENT [flags]") {
		t.Fatalf("update help = %q", stdout.String())
	}
	stdout.Reset()
	if code := runAgentsCommand([]string{}, &stdout, io.Discard, strings.NewReader(""), http.DefaultClient, &memoryCredentialStore{}); code != 0 {
		t.Fatalf("group help exit=%d", code)
	}
	for _, want := range []string{"get", "update"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("group help = %q, want it to list %q", stdout.String(), want)
		}
	}
	var help bytes.Buffer
	PrintUsage(&help)
	for _, want := range []string{
		"kei agents get AGENT [--workspace WORKSPACE] [--json]",
		"kei agents update AGENT [--name NAME] [--description TEXT] [--workspace WORKSPACE] [--json]",
	} {
		if !strings.Contains(help.String(), want) {
			t.Fatalf("kei help = %q, want it to contain %q", help.String(), want)
		}
	}
}
