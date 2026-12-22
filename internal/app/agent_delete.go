package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// usageAgentsDelete is the kei help entry for kei agents delete.
var usageAgentsDelete = registerUsage(usageAreaWorkspaces, 90, "kei agents delete AGENT [--workspace WORKSPACE] [--yes] [--json]", "delete an agent")

func runAgentDelete(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("agents", "delete", "Delete an agent", stdout, stderr).WithArgs("AGENT")
	workspace := workspaceFlag(lc.fs)
	yes := yesFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	if helpRequested(args) {
		lc.printUsage(lc.stdout)
		return 0
	}
	pos, err := parsePositionals(lc.fs, args, 1)
	if err != nil {
		fmt.Fprintln(stderr, "agents delete requires an agent ID or name")
		return 2
	}
	session, ok := openAPISession("agents delete", stderr, client, store)
	if !ok {
		return 1
	}
	agentID, err := resolveAgentID(session, pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "agents delete: resolve agent: %v\n", err)
		return 1
	}
	sel, err := selectWorkspace(*workspace, session.baseURL)
	if err != nil {
		fmt.Fprintf(stderr, "agents delete: %v\n", err)
		return 1
	}
	if sel.fromIDEnv {
		fmt.Fprintln(stderr, deprecationNote)
	}
	workspaceID, err := resolveWorkspaceSelection(context.Background(), session.client, session.baseURL, session.token, sel)
	if err != nil {
		fmt.Fprintf(stderr, "agents delete: resolve workspace: %v\n", err)
		return 1
	}
	if !confirmWrite(stdin, stderr, *yes, fmt.Sprintf("Delete agent %s? Its runtime installations, groups, connector bindings and model-profile assignment must be removed first. Pass --yes to confirm without prompting.", pos[0])) {
		return 2
	}
	// Tenant scope rides the query string exactly like the agent Get contract:
	// DELETE /api/v1/agents/{id}?org_id={org_id}&workspace_id={workspace_id}.
	query := url.Values{"org_id": {session.orgID}, "workspace_id": {workspaceID}}
	_, payload, err := session.do(http.MethodDelete, "/api/v1/agents/"+url.PathEscape(agentID), query, nil)
	if err != nil {
		fmt.Fprintf(stderr, "agents delete: %v\n", err)
		return 1
	}
	if *jsonOutput {
		if len(payload) > 0 {
			_, _ = stdout.Write(payload)
			if payload[len(payload)-1] != '\n' {
				fmt.Fprintln(stdout)
			}
		}
		return 0
	}
	fmt.Fprintf(stdout, "Deleted agent %s.\n", pos[0])
	return 0
}
