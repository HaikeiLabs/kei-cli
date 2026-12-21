package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

type runtimeInstallationAgent struct {
	InstallationID string `json:"installation_id"`
	AgentID        string `json:"agent_id"`
	IsDefault      bool   `json:"is_default"`
}

var botAgentsGroup = commandGroup{
	name: "bot agents",
	commands: []groupCommand{
		{name: "list", summary: "List bot agents"},
		{name: "add", summary: "Add an agent to a bot"},
		{name: "remove", summary: "Remove an agent from a bot"},
	},
}

// usageBotAgents is the kei help entry for kei bot agents.
var usageBotAgents = registerUsage(usageAreaRuntimes, 110, "kei bot agents list|add|remove --installation ID [--agent ID] [--default]", "manage the agents attached to an installation")

func runBotAgentsCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := botAgentsGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "list":
		return runBotAgentsList(rest, stdout, stderr, client, store)
	case "add":
		return runBotAgentsAdd(rest, stdout, stderr, client, store)
	case "remove":
		return runBotAgentsRemove(rest, stdout, stderr, client, store)
	default:
		panic("unexpected subcommand: " + sub)
	}
}

func loadCLIWebToken(store credentialStore, stderr io.Writer) (string, string, bool) {
	baseURL, err := normalizedKeiWebURL(keiWebURL())
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return "", "", false
	}
	token, err := store.Load(baseURL)
	if err != nil {
		fmt.Fprintln(stderr, "not logged in; run kei login first")
		return "", "", false
	}
	return baseURL, token, true
}

func runBotAgentsList(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("bot", "agents list", "List bot agents", stdout, stderr)
	installationID := lc.fs.String("installation", "", "Kei installation ID")
	lc.fs.String("agent", "", "Kei agent ID") // accepted but unused by list; validated when passed
	lc.fs.Bool("default", false, "make this the default agent")
	if rc, ok := parseLeaf(lc, args); !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "bot agents list accepts no positional arguments")
		return 2
	}
	if !requireFlags(lc.fs, stderr, "installation") {
		return 2
	}
	if _, err := uuid.Parse(*installationID); err != nil {
		fmt.Fprintln(stderr, "bot agents list: --installation must be a UUID")
		return 2
	}
	baseURL, token, ok := loadCLIWebToken(store, stderr)
	if !ok {
		return 1
	}
	orgID, err := organizationIDFromCLIToken(token)
	if err != nil {
		fmt.Fprintf(stderr, "bot agents list: %v\n", err)
		return 1
	}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/api/v1/organizations/"+url.PathEscape(orgID)+"/runtime-installations/"+url.PathEscape(*installationID)+"/agents", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	statusCode, body, err := doRequest(client, req) // TODO(HAI-362): AIP pagination, request_id on creates
	if err != nil {
		fmt.Fprintf(stderr, "bot agents list: %v\n", err)
		return 1
	}
	if statusCode != http.StatusOK {
		fmt.Fprintf(stderr, "bot agents list returned %d\n", statusCode)
		return 1
	}
	_, _ = stdout.Write(body)
	return 0
}

// agentFlowHelp is the order that gives a bot an agent you made yourself. A
// credential for a bot without a default agent creates one.
const agentFlowHelp = `  To run a bot as an agent you create, run these in order:
    1. kei agents create --name NAME --workspace WORKSPACE
    2. kei bot init --agent AGENT_ID ... for a new bot, or
       kei bot agents add --installation ID --agent AGENT_ID --default for a bot you have
    3. kei bot credential --installation ID --workspace WORKSPACE
  Without step 2, kei bot credential creates an agent for the bot.`

func runBotAgentsAdd(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	const command = "bot agents add"
	lc := newCommandFlags("bot", "agents add", "Add an agent to a bot. The agent must be in the same workspace as the bot.\n\n"+agentFlowHelp, stdout, stderr)
	installationID := lc.fs.String("installation", "", "Kei installation ID")
	agentID := lc.fs.String("agent", "", "Kei agent ID")
	makeDefault := lc.fs.Bool("default", false, "make this the bot's default agent; pass it for a bot's first agent")
	if rc, ok := parseLeaf(lc, args); !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "bot agents add accepts no positional arguments")
		return 2
	}
	if !requireFlags(lc.fs, stderr, "installation", "agent") {
		return 2
	}
	if _, err := uuid.Parse(*installationID); err != nil {
		fmt.Fprintln(stderr, "bot agents add: --installation must be a UUID")
		return 2
	}
	if _, err := uuid.Parse(*agentID); err != nil {
		fmt.Fprintln(stderr, "bot agents add: --agent must be a UUID")
		return 2
	}
	session, ok := openAPISession(command, stderr, client, store)
	if !ok {
		return 1
	}
	if problem := session.agentOutsideBotWorkspace(*installationID, *agentID); problem != "" {
		fmt.Fprintf(stderr, "%s: %s\n", command, problem)
		return 1
	}
	status, payload, err := session.do(http.MethodPost, "/api/v1/organizations/"+url.PathEscape(session.orgID)+"/runtime-installations/"+url.PathEscape(*installationID)+"/agents", nil, map[string]any{"agent_id": *agentID, "default": *makeDefault})
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", command, terminalSafe(err.Error()))
		switch {
		case status == http.StatusNotFound && strings.Contains(err.Error(), "installation not found"):
			safeFprintf(stderr, "Your organization has no bot %s. List your bots with: kei bot list\n", *installationID)
		case status == http.StatusNotFound || status == http.StatusUnprocessableEntity:
			// The catalog gives one answer for both reasons, on purpose.
			safeFprintf(stderr, "Agent %s does not exist in your organization, or it is in another workspace than the bot. Check with:\n  kei agents get %s\n  kei bot status --installation %s\n", *agentID, *agentID, *installationID)
		}
		return 1
	}
	_, _ = stdout.Write(payload)
	return 0
}

// agentOutsideBotWorkspace says why the bot cannot use the agent when the two
// are in different workspaces, naming both. It returns "" when they match and
// whenever it cannot tell: the server decides then.
func (s *apiSession) agentOutsideBotWorkspace(installationID, agentID string) string {
	bot, err := getRuntimeInstallationStatus(context.Background(), s.client, s.baseURL, s.token, s.orgID, installationID)
	if err != nil {
		return ""
	}
	// A bot works in its credential's workspace and, before it has one, in
	// that of its default agent. This is the catalog's rule too.
	workspaceID := bot.WorkspaceID
	if workspaceID == "" && bot.AgentID != "" && bot.AgentID != agentID {
		if current, err := s.agent(bot.AgentID); err == nil {
			workspaceID = agentWorkspaceOf(current)
		}
	}
	if workspaceID == "" {
		return ""
	}
	agent, err := s.agent(agentID)
	if err != nil || agentWorkspaceOf(agent) == workspaceID {
		return ""
	}
	names := s.workspaceNames()
	label := func(id string) string {
		if names[id] == "" {
			return "workspace " + terminalSafe(id)
		}
		return fmt.Sprintf("workspace %q", names[id])
	}
	where := "is not in any workspace"
	if id := agentWorkspaceOf(agent); id != "" {
		where = "is in " + label(id)
	}
	return fmt.Sprintf("agent %q %s, but bot %q is in %s. A bot can only use agents of its own workspace. Nothing was changed.\nList the agents you can add with: kei agents list --workspace %s",
		agent.Name, where, bot.DisplayName, label(workspaceID), terminalSafe(workspaceID))
}

// agentOutsideWorkspace says why bot init cannot use the agent in the
// workspace, naming both, before anything is created. It returns "" when the
// agent is in the workspace and whenever it cannot tell: the server decides
// then, as for kei bot agents add.
func (s *apiSession) agentOutsideWorkspace(agentID, workspaceID string) string {
	agent, err := s.agent(agentID)
	if err != nil || agentWorkspaceOf(agent) == workspaceID {
		return ""
	}
	names := s.workspaceNames()
	label := func(id string) string {
		if names[id] == "" {
			return "workspace " + terminalSafe(id)
		}
		return fmt.Sprintf("workspace %q", terminalSafe(names[id]))
	}
	where := "is not in any workspace"
	if id := agentWorkspaceOf(agent); id != "" {
		where = "is in " + label(id)
	}
	listArg := workspaceID
	if name := names[workspaceID]; name != "" && !strings.ContainsAny(name, " \t\n'\"$`\\;|&<>()*?![]{}") {
		listArg = name
	}
	return fmt.Sprintf("agent %q %s, not %s from --workspace. A bot can only use agents of its own workspace. Nothing was created.\nList the agents you can use with: kei agents list --workspace %s",
		terminalSafe(agent.Name), where, label(workspaceID), terminalSafe(listArg))
}

// agent reads one agent of the organization, in any workspace.
func (s *apiSession) agent(id string) (*agentRead, error) {
	_, payload, err := s.do(http.MethodGet, "/api/v1/agents/"+url.PathEscape(id), url.Values{"org_id": {s.orgID}}, nil)
	if err != nil {
		return nil, err
	}
	var agent agentRead
	if err := json.Unmarshal(payload, &agent); err != nil {
		return nil, fmt.Errorf("decode agent: %w", err)
	}
	if agent.ID == "" {
		return nil, errors.New("agent response is incomplete")
	}
	return &agent, nil
}

func runBotAgentsRemove(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("bot", "agents remove", "Remove an agent from a bot", stdout, stderr)
	installationID := lc.fs.String("installation", "", "Kei installation ID")
	agentID := lc.fs.String("agent", "", "Kei agent ID")
	lc.fs.Bool("default", false, "make this the default agent")
	if rc, ok := parseLeaf(lc, args); !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "bot agents remove accepts no positional arguments")
		return 2
	}
	if !requireFlags(lc.fs, stderr, "installation", "agent") {
		return 2
	}
	if _, err := uuid.Parse(*installationID); err != nil {
		fmt.Fprintln(stderr, "bot agents remove: --installation must be a UUID")
		return 2
	}
	if _, err := uuid.Parse(*agentID); err != nil {
		fmt.Fprintln(stderr, "bot agents remove: --agent must be a UUID")
		return 2
	}
	baseURL, token, ok := loadCLIWebToken(store, stderr)
	if !ok {
		return 1
	}
	orgID, err := organizationIDFromCLIToken(token)
	if err != nil {
		fmt.Fprintf(stderr, "bot agents remove: %v\n", err)
		return 1
	}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodDelete, baseURL+"/api/v1/organizations/"+url.PathEscape(orgID)+"/runtime-installations/"+url.PathEscape(*installationID)+"/agents/"+url.PathEscape(*agentID), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return doBotAgentMutation(req, stdout, stderr, client)
}

func doBotAgentMutation(req *http.Request, stdout, stderr io.Writer, client *http.Client) int {
	statusCode, body, err := doRequest(client, req) // TODO(HAI-362): AIP pagination, request_id on creates
	if err != nil {
		fmt.Fprintf(stderr, "bot agents request: %v\n", err)
		return 1
	}
	if statusCode != http.StatusOK && statusCode != http.StatusNoContent {
		fmt.Fprintf(stderr, "bot agents request returned %d\n", statusCode)
		return 1
	}
	if statusCode == http.StatusOK {
		_, _ = stdout.Write(body)
	}
	return 0
}
