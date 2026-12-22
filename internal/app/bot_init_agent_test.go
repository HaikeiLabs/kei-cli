package app

import (
	"bytes"
	"errors"
	"net/http"
	"strings"
	"testing"
)

const initInstallationsPath = "/api/v1/organizations/" + testProfileOrgID + "/runtime-installations"

// runInitWithAgent runs kei bot init --agent addAgentID --workspace WS
// against a console whose agent read answers agent (empty: 404), and returns
// the writes it sent.
func runInitWithAgent(t *testing.T, agent, workspace string) (code int, stdout, stderr string, writes []consoleRequest) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		switch {
		case r.Method == http.MethodPost && r.Path == initInstallationsPath:
			_, _ = w.Write([]byte(`{"id":"` + addBotID + `","platform":"cli","display_name":"support-bot","status":"pending"}`))
		case r.Method == http.MethodGet && r.Path == "/api/v1/agents/"+addAgentID:
			if agent == "" {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":{"code":404,"message":"agent not found"}}`))
				return
			}
			_, _ = w.Write([]byte(agent))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	})
	fake.workspacesJSON = `[{"id":"` + testWorkspaceID + `","name":"Main"},{"id":"` + addOtherSpace + `","name":"Lab"}]`
	var out, errOut bytes.Buffer
	code = runBotInitCommand([]string{"--platform", "cli", "--name", "support-bot", "--agent", addAgentID, "--workspace", workspace}, &out, &errOut, http.DefaultClient, store)
	for _, r := range fake.all() {
		if r.Method != http.MethodGet {
			writes = append(writes, r)
		}
	}
	return code, out.String(), errOut.String(), writes
}

// TestBotInitRefusesAgentOfAnotherWorkspace: bot init --agent checks the
// agent is in --workspace before it creates anything.
func TestBotInitRefusesAgentOfAnotherWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name  string
		agent string
		want  []string
	}{
		{"other workspace", agentIn(addAgentID, "pedro", addOtherSpace),
			[]string{`agent "pedro"`, `workspace "Lab"`, `workspace "Main"`, "Nothing was created", "kei agents list --workspace Main"}},
		{"no workspace", agentIn(addAgentID, "pedro", ""),
			[]string{`agent "pedro" is not in any workspace`, `workspace "Main"`, "Nothing was created"}},
		{"control characters", agentIn(addAgentID, `pe\u001b[2J\ndro`, addOtherSpace), []string{"dro"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr, writes := runInitWithAgent(t, tc.agent, "Main")
			if code != 1 || stdout != "" || len(writes) != 0 {
				t.Fatalf("exit=%d stdout=%q writes=%v stderr=%q; want 1 and nothing created", code, stdout, writes, stderr)
			}
			if strings.ContainsAny(stderr, "\x1b") || strings.Contains(stderr, "pe [2J\ndro") {
				t.Errorf("server text printed raw: %q", stderr)
			}
			for _, want := range tc.want {
				if !strings.Contains(stderr, want) {
					t.Errorf("message lacks %q: %s", want, stderr)
				}
			}
		})
	}
}

// TestBotInitWithAgentCreates: an agent of --workspace passes the check, and
// an agent the CLI cannot read is left to the server, as bot agents add does.
func TestBotInitWithAgentCreates(t *testing.T) {
	for _, tc := range []struct{ name, agent string }{
		{"same workspace", agentIn(addAgentID, "pedro", testWorkspaceID)},
		{"agent not readable", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr, writes := runInitWithAgent(t, tc.agent, "Main")
			if code != 0 || len(writes) != 1 || writes[0].Path != initInstallationsPath {
				t.Fatalf("exit=%d stdout=%q stderr=%q writes=%v; want one create", code, stdout, stderr, writes)
			}
			if writes[0].Body["agent_id"] != addAgentID || writes[0].Body["workspace_id"] != testWorkspaceID {
				t.Fatalf("create body = %v", writes[0].Body)
			}
		})
	}
}

// TestBotInitStopsWhenSessionFails: when the login session cannot be opened
// for the agent check, bot init reports it and creates nothing (review nit on
// #358: it used to print the error and create the bot anyway).
func TestBotInitStopsWhenSessionFails(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		t.Errorf("unexpected request %s %s", r.Method, r.Path)
		w.WriteHeader(http.StatusTeapot)
	})
	fake.workspacesJSON = `[{"id":"` + testWorkspaceID + `","name":"Main"}]`
	var out, errOut bytes.Buffer
	code := runBotInitCommand([]string{"--platform", "cli", "--name", "support-bot", "--agent", addAgentID, "--workspace", "Main"}, &out, &errOut, http.DefaultClient, &failingSecondLoad{credentialStore: store})
	var writes []consoleRequest
	for _, r := range fake.all() {
		if r.Method != http.MethodGet {
			writes = append(writes, r)
		}
	}
	if code != 1 || out.String() != "" || len(writes) != 0 {
		t.Fatalf("exit=%d stdout=%q writes=%v stderr=%q; want 1 and nothing created", code, out.String(), writes, errOut.String())
	}
	if !strings.Contains(errOut.String(), "kei login") {
		t.Errorf("stderr = %q, want the error that says to log in", errOut.String())
	}
}

// failingSecondLoad fails only the second Load, the one that opens the session
// for the agent check; workspace resolution before it and the create after it
// still get the token.
type failingSecondLoad struct {
	credentialStore
	loads int
}

func (s *failingSecondLoad) Load(serverURL string) (string, error) {
	s.loads++
	if s.loads == 2 {
		return "", errors.New("keychain unavailable")
	}
	return s.credentialStore.Load(serverURL)
}
