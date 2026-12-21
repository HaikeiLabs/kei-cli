package app

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// usageAgentsGet is the kei help entry for kei agents get.
var usageAgentsGet = registerUsage(usageAreaWorkspaces, 75, "kei agents get AGENT [--workspace WORKSPACE] [--json]", "show an agent")

// usageAgentsUpdate is the kei help entry for kei agents update.
var usageAgentsUpdate = registerUsage(usageAreaWorkspaces, 76, "kei agents update AGENT [--name NAME] [--description TEXT] [--workspace WORKSPACE] [--json]", "update an agent's name or description")

// agentUpdatePayload is the writeable surface of PUT /api/v1/agents/{id}:
// exactly the four fields the catalog's updateAgentHandler accepts and its
// repository Update writes (HAI-1451).
type agentUpdatePayload struct {
	Name           string `json:"name"`
	Description    string `json:"description"`
	ConnectionID   string `json:"connection_id"`
	ModelProfileID string `json:"model_profile_id"`
}

// agentRead carries the GET /api/v1/agents/{id} fields the CLI uses. The
// rest of the object is server-owned: PUT never names it, so it survives an
// update untouched.
type agentRead struct {
	ID                 string  `json:"id"`
	Name               string  `json:"name"`
	Description        string  `json:"description"`
	WorkspaceID        *string `json:"workspace_id,omitempty"`
	Status             string  `json:"status"`
	ConnectionID       string  `json:"connection_id"`
	ModelProfileID     *string `json:"model_profile_id,omitempty"`
	ServicePrincipalID *string `json:"service_principal_id,omitempty"`
}

// agentScopedQuery resolves the AGENT positional and the --workspace flag to
// the org_id+workspace_id query the agent routes take. An explicitly passed
// --workspace accepts a workspace name or ID the way kei agents move does;
// empty falls back to the default workspace.
func agentScopedQuery(command, agent, workspace string, stderr io.Writer, session *apiSession) (string, url.Values, bool) {
	agentID, err := resolveAgentID(session, agent)
	if err != nil {
		fmt.Fprintf(stderr, "%s: resolve agent: %v\n", command, err)
		return "", nil, false
	}
	var workspaceID string
	if workspace != "" {
		workspaceID, err = resolveScopedWorkspace(context.Background(), session.client, session.baseURL, session.token, workspaceSelection{value: workspace})
		if err != nil {
			fmt.Fprintf(stderr, "%s: resolve workspace: %v\n", command, err)
			return "", nil, false
		}
	} else {
		sel, selErr := selectWorkspace("", session.baseURL)
		if selErr != nil {
			fmt.Fprintf(stderr, "%s: %v\n", command, selErr)
			return "", nil, false
		}
		if sel.fromIDEnv {
			fmt.Fprintln(stderr, deprecationNote)
		}
		workspaceID, err = resolveWorkspaceSelection(context.Background(), session.client, session.baseURL, session.token, sel)
		if err != nil {
			fmt.Fprintf(stderr, "%s: resolve workspace: %v\n", command, err)
			return "", nil, false
		}
	}
	return agentID, url.Values{"org_id": {session.orgID}, "workspace_id": {workspaceID}}, true
}

// agentWorkspaceOf returns the workspace the agent is in, "" when org-level.
func agentWorkspaceOf(agent *agentRead) string {
	if agent.WorkspaceID == nil {
		return ""
	}
	return *agent.WorkspaceID
}

// agentWorkspaceMismatch refuses an explicitly passed --workspace that does
// not name the workspace the agent is in (HAI-1451 review): the catalog's
// agent GET and PUT are org-wide, so without this check a flag naming another
// workspace would silently touch an agent it does not cover. requested is the
// resolved workspace ID, raw the flag value the operator passed.
func agentWorkspaceMismatch(command, agentName, agentWorkspace, requested, raw string, stderr io.Writer) bool {
	if raw == "" || agentWorkspace == requested {
		return false
	}
	if agentWorkspace == "" {
		safeFprintf(stderr, "%s: agent %q is not in any workspace, so --workspace %s (%s) does not match; rerun without --workspace\n", command, agentName, raw, requested)
		return true
	}
	safeFprintf(stderr, "%s: agent %q is in workspace %s, not %s from --workspace %s; rerun without --workspace or pass the agent's workspace\n", command, agentName, agentWorkspace, requested, raw)
	return true
}

func runAgentGet(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("agents", "get", "Show an agent", stdout, stderr).WithArgs("AGENT")
	workspace := workspaceFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	if helpRequested(args) {
		lc.printUsage(lc.stdout)
		return 0
	}
	pos, err := parsePositionals(lc.fs, args, 1)
	if err != nil {
		fmt.Fprintln(stderr, "agents get requires an agent ID or name")
		return 2
	}
	session, ok := openAPISession("agents get", stderr, client, store)
	if !ok {
		return 1
	}
	agentID, query, ok := agentScopedQuery("agents get", pos[0], *workspace, stderr, session)
	if !ok {
		return 1
	}
	_, payload, err := session.do(http.MethodGet, "/api/v1/agents/"+url.PathEscape(agentID), query, nil)
	if err != nil {
		fmt.Fprintf(stderr, "agents get: %v\n", err)
		return 1
	}
	var agent agentRead
	if err := json.Unmarshal(payload, &agent); err != nil {
		fmt.Fprintf(stderr, "agents get: decode response: %v\n", err)
		return 1
	}
	if agentWorkspaceMismatch("agents get", pos[0], agentWorkspaceOf(&agent), query.Get("workspace_id"), *workspace, stderr) {
		return 1
	}
	if *jsonOutput {
		writeJSONPayload(stdout, payload)
		return 0
	}
	safeFprintf(stdout, "ID:          %s\nName:        %s\n", agent.ID, agent.Name)
	if agent.Description != "" {
		safeFprintf(stdout, "Description: %s\n", agent.Description)
	}
	if agent.WorkspaceID != nil && *agent.WorkspaceID != "" {
		safeFprintf(stdout, "Workspace:   %s\n", *agent.WorkspaceID)
	}
	if agent.Status != "" {
		safeFprintf(stdout, "Status:      %s\n", agent.Status)
	}
	if agent.ConnectionID != "" {
		safeFprintf(stdout, "Connection:  %s\n", agent.ConnectionID)
	}
	if agent.ModelProfileID != nil && *agent.ModelProfileID != "" {
		safeFprintf(stdout, "Model profile: %s\n", *agent.ModelProfileID)
	}
	if agent.ServicePrincipalID != nil && *agent.ServicePrincipalID != "" {
		safeFprintf(stdout, "Service principal: %s\n", *agent.ServicePrincipalID)
	}
	return 0
}

func runAgentUpdate(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("agents", "update", "Update an agent's name or description", stdout, stderr).WithArgs("AGENT")
	name := lc.fs.String("name", "", "new agent name")
	description := lc.fs.String("description", "", "new agent description")
	workspace := workspaceFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	if helpRequested(args) {
		lc.printUsage(lc.stdout)
		return 0
	}
	pos, err := parsePositionals(lc.fs, args, 1)
	if err != nil {
		fmt.Fprintln(stderr, "agents update requires an agent ID or name")
		return 2
	}
	var hasName, hasDescription bool
	lc.fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "name":
			hasName = true
		case "description":
			hasDescription = true
		}
	})
	if !hasName && !hasDescription {
		fmt.Fprintln(stderr, "agents update requires --name or --description")
		return 2
	}
	if hasName && strings.TrimSpace(*name) == "" {
		fmt.Fprintln(stderr, "--name must not be empty")
		return 2
	}
	session, ok := openAPISession("agents update", stderr, client, store)
	if !ok {
		return 1
	}
	agentID, query, ok := agentScopedQuery("agents update", pos[0], *workspace, stderr, session)
	if !ok {
		return 1
	}
	// PUT replaces the whole object: read the agent first and echo every
	// writeable field the flags do not name — description and model profile
	// included — so nothing the CLI can preserve is silently dropped.
	_, payload, err := session.do(http.MethodGet, "/api/v1/agents/"+url.PathEscape(agentID), query, nil)
	if err != nil {
		fmt.Fprintf(stderr, "agents update: read agent: %v\n", err)
		return 1
	}
	var agent agentRead
	if err := json.Unmarshal(payload, &agent); err != nil {
		fmt.Fprintf(stderr, "agents update: decode agent: %v\n", err)
		return 1
	}
	// Refuse before any PUT: --workspace must name the workspace the agent
	// is in, or the org-wide PUT would rewrite an agent it does not cover.
	if agentWorkspaceMismatch("agents update", pos[0], agentWorkspaceOf(&agent), query.Get("workspace_id"), *workspace, stderr) {
		return 1
	}
	body := agentUpdatePayload{
		Name:         agent.Name,
		Description:  agent.Description,
		ConnectionID: agent.ConnectionID,
	}
	if agent.ModelProfileID != nil {
		body.ModelProfileID = *agent.ModelProfileID
	}
	if hasName {
		body.Name = strings.TrimSpace(*name)
	}
	if hasDescription {
		body.Description = *description
	}
	_, payload, err = session.do(http.MethodPut, "/api/v1/agents/"+url.PathEscape(agentID), query, body)
	if err != nil {
		fmt.Fprintf(stderr, "agents update: %v\n", err)
		return 1
	}
	if *jsonOutput {
		writeJSONPayload(stdout, payload)
		return 0
	}
	fmt.Fprintf(stdout, "Updated agent %s.\n", pos[0])
	return 0
}
