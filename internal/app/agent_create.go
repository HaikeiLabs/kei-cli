package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"text/tabwriter"
)

// agentSummary is the part of the catalog's agent row the CLI prints.
type agentSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	WorkspaceID string `json:"workspace_id,omitempty"`
}

// agentWorkspaceQuery resolves --workspace (default: the organization's default
// workspace) into the org_id/workspace_id query the catalog's agent routes take.
func agentWorkspaceQuery(command, workspace string, session *apiSession, stderr io.Writer) (url.Values, bool) {
	sel, err := selectWorkspace(workspace, session.baseURL)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", command, err)
		return nil, false
	}
	if sel.fromIDEnv {
		fmt.Fprintln(stderr, deprecationNote)
	}
	workspaceID, err := resolveWorkspaceSelection(context.Background(), session.client, session.baseURL, session.token, sel)
	if err != nil {
		fmt.Fprintf(stderr, "%s: resolve workspace: %v\n", command, err)
		return nil, false
	}
	return url.Values{"org_id": {session.orgID}, "workspace_id": {workspaceID}}, true
}

// runAgentCreate creates a workspace agent. Kei creates the agent's own
// principal with it (HAI-1277), so `kei groups members add GROUP --agent NAME`
// can give it agent permissions straight away.
// usageAgentsListCreate is the kei help entry for kei agents list and
// kei agents create.
var usageAgentsListCreate = registerUsage(usageAreaWorkspaces, 70, "kei agents list [--workspace WORKSPACE] [--json] | create --name NAME [--description TEXT] [--workspace WORKSPACE] [--yes] [--json]", "list agents, or create an agent with its own principal")

func runAgentCreate(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("agents", "create", "Create an agent", stdout, stderr)
	name := lc.fs.String("name", "", "agent name (required)")
	description := lc.fs.String("description", "", "what the agent is for")
	workspace := workspaceFlag(lc.fs)
	yes := yesFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	if helpRequested(args) {
		lc.printUsage(lc.stdout)
		return 0
	}
	if _, err := parsePositionals(lc.fs, args, 0); err != nil {
		fmt.Fprintln(stderr, "agents create takes no positional arguments; pass --name")
		return 2
	}
	if strings.TrimSpace(*name) == "" {
		fmt.Fprintln(stderr, "agents create: --name is required")
		return 2
	}
	if !confirmWrite(stdin, stderr, *yes, fmt.Sprintf("Create agent %s?", *name)) {
		return 2
	}
	session, ok := openAPISession("agents create", stderr, client, store)
	if !ok {
		return 1
	}
	query, ok := agentWorkspaceQuery("agents create", *workspace, session, stderr)
	if !ok {
		return 1
	}
	body := map[string]string{"name": strings.TrimSpace(*name), "description": strings.TrimSpace(*description)}
	_, payload, err := session.do(http.MethodPost, "/api/v1/agents", query, body)
	if err != nil {
		fmt.Fprintf(stderr, "agents create: %v\n", err)
		return 1
	}
	if *jsonOutput {
		writeJSONPayload(stdout, payload)
		return 0
	}
	var created agentSummary
	if err := json.Unmarshal(payload, &created); err != nil || created.ID == "" {
		fmt.Fprintf(stderr, "agents create: decode response: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Created agent %s (%s).\n", created.Name, created.ID)
	return 0
}

// runAgentList lists the agents in a workspace.
func runAgentList(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("agents", "list", "List agents", stdout, stderr)
	workspace := workspaceFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	if helpRequested(args) {
		lc.printUsage(lc.stdout)
		return 0
	}
	if _, err := parsePositionals(lc.fs, args, 0); err != nil {
		fmt.Fprintln(stderr, "agents list takes no positional arguments")
		return 2
	}
	session, ok := openAPISession("agents list", stderr, client, store)
	if !ok {
		return 1
	}
	query, ok := agentWorkspaceQuery("agents list", *workspace, session, stderr)
	if !ok {
		return 1
	}
	_, payload, err := session.do(http.MethodGet, "/api/v1/agents", query, nil)
	if err != nil {
		fmt.Fprintf(stderr, "agents list: %v\n", err)
		return 1
	}
	var agents []agentSummary
	if err := json.Unmarshal(payload, &agents); err != nil {
		fmt.Fprintf(stderr, "agents list: decode response: %v\n", err)
		return 1
	}
	if *jsonOutput {
		// The catalog's rows unchanged, including each agent's own
		// service_principal_id, for scripts that open agent-permission sessions.
		if agents == nil {
			fmt.Fprintln(stdout, "[]")
			return 0
		}
		writeJSONPayload(stdout, payload)
		return 0
	}
	if len(agents) == 0 {
		fmt.Fprintln(stdout, "No agents.")
		return 0
	}
	table := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "ID\tNAME\tDESCRIPTION")
	for _, agent := range agents {
		fmt.Fprintf(table, "%s\t%s\t%s\n", agent.ID, agent.Name, agent.Description)
	}
	_ = table.Flush()
	return 0
}

// runAgentGroupMembership adds an agent to a group or removes it: the agent's
// own principal becomes a member, so Kei checks that group when the agent uses
// agent permissions (HAI-1277). GROUP and --agent accept names or IDs.
func runAgentGroupMembership(args []string, add bool, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	verb := "remove"
	if add {
		verb = "add"
	}
	lc := newCommandFlags("groups", "members "+verb, "Manage an agent's group membership", stdout, stderr).WithArgs("GROUP")
	workspace := workspaceFlag(lc.fs)
	agent := lc.fs.String("agent", "", "agent name or ID (required)")
	yes := yesFlag(lc.fs)
	if helpRequested(args) {
		lc.printUsage(lc.stdout)
		return 0
	}
	pos, err := parsePositionals(lc.fs, args, 1)
	if err != nil {
		fmt.Fprintf(stderr, "groups members %s requires a group name or ID and --agent\n", verb)
		return 2
	}
	if !requireFlags(lc.fs, stderr, "agent") {
		return 2
	}
	if !confirmWrite(stdin, stderr, *yes, map[bool]string{true: "Add the agent to the group?", false: "Remove the agent from the group?"}[add]) {
		return 2
	}
	session, ok := openAPISession("groups members "+verb, stderr, client, store)
	if !ok {
		return 1
	}
	workspaceID, ok := resolveGroupsWorkspace("members "+verb, *workspace, session, stderr)
	if !ok {
		return 1
	}
	groupID, _, err := resolveGroupByNameOrID(session, workspaceID, pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "groups members %s: %v\n", verb, err)
		return 1
	}
	agentID, err := resolveAgentID(session, *agent)
	if err != nil {
		fmt.Fprintf(stderr, "groups members %s: %v\n", verb, err)
		return 1
	}
	path := "/api/v1/organizations/" + url.PathEscape(session.orgID) + "/workspaces/" + url.PathEscape(workspaceID) + "/agents/" + url.PathEscape(agentID) + "/groups"
	method := http.MethodPost
	body := any(map[string]string{"group_id": groupID})
	if !add {
		method = http.MethodDelete
		path += "/" + url.PathEscape(groupID)
		body = nil
	}
	if _, _, err := session.do(method, path, nil, body); err != nil {
		fmt.Fprintf(stderr, "groups members %s: %v\n", verb, err)
		return 1
	}
	fmt.Fprintf(stdout, "%s agent %s %s group %s.\n", map[bool]string{true: "Added", false: "Removed"}[add], *agent, map[bool]string{true: "to", false: "from"}[add], pos[0])
	return 0
}

func writeJSONPayload(stdout io.Writer, payload []byte) {
	if len(payload) == 0 {
		return
	}
	_, _ = stdout.Write(payload)
	if payload[len(payload)-1] != '\n' {
		fmt.Fprintln(stdout)
	}
}
