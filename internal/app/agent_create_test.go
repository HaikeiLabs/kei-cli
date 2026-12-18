package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestAgentCreatePostsNameAndDescriptionInTheWorkspace(t *testing.T) {
	server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/organizations/org-1/workspaces":
			_, _ = w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main"}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/agents":
			query := r.URL.Query()
			if query.Get("org_id") != "org-1" || query.Get("workspace_id") != testWorkspaceID {
				t.Fatalf("create query = %v", query)
			}
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["name"] != "pg-ceo-1" || body["description"] != "Playground level" {
				t.Fatalf("create body = %#v", body)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"` + testMoveAgentID + `","name":"pg-ceo-1"}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	})
	var stdout, stderr bytes.Buffer
	args := []string{"--name", "pg-ceo-1", "--description", "Playground level", "--workspace", "Main", "--yes"}
	if code := runAgentCreate(args, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if got := stdout.String(); !strings.Contains(got, "Created agent pg-ceo-1 ("+testMoveAgentID+")") {
		t.Fatalf("output = %q", got)
	}
}

func TestAgentCreateRequiresANameAndConfirmation(t *testing.T) {
	server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
	})
	var stdout, stderr bytes.Buffer
	if code := runAgentCreate([]string{"--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 2 {
		t.Fatalf("missing --name exit=%d, want 2", code)
	}
	if code := runAgentCreate([]string{"--name", "x"}, &stdout, &stderr, strings.NewReader("n\n"), server.Client(), store); code != 2 {
		t.Fatalf("declined confirmation exit=%d, want 2", code)
	}
}

func TestAgentListPrintsJSONForScripts(t *testing.T) {
	server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/organizations/org-1/workspaces":
			_, _ = w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents":
			if r.URL.Query().Get("workspace_id") != testWorkspaceID {
				t.Fatalf("list query = %v", r.URL.Query())
			}
			_, _ = w.Write([]byte(`[{"id":"` + testMoveAgentID + `","name":"pg-ceo-1","service_principal_id":"sp-1"}]`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runAgentList([]string{"--workspace", "Main", "--json"}, &stdout, &stderr, server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	var agents []map[string]string
	if err := json.Unmarshal(stdout.Bytes(), &agents); err != nil || len(agents) != 1 || agents[0]["name"] != "pg-ceo-1" || agents[0]["id"] != testMoveAgentID {
		t.Fatalf("agents = %+v, %v (output %q)", agents, err, stdout.String())
	}
	// Scripts need each agent's own principal to open agent-permission sessions.
	if agents[0]["service_principal_id"] != "sp-1" {
		t.Fatalf("service_principal_id = %q", agents[0]["service_principal_id"])
	}
}

func TestGroupsMembersAddAndRemoveAnAgentByName(t *testing.T) {
	groupsPath := "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/agents/" + testMoveAgentID + "/groups"
	var calls []string
	server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/organizations/org-1/workspaces":
			_, _ = w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/groups":
			_, _ = w.Write([]byte(`[{"id":"` + testGroupID + `","name":"pg-ceo-1"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents":
			_, _ = w.Write([]byte(`[{"id":"` + testMoveAgentID + `","name":"pg-ceo-1"}]`))
		case r.Method == http.MethodPost && r.URL.Path == groupsPath:
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["group_id"] != testGroupID {
				t.Fatalf("add body = %#v, %v", body, err)
			}
			calls = append(calls, "add")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"group_id":"` + testGroupID + `"}`))
		case r.Method == http.MethodDelete && r.URL.Path == groupsPath+"/"+testGroupID:
			calls = append(calls, "remove")
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runGroupsMembersAdd([]string{"pg-ceo-1", "--agent", "pg-ceo-1", "--workspace", "Main", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("add exit=%d stderr=%s", code, stderr.String())
	}
	if code := runGroupsMembersRemove([]string{"pg-ceo-1", "--agent=pg-ceo-1", "--workspace", "Main", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("remove exit=%d stderr=%s", code, stderr.String())
	}
	if strings.Join(calls, ",") != "add,remove" {
		t.Fatalf("calls = %v", calls)
	}
	if !strings.Contains(stdout.String(), "Added agent pg-ceo-1 to group pg-ceo-1.") || !strings.Contains(stdout.String(), "Removed agent pg-ceo-1 from group pg-ceo-1.") {
		t.Fatalf("output = %q", stdout.String())
	}
}
