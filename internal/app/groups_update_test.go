package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestGroupsUpdateAndChildren(t *testing.T) {
	const childID = "22222222-2222-4222-8222-222222222222"
	for _, tc := range []struct {
		name                         string
		args                         []string
		method, path, body, response string
	}{
		{"update", []string{"update", "engineers", "--description", "new", "--workspace", "Main", "--json"}, "PUT", "/api/v1/groups/" + testGroupID, `{"name":"engineers","description":"new"}`, `{"status":"updated"}`},
		{"list", []string{"children", "list", "engineers", "--workspace", "Main", "--json"}, "GET", "/api/v1/groups/" + testGroupID + "/children", "", `[{"id":"` + childID + `","name":"child"}]`},
		{"add", []string{"children", "add", "engineers", "child", "--workspace", "Main", "--json", "--yes"}, "POST", "/api/v1/groups/" + testGroupID + "/children", `{"child_group_id":"` + childID + `"}`, `{"status":"added"}`},
		{"remove", []string{"children", "remove", testGroupID, childID, "--workspace", "Main", "--json", "--yes"}, "DELETE", "/api/v1/groups/" + testGroupID + "/children/" + childID, "", `{"status":"removed"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/groups" && r.Method == "GET" {
					fmt.Fprintf(w, `[{"id":%q,"name":"engineers","description":"old"},{"id":%q,"name":"child"}]`, testGroupID, childID)
					return
				}
				called = true
				if r.Method != tc.method || r.URL.Path != tc.path || r.URL.Query().Get("workspace_id") != testWorkspaceID {
					t.Errorf("request = %s %s %s", r.Method, r.URL.Path, r.URL.RawQuery)
				}
				if tc.body != "" {
					var got, want map[string]any
					if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
						t.Error(err)
					}
					_ = json.Unmarshal([]byte(tc.body), &want)
					if fmt.Sprint(got) != fmt.Sprint(want) {
						t.Errorf("body = %v want %v", got, want)
					}
				}
				fmt.Fprint(w, tc.response)
			})
			var out, errout bytes.Buffer
			code := runGroupsCommand(tc.args, &out, &errout, strings.NewReader(""), server.Client(), store)
			if code != 0 || !called || !json.Valid(out.Bytes()) {
				t.Fatalf("exit=%d called=%v stdout=%s stderr=%s", code, called, out.String(), errout.String())
			}
		})
	}
}

func TestGroupsChildrenAPIError(t *testing.T) {
	server, store := newUsersGroupsServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "group nesting not found", http.StatusNotFound)
	})
	var out, errout bytes.Buffer
	code := runGroupsCommand([]string{"children", "remove", testGroupID, "22222222-2222-4222-8222-222222222222", "--workspace", testWorkspaceID, "--yes"}, &out, &errout, strings.NewReader(""), server.Client(), store)
	if code != 1 || !strings.Contains(errout.String(), "group nesting not found") {
		t.Fatalf("exit=%d stderr=%s", code, errout.String())
	}
}
