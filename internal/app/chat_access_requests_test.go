package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestChatAccessRequestsList(t *testing.T) {
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r)
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/organizations/org-1/chat-identity-access-requests" || r.URL.Query().Get("page_size") != "2" || r.URL.Query().Get("page_token") != "cursor" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
		}
		_, _ = w.Write([]byte(`{"requests":[{"id":"req-1","status":"pending","user":{"display_name":"Ada","email":"ada@example.com"},"identity":{"platform":"slack"},"origin":{"workspace_name":"Main"}}],"next_page_token":"next"}`))
	})
	var stdout, stderr bytes.Buffer
	code := runChatAccessRequestsCommand([]string{"list", "--page-size", "2", "--page-token", "cursor", "--json"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	if code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	for _, want := range []string{"req-1", "ada@example.com", "next"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("output missing %q: %s", want, stdout.String())
		}
	}
}

func TestChatAccessRequestsDecide(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		decision string
		wantCode int
	}{
		{"approve", []string{"decide", "req-1", "--approve", "--group", "Engineering", "--yes"}, "approve", 0},
		{"deny", []string{"decide", "req-1", "--deny", "--reason", "no", "--yes"}, "deny", 0},
		{"both", []string{"decide", "req-1", "--approve", "--deny", "--yes"}, "", 2},
		{"no group", []string{"decide", "req-1", "--approve", "--yes"}, "", 2},
		{"unconfirmed", []string{"decide", "req-1", "--deny"}, "", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posts := 0
			server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodGet:
					if r.URL.Path != "/api/v1/organizations/org-1/chat-identity-access-requests/req-1/assignment-options" {
						t.Errorf("unexpected path %s", r.URL.Path)
					}
					_, _ = w.Write([]byte(`{"workspaces":[{"id":"ws-1","name":"Main","groups":[{"id":"group-1","name":"Engineering"}]}]}`))
				case http.MethodPost:
					posts++
					if r.URL.Path != "/api/v1/chat-identity-access-requests/req-1:decide" {
						t.Errorf("unexpected path %s", r.URL.Path)
					}
					var body struct {
						Decision    string   `json:"decision"`
						WorkspaceID string   `json:"workspace_id"`
						GroupIDs    []string `json:"group_ids"`
						Reason      string   `json:"denial_reason"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if body.Decision != tc.decision || (tc.decision == "approve" && (body.WorkspaceID != "ws-1" || len(body.GroupIDs) != 1 || body.GroupIDs[0] != "group-1")) || (tc.decision == "deny" && body.Reason != "no") {
						t.Errorf("body = %+v", body)
					}
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected method %s", r.Method)
				}
			})
			var stdout, stderr bytes.Buffer
			code := runChatAccessRequestsCommand(tc.args, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
			if code != tc.wantCode {
				t.Errorf("exit=%d want %d stderr=%s", code, tc.wantCode, stderr.String())
			}
			if (posts == 1) != (tc.wantCode == 0) {
				t.Errorf("posts=%d", posts)
			}
		})
	}
}

func TestChatAccessRequestsDecideRejectsGroupsFromDifferentWorkspaces(t *testing.T) {
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write: %s", r.Method)
			return
		}
		_, _ = w.Write([]byte(`{"workspaces":[{"id":"a","groups":[{"id":"g1","name":"one"}]},{"id":"b","groups":[{"id":"g2","name":"two"}]}]}`))
	})
	var stdout, stderr bytes.Buffer
	code := runChatAccessRequestsCommand([]string{"decide", "req", "--approve", "--group", "one", "--group", "two", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	if code != 1 || !strings.Contains(stderr.String(), "same workspace") {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
}

func TestChatAccessRequestTerminalOutput(t *testing.T) {
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/assignment-options") {
			_, _ = w.Write([]byte(`{"workspaces":[{"id":"ws","name":"Main\u001b[31m","groups":[{"id":"g1","name":"Team\nOne"},{"id":"g2","name":""}]}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"requests":[{"id":"id","user":{"display_name":"Ada\u001b[31m","email":"a\nb"},"origin":{"workspace_name":"Main\tRoom"}}]}`))
	})
	var stdout, stderr bytes.Buffer
	if code := runChatAccessRequestsCommand([]string{"list"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("list exit=%d: %s", code, stderr.String())
	}
	if out := stdout.String(); strings.Contains(out, "\x1b") || strings.Count(out, "\n") != 2 || !strings.Contains(out, "a b") || !strings.Contains(out, "Main Room") {
		t.Errorf("unsafe list: %q", out)
	}
	code := runChatAccessRequestsCommand([]string{"decide", "req", "--approve", "--group", "g1", "--group", "g2"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	want := "Approve chat access request req and add the user to Team One, g2 in Main [31m? Pass --yes to confirm without prompting.\n"
	if code != 2 || stderr.String() != want {
		t.Errorf("confirmation exit=%d: %q, want %q", code, stderr.String(), want)
	}
}

func TestChatAccessRequestGroupErrors(t *testing.T) {
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write: %s", r.Method)
		}
		_, _ = w.Write([]byte(`{"workspaces":[{"id":"a","groups":[{"id":"g1","name":"dup"},{"id":"g2","name":"dup"}]}]}`))
	})
	for _, tc := range []struct{ group, want string }{
		{"missing", `group "missing" was not found among the groups this request can be assigned to`},
		{"dup", `2 groups are named "dup"; use the ID: g1, g2`},
	} {
		var stdout, stderr bytes.Buffer
		code := runChatAccessRequestsCommand([]string{"decide", "req", "--approve", "--group", tc.group, "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
		if code != 1 || !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("%s: exit=%d error=%q", tc.group, code, stderr.String())
		}
	}
}

func TestChatAccessRequestDecisionErrorIsPlain(t *testing.T) {
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"message":"denied for Ada\u001b[31m"}}`))
	})
	var stdout, stderr bytes.Buffer
	code := runChatAccessRequestsCommand([]string{"decide", "req", "--deny", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	if code != 1 || !strings.Contains(stderr.String(), "denied for Ada [31m (HTTP 403)") || strings.Contains(stderr.String(), "kei-console") {
		t.Errorf("exit=%d stderr=%q", code, stderr.String())
	}
}
