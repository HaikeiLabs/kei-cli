package app

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
)

const (
	addBotID        = "bbbbbbbb-cccc-dddd-eeee-ffffffffffff"
	addAgentID      = "11111111-2222-3333-4444-555555555555"
	addFirstAgentID = "11111111-2222-3333-4444-666666666666"
	addOtherSpace   = "77777777-7777-7777-7777-777777777777"
	addBotPath      = "/api/v1/organizations/" + testProfileOrgID + "/runtime-installations/" + addBotID
)

// addServer answers the reads kei bot agents add makes. An empty body is a 404.
type addServer struct {
	bot, agent, firstAgent string
	status                 int
	answer                 string
}

func agentIn(id, name, workspace string) string {
	if workspace == "" {
		return `{"id":"` + id + `","name":"` + name + `"}`
	}
	return `{"id":"` + id + `","name":"` + name + `","workspace_id":"` + workspace + `"}`
}

func botIn(workspace, agent string) string {
	return `{"id":"` + addBotID + `","display_name":"support-bot","workspace_id":"` + workspace + `","agent_id":"` + agent + `"}`
}

// runAdd runs the command and returns the writes it sent.
func runAdd(t *testing.T, s addServer, workspaces string, args ...string) (code int, stdout, stderr string, writes []consoleRequest) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Method == http.MethodPost {
			if r.Path != addBotPath+"/agents" {
				t.Errorf("unexpected write %s", r.Path)
			}
			if s.status == 0 {
				s.status = http.StatusOK
			}
			w.WriteHeader(s.status)
			_, _ = w.Write([]byte(s.answer))
			return
		}
		body, ok := map[string]string{addBotPath: s.bot, "/api/v1/agents/" + addAgentID: s.agent, "/api/v1/agents/" + addFirstAgentID: s.firstAgent}[r.Path]
		if !ok {
			t.Errorf("unexpected read %s", r.Path)
		}
		if body == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(body))
	})
	if workspaces == "" {
		workspaces = `[{"id":"` + testWorkspaceID + `","name":"Main"},{"id":"` + addOtherSpace + `","name":"Lab"}]`
	}
	fake.workspacesJSON = workspaces
	var out, errOut bytes.Buffer
	code = runBotAgentsAdd(append([]string{"--installation", addBotID, "--agent", addAgentID}, args...), &out, &errOut, http.DefaultClient, store)
	for _, r := range fake.all() {
		if r.Method != http.MethodGet {
			writes = append(writes, r)
		}
	}
	return code, out.String(), errOut.String(), writes
}

func TestBotAgentsAddRefusesAgentOfAnotherWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name       string
		server     addServer
		workspaces string
		want       []string
	}{
		{"credential's workspace", addServer{bot: botIn(testWorkspaceID, ""), agent: agentIn(addAgentID, "pedro", addOtherSpace)}, "",
			[]string{`agent "pedro"`, `workspace "Lab"`, `bot "support-bot"`, `workspace "Main"`, "Nothing was changed", "kei agents list --workspace " + testWorkspaceID}},
		// Without a credential the bot works where its default agent is.
		{"default agent's workspace", addServer{bot: botIn("", addFirstAgentID), agent: agentIn(addAgentID, "pedro", addOtherSpace), firstAgent: agentIn(addFirstAgentID, "first", testWorkspaceID)}, "",
			[]string{`workspace "Lab"`, `workspace "Main"`}},
		{"agent without a workspace", addServer{bot: botIn(testWorkspaceID, ""), agent: agentIn(addAgentID, "pedro", "")}, "",
			[]string{`agent "pedro" is not in any workspace`, `workspace "Main"`}},
		{"workspace not visible", addServer{bot: botIn(testWorkspaceID, ""), agent: agentIn(addAgentID, "pedro", addOtherSpace)}, `[{"id":"` + testWorkspaceID + `","name":"Main"}]`,
			[]string{"workspace " + addOtherSpace, `workspace "Main"`}},
		{"control characters", addServer{bot: botIn(testWorkspaceID, ""), agent: agentIn(addAgentID, `pe\u001b[2Jdro`, addOtherSpace)}, "", []string{"dro"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr, writes := runAdd(t, tc.server, tc.workspaces, "--default")
			if code != 1 || stdout != "" || len(writes) != 0 || strings.Contains(stderr, "\x1b") {
				t.Errorf("exit = %d, stdout=%q, writes = %v, stderr=%q; want 1 and no write", code, stdout, writes, stderr)
			}
			for _, want := range tc.want {
				if !strings.Contains(stderr, want) {
					t.Errorf("message lacks %q: %s", want, stderr)
				}
			}
		})
	}
}

// The check never refuses what it cannot tell: the server decides then.
func TestBotAgentsAddSends(t *testing.T) {
	for _, tc := range []struct {
		name   string
		server addServer
	}{
		{"same workspace", addServer{bot: botIn(testWorkspaceID, ""), agent: agentIn(addAgentID, "pedro", testWorkspaceID)}},
		{"new bot", addServer{bot: botIn("", ""), agent: agentIn(addAgentID, "pedro", addOtherSpace)}},
		{"bot's own agent", addServer{bot: botIn("", addAgentID), agent: agentIn(addAgentID, "pedro", addOtherSpace)}},
		{"default agent not readable", addServer{bot: botIn("", addFirstAgentID), agent: agentIn(addAgentID, "pedro", addOtherSpace)}},
		{"bot not readable", addServer{agent: agentIn(addAgentID, "pedro", addOtherSpace)}},
		{"agent not readable", addServer{bot: botIn(testWorkspaceID, "")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.server.status, tc.server.answer = http.StatusOK, `{"agent_id":"`+addAgentID+`","is_default":true}`
			code, stdout, stderr, writes := runAdd(t, tc.server, "", "--default")
			if code != 0 || stdout != tc.server.answer || stderr != "" {
				t.Fatalf("exit = %d, stdout=%q, stderr=%q", code, stdout, stderr)
			}
			if want := `{"agent_id":"` + addAgentID + `","default":true}`; len(writes) != 1 || writes[0].Raw != want {
				t.Errorf("writes = %v, want one %s", writes, want)
			}
		})
	}
}

func TestBotAgentsAddExplainsRefusal(t *testing.T) {
	hint := []string{addAgentID, "another workspace", "kei agents get " + addAgentID, "kei bot status --installation " + addBotID}
	for _, tc := range []struct {
		name   string
		status int
		answer string
		want   []string
	}{
		{"agent, from #684 on", http.StatusNotFound, "agent assignment not found", hint},
		{"agent, before #684", http.StatusUnprocessableEntity, "agent does not belong to organization", hint},
		{"bot", http.StatusNotFound, "installation not found", []string{"has no bot " + addBotID, "kei bot list"}},
		{"not an admin", http.StatusForbidden, "admin required\u001b[2J", []string{"admin required", "HTTP 403"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer := strings.ReplaceAll(`{"error":{"code":1,"message":"`+tc.answer+`"}}`, "\x1b", `\u001b`)
			code, stdout, stderr, writes := runAdd(t, addServer{status: tc.status, answer: answer}, "")
			if code != 1 || stdout != "" || len(writes) != 1 || strings.Contains(stderr, "\x1b") {
				t.Errorf("exit = %d, stdout=%q, writes = %v, stderr=%q", code, stdout, writes, stderr)
			}
			for _, want := range tc.want {
				if !strings.Contains(stderr, want) {
					t.Errorf("message lacks %q: %s", want, stderr)
				}
			}
		})
	}
}

// The order matters: a credential for a bot without an agent creates one.
func TestHelpShowsAgentFlow(t *testing.T) {
	var usage, add bytes.Buffer
	PrintUsage(&usage)
	runBotAgentsAdd([]string{"-h"}, &add, &add, http.DefaultClient, &memoryCredentialStore{})
	for name, text := range map[string]string{"kei help": usage.String(), "kei bot agents add -h": add.String()} {
		i := strings.Index(text, "To run a bot as an agent you create")
		if i < 0 {
			t.Errorf("%s lacks the flow:\n%s", name, text)
			continue
		}
		text = text[i:]
		for _, step := range []string{"kei agents create", "kei bot init --agent", "kei bot agents add", "--default", "kei bot credential"} {
			j := strings.Index(text, step)
			if j < 0 {
				t.Errorf("%s: %q is missing or out of order", name, step)
				break
			}
			text = text[j:]
		}
	}
	for _, want := range []string{"first agent", "same workspace"} {
		if !strings.Contains(add.String(), want) {
			t.Errorf("kei bot agents add -h lacks %q:\n%s", want, add.String())
		}
	}
}
