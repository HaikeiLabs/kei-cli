package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/google/uuid"
)

type workspaceInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsDefault bool   `json:"is_default"`
}

var workspaceGroup = commandGroup{
	name: "workspaces",
	commands: []groupCommand{
		{name: "list", summary: "List workspaces"},
		{name: "use", summary: "Set the current workspace"},
		{name: "current", summary: "Show the current workspace"},
		{name: "get", summary: "Show a workspace"},
		{name: "update", summary: "Rename a workspace"},
		{name: "create", summary: "Create a new workspace"},
		{name: "delete", summary: "Delete a workspace"},
		{name: "members", summary: "List or add workspace members"},
	},
}

// usageWorkspaces is the kei help entry for kei workspaces.
var usageWorkspaces = registerUsage(usageAreaWorkspaces, 10, "kei workspaces list [--json] | get WORKSPACE [--json] | create --name NAME [--json] [--yes] | update WORKSPACE --name NAME [--json] | delete WORKSPACE [--yes] [--json]", "list, show, rename, create or delete workspaces")

// usageWorkspacesMembers is the kei help entry for kei workspaces members.
var usageWorkspacesMembers = registerUsage(usageAreaWorkspaces, 15, "kei workspaces members list WORKSPACE [--json] | add WORKSPACE USER [--role member] [--yes]", "list a workspace's members or add one")

func runWorkspaceCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := workspaceGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "list":
		return runWorkspaceListCommand(rest, stdout, stderr, client, store)
	case "use":
		return runWorkspaceUseCommand(rest, stdout, stderr, client, store)
	case "current":
		return runWorkspaceCurrentCommand(rest, stdout, stderr)
	case "create":
		return runWorkspaceCreateCommand(rest, stdout, stderr, stdin, client, store)
	case "get":
		return runWorkspaceGetCommand(rest, stdout, stderr, client, store)
	case "update":
		return runWorkspaceUpdateCommand(rest, stdout, stderr, client, store)
	case "delete":
		return runWorkspaceDeleteCommand(rest, stdout, stderr, stdin, client, store)
	case "members":
		return runWorkspaceMembersCommand(rest, stdout, stderr, stdin, client, store)
	default:
		panic("unexpected subcommand: " + sub)
	}
}

// runWorkspaceUseCommand saves the named workspace as the current one for the
// login on this host, so later commands can omit --workspace.
func runWorkspaceUseCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("workspaces", "use", "Set the current workspace", stdout, stderr).WithArgs("NAME_OR_ID")
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 1 {
		fmt.Fprintln(stderr, "workspaces use requires one workspace name or ID")
		return 2
	}
	name := lc.fs.Arg(0)
	if strings.TrimSpace(name) == "" {
		fmt.Fprintln(stderr, "workspaces use requires a non-blank workspace name or ID")
		return 2
	}

	baseURL, err := normalizedKeiWebURL(keiWebURL())
	if err != nil {
		fmt.Fprintf(stderr, "workspaces use: %v\n", err)
		return 2
	}
	cliToken, err := store.Load(baseURL)
	if err != nil {
		fmt.Fprintln(stderr, "workspaces use: not logged in; run kei login first")
		return 1
	}
	// A workspace ID is accepted too; the saved current workspace is still
	// the NAME, because every fallback consumer resolves saved values as
	// names.
	workspace, err := resolveWorkspaceRow(context.Background(), client, baseURL, cliToken, name)
	if err != nil {
		fmt.Fprintf(stderr, "workspaces use: %v\n", err)
		return 1
	}
	if err := saveCurrentWorkspace(baseURL, workspace.Name); err != nil {
		fmt.Fprintf(stderr, "workspaces use: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Now using workspace %s.\n", workspace.Name)
	return 0
}

// runWorkspaceCurrentCommand prints the current workspace saved for this host.
func runWorkspaceCurrentCommand(args []string, stdout, stderr io.Writer) int {
	lc := newCommandFlags("workspaces", "current", "Show the current workspace", stdout, stderr)
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "workspaces current accepts no positional arguments")
		return 2
	}
	baseURL, err := normalizedKeiWebURL(keiWebURL())
	if err != nil {
		fmt.Fprintf(stderr, "workspaces current: %v\n", err)
		return 2
	}
	name, err := loadCurrentWorkspace(baseURL)
	if err != nil {
		fmt.Fprintf(stderr, "workspaces current: %v\n", err)
		return 1
	}
	if name == "" {
		fmt.Fprintln(stdout, "No current workspace set; run kei workspaces use NAME.")
		return 0
	}
	fmt.Fprintln(stdout, name)
	return 0
}

func runWorkspaceListCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("workspaces", "list", "List workspaces", stdout, stderr)
	jsonOutput := jsonFlag(lc.fs)
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "workspaces list accepts no positional arguments")
		return 2
	}

	baseURL, err := normalizedKeiWebURL(keiWebURL())
	if err != nil {
		fmt.Fprintf(stderr, "workspaces list: %v\n", err)
		return 2
	}
	cliToken, err := store.Load(baseURL)
	if err != nil {
		fmt.Fprintln(stderr, "workspaces list: not logged in; run kei login first")
		return 1
	}

	workspaces, err := listWorkspaces(context.Background(), client, baseURL, cliToken)
	if err != nil {
		fmt.Fprintf(stderr, "workspaces list: %v\n", err)
		return 1
	}

	if *jsonOutput {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(workspaces)
		return 0
	}

	if len(workspaces) == 0 {
		fmt.Fprintln(stdout, "No workspaces found.")
		return 0
	}

	currentName, err := loadCurrentWorkspace(baseURL)
	if err != nil {
		fmt.Fprintf(stderr, "workspaces list: %v\n", err)
		return 1
	}
	for _, w := range workspaces {
		if w.Name == currentName {
			fmt.Fprintf(stdout, "* %s\n", w.Name)
		} else {
			fmt.Fprintf(stdout, "  %s\n", w.Name)
		}
	}
	return 0
}

// runWorkspaceCreateCommand creates a workspace in the CLI token's
// organization. The body carries only the name: the server records the
// authenticated caller as the creator and grants them initial membership.
func runWorkspaceCreateCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("workspaces", "create", "Create a new workspace", stdout, stderr)
	name := lc.fs.String("name", "", "workspace name (required)")
	jsonOutput := jsonFlag(lc.fs)
	yes := yesFlag(lc.fs)
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "workspaces create accepts no positional arguments")
		return 2
	}
	if !requireFlags(lc.fs, stderr, "name") {
		return 2
	}
	if strings.TrimSpace(*name) == "" {
		fmt.Fprintln(stderr, "--name must not be empty")
		return 2
	}
	if !confirmWrite(stdin, stderr, *yes, "Create workspace "+*name+"?") {
		return 2
	}
	session, ok := openAPISession("workspaces create", stderr, client, store)
	if !ok {
		return 1
	}
	_, payload, err := session.do(http.MethodPost, "/api/v1/organizations/"+url.PathEscape(session.orgID)+"/workspaces", nil, map[string]string{"name": *name})
	if err != nil {
		fmt.Fprintf(stderr, "workspaces create: %v\n", err)
		return 1
	}
	var created workspaceInfo
	if err := json.Unmarshal(payload, &created); err != nil || created.ID == "" {
		fmt.Fprintln(stderr, "workspaces create: decode response: missing workspace id")
		return 1
	}
	if *jsonOutput {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(created)
		return 0
	}
	fmt.Fprintf(stdout, "Created workspace %s.\nWorkspace ID: %s\n", created.Name, created.ID)
	return 0
}

// workspaceMembersGroup is the second level of kei workspaces members.
var workspaceMembersGroup = commandGroup{
	name: "workspaces members",
	commands: []groupCommand{
		{name: "list", summary: "List a workspace's members"},
		{name: "add", summary: "Add a user to a workspace"},
	},
}

// workspaceMemberView is one row of the GET .../members response. The email
// is optional (omitempty on the server): some members have no row email.
type workspaceMemberView struct {
	WorkspaceID string `json:"workspace_id"`
	UserID      string `json:"user_id"`
	Email       string `json:"email,omitempty"`
	Role        string `json:"role"`
	JoinedAt    string `json:"joined_at"`
}

func runWorkspaceMembersCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := workspaceMembersGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "list":
		return runWorkspaceMembersList(rest, stdout, stderr, client, store)
	case "add":
		return runWorkspaceMembersAdd(rest, stdout, stderr, stdin, client, store)
	default:
		// dispatch already validated the subcommand, so this is unreachable.
		panic("unexpected subcommand: " + sub)
	}
}

// resolveWorkspaceArg resolves a WORKSPACE positional (name or ID) against
// the CLI token's organization, for the members commands.
func resolveWorkspaceArg(session *apiSession, value string) (workspaceInfo, error) {
	return resolveWorkspaceRow(context.Background(), session.client, session.baseURL, session.token, value)
}

// workspaceMembersPath is the org-scoped members route for a workspace.
func workspaceMembersPath(session *apiSession, workspaceID string) string {
	return "/api/v1/organizations/" + url.PathEscape(session.orgID) + "/workspaces/" + url.PathEscape(workspaceID) + "/members"
}

// resolveWorkspacePositional is the shared preamble of the workspaces
// commands that take a WORKSPACE positional: it rejects a blank value before
// any request leaves the CLI, opens the API session and resolves the
// positional (a name or an ID) against the CLI token's organization. It
// returns the exit code; nonzero means the caller should return it as-is.
func resolveWorkspacePositional(pos []string, index int, verb string, stderr io.Writer, client *http.Client, store credentialStore) (workspaceInfo, *apiSession, int) {
	if strings.TrimSpace(pos[index]) == "" {
		fmt.Fprintf(stderr, "%s requires a non-blank workspace name or ID\n", verb)
		return workspaceInfo{}, nil, 2
	}
	session, ok := openAPISession(verb, stderr, client, store)
	if !ok {
		return workspaceInfo{}, nil, 1
	}
	ws, err := resolveWorkspaceArg(session, pos[index])
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", verb, err)
		return workspaceInfo{}, nil, 1
	}
	return ws, session, 0
}

// workspaceDetailView is the merged kei workspaces get view. The identity
// fields come from the resolved workspace row (the org workspaces list); the
// plan and billing fields come from the billing GET /api/v1/workspaces/{org}
// route, whose {id} is the ORGANIZATION id (the workspace's org is the CLI
// token's org). Timestamps are deliberately omitted: the two sources would
// show different pairs.
type workspaceDetailView struct {
	ID                 string `json:"id"`
	OrgID              string `json:"org_id"`
	Name               string `json:"name"`
	IsDefault          bool   `json:"is_default"`
	Plan               string `json:"plan,omitempty"`
	Seats              int    `json:"seats,omitempty"`
	BillingEmail       string `json:"billing_email,omitempty"`
	StripeCustomerID   string `json:"stripe_customer_id,omitempty"`
	SubscriptionStatus string `json:"subscription_status,omitempty"`
}

// runWorkspaceGetCommand shows one workspace. WORKSPACE is a name or an ID,
// resolved against the CLI token's organization; the plan and billing fields
// come from the organization's billing profile.
func runWorkspaceGetCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("workspaces", "get", "Show a workspace", stdout, stderr).WithArgs("WORKSPACE")
	jsonOutput := jsonFlag(lc.fs)
	if helpRequested(args) {
		lc.printUsage(lc.stdout)
		return 0
	}
	pos, err := parsePositionals(lc.fs, args, 1)
	if err != nil {
		fmt.Fprintln(stderr, "workspaces get requires a workspace name or ID")
		return 2
	}
	if strings.TrimSpace(pos[0]) == "" {
		fmt.Fprintln(stderr, "workspaces get requires a non-blank workspace name or ID")
		return 2
	}
	session, ok := openAPISession("workspaces get", stderr, client, store)
	if !ok {
		return 1
	}
	ws, err := resolveWorkspaceArg(session, pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "workspaces get: %v\n", err)
		return 1
	}
	// The billing Get route treats {id} as an organization id; the console's
	// proxy only passes the session org id on it. The workspace's org is the
	// CLI token's org, so the CLI sends the org id and labels the merged
	// view with the resolved workspace's own name and ID.
	_, payload, err := session.do(http.MethodGet, "/api/v1/workspaces/"+url.PathEscape(session.orgID), nil, nil)
	if err != nil {
		fmt.Fprintf(stderr, "workspaces get: %v\n", err)
		return 1
	}
	var billing struct {
		Plan               string `json:"plan"`
		Seats              int    `json:"seats"`
		BillingEmail       string `json:"billing_email"`
		StripeCustomerID   string `json:"stripe_customer_id"`
		SubscriptionStatus string `json:"subscription_status"`
	}
	if err := json.Unmarshal(payload, &billing); err != nil {
		fmt.Fprintf(stderr, "workspaces get: decode response: %v\n", err)
		return 1
	}
	detail := workspaceDetailView{
		ID:                 ws.ID,
		OrgID:              session.orgID,
		Name:               ws.Name,
		IsDefault:          ws.IsDefault,
		Plan:               billing.Plan,
		Seats:              billing.Seats,
		BillingEmail:       billing.BillingEmail,
		StripeCustomerID:   billing.StripeCustomerID,
		SubscriptionStatus: billing.SubscriptionStatus,
	}
	if *jsonOutput {
		if err := json.NewEncoder(stdout).Encode(detail); err != nil {
			fmt.Fprintf(stderr, "workspaces get: encode output: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "ID:        %s\n", detail.ID)
	fmt.Fprintf(stdout, "Name:      %s\n", detail.Name)
	fmt.Fprintf(stdout, "Default:   %t\n", detail.IsDefault)
	fmt.Fprintf(stdout, "Org ID:    %s\n", detail.OrgID)
	fmt.Fprintf(stdout, "Plan:      %s\n", detail.Plan)
	fmt.Fprintf(stdout, "Seats:     %d\n", detail.Seats)
	fmt.Fprintf(stdout, "Billing email: %s\n", detail.BillingEmail)
	fmt.Fprintf(stdout, "Subscription: %s\n", detail.SubscriptionStatus)
	return 0
}

// runWorkspaceUpdateCommand renames a workspace via PATCH
// /api/v1/organizations/{org}/workspaces/{ws}?update_mask=name. Only the
// name is updatable through this route.
func runWorkspaceUpdateCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("workspaces", "update", "Rename a workspace", stdout, stderr).WithArgs("WORKSPACE")
	name := lc.fs.String("name", "", "new workspace name (required)")
	jsonOutput := jsonFlag(lc.fs)
	if helpRequested(args) {
		lc.printUsage(lc.stdout)
		return 0
	}
	pos, err := parsePositionals(lc.fs, args, 1)
	if err != nil {
		fmt.Fprintln(stderr, "workspaces update requires a workspace name or ID")
		return 2
	}
	if strings.TrimSpace(pos[0]) == "" {
		fmt.Fprintln(stderr, "workspaces update requires a non-blank workspace name or ID")
		return 2
	}
	if !requireFlags(lc.fs, stderr, "name") {
		return 2
	}
	if strings.TrimSpace(*name) == "" {
		fmt.Fprintln(stderr, "workspaces update: --name must not be blank")
		return 2
	}
	session, ok := openAPISession("workspaces update", stderr, client, store)
	if !ok {
		return 1
	}
	ws, err := resolveWorkspaceArg(session, pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "workspaces update: %v\n", err)
		return 1
	}
	_, payload, err := session.do(http.MethodPatch, "/api/v1/organizations/"+url.PathEscape(session.orgID)+"/workspaces/"+url.PathEscape(ws.ID),
		url.Values{"update_mask": {"name"}}, map[string]string{"name": *name})
	if err != nil {
		fmt.Fprintf(stderr, "workspaces update: %v\n", err)
		return 1
	}
	var renamed workspaceInfo
	if err := json.Unmarshal(payload, &renamed); err != nil || renamed.ID == "" {
		fmt.Fprintln(stderr, "workspaces update: decode response: missing workspace id")
		return 1
	}
	if *jsonOutput {
		_, _ = stdout.Write(payload)
		return 0
	}
	fmt.Fprintf(stdout, "Renamed workspace %s (ID: %s) to %s.\n", ws.Name, ws.ID, renamed.Name)
	// A saved current-workspace entry naming this workspace would now be
	// stale; refresh it.
	if saved, err := loadCurrentWorkspace(session.baseURL); err == nil && saved == ws.Name {
		if err := saveCurrentWorkspace(session.baseURL, renamed.Name); err != nil {
			fmt.Fprintf(stderr, "workspaces update: refresh saved current workspace: %v\n", err)
			return 1
		}
	}
	return 0
}

// runWorkspaceDeleteCommand deletes a workspace via DELETE
// /api/v1/organizations/{org}/workspaces/{ws}. The server refuses the
// organization default workspace. Nearly every workspace-scoped table
// cascades, so the confirmation names what is deleted with it.
func runWorkspaceDeleteCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("workspaces", "delete", "Delete a workspace", stdout, stderr).WithArgs("WORKSPACE")
	jsonOutput := jsonFlag(lc.fs)
	yes := yesFlag(lc.fs)
	if helpRequested(args) {
		lc.printUsage(lc.stdout)
		return 0
	}
	pos, err := parsePositionals(lc.fs, args, 1)
	if err != nil {
		fmt.Fprintln(stderr, "workspaces delete requires a workspace name or ID")
		return 2
	}
	if strings.TrimSpace(pos[0]) == "" {
		fmt.Fprintln(stderr, "workspaces delete requires a non-blank workspace name or ID")
		return 2
	}
	session, ok := openAPISession("workspaces delete", stderr, client, store)
	if !ok {
		return 1
	}
	ws, err := resolveWorkspaceArg(session, pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "workspaces delete: %v\n", err)
		return 1
	}
	if ws.IsDefault {
		fmt.Fprintln(stderr, "workspaces delete: the organization default workspace cannot be deleted")
		return 1
	}
	if !confirmWrite(stdin, stderr, *yes, fmt.Sprintf("Delete workspace %s (%s)? Its members, groups, agents, connectors and connector bindings, policies, access grants and requests, and other workspace-scoped resources are deleted with it. Pass --yes to confirm without prompting.", ws.Name, ws.ID)) {
		return 2
	}
	if _, _, err := session.do(http.MethodDelete, "/api/v1/organizations/"+url.PathEscape(session.orgID)+"/workspaces/"+url.PathEscape(ws.ID), nil, nil); err != nil {
		fmt.Fprintf(stderr, "workspaces delete: %v\n", err)
		return 1
	}
	if *jsonOutput {
		if err := json.NewEncoder(stdout).Encode(map[string]string{"id": ws.ID, "name": ws.Name, "status": "deleted"}); err != nil {
			fmt.Fprintf(stderr, "workspaces delete: encode output: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "Deleted workspace %s (ID: %s).\n", ws.Name, ws.ID)
	return 0
}

// runWorkspaceMembersList lists a workspace's members. WORKSPACE is a name
// or an ID, resolved against the CLI token's organization.
func runWorkspaceMembersList(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("workspaces", "members list", "List a workspace's members", stdout, stderr).WithArgs("WORKSPACE")
	jsonOutput := jsonFlag(lc.fs)
	if helpRequested(args) {
		lc.printUsage(lc.stdout)
		return 0
	}
	pos, err := parsePositionals(lc.fs, args, 1)
	if err != nil {
		fmt.Fprintln(stderr, "workspaces members list requires a workspace name or ID")
		return 2
	}
	ws, session, rc := resolveWorkspacePositional(pos, 0, "workspaces members list", stderr, client, store)
	if rc != 0 {
		return rc
	}
	_, payload, err := session.do(http.MethodGet, workspaceMembersPath(session, ws.ID), nil, nil)
	if err != nil {
		fmt.Fprintf(stderr, "workspaces members list: %v\n", err)
		return 1
	}
	var members []workspaceMemberView
	if err := json.Unmarshal(payload, &members); err != nil {
		fmt.Fprintf(stderr, "workspaces members list: decode response: %v\n", err)
		return 1
	}
	if *jsonOutput {
		if members == nil {
			members = []workspaceMemberView{}
		}
		if err := json.NewEncoder(stdout).Encode(members); err != nil {
			fmt.Fprintf(stderr, "workspaces members list: encode output: %v\n", err)
			return 1
		}
		return 0
	}
	if len(members) == 0 {
		fmt.Fprintln(stdout, "No members.")
		return 0
	}
	table := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "USER ID\tEMAIL\tROLE\tJOINED")
	for _, m := range members {
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", m.UserID, m.Email, m.Role, m.JoinedAt)
	}
	_ = table.Flush()
	return 0
}

// runWorkspaceMembersAdd adds a user to a workspace, or changes an existing
// member's role when --role is passed. USER is a user ID, or an email
// resolved through the users list. The role defaults to member; the catalog
// enforces org membership and seat capacity.
//
// The members list is read before any write: the catalog's add is
// INSERT ... ON CONFLICT DO UPDATE, so posting an existing member would
// silently overwrite their role. An existing member is therefore left as-is
// unless --role is given explicitly, and a role change says from which role
// to which in its prompt and result.
func runWorkspaceMembersAdd(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("workspaces", "members add", "Add a user to a workspace", stdout, stderr).WithArgs("WORKSPACE USER")
	role := lc.fs.String("role", "", "workspace role: member or admin (default member; without --role an existing member is left as-is)")
	yes := yesFlag(lc.fs)
	if helpRequested(args) {
		lc.printUsage(lc.stdout)
		return 0
	}
	pos, err := parsePositionals(lc.fs, args, 2)
	if err != nil {
		fmt.Fprintln(stderr, "workspaces members add requires a workspace name or ID and a user ID or email")
		return 2
	}
	if strings.TrimSpace(pos[1]) == "" {
		fmt.Fprintln(stderr, "workspaces members add requires a non-blank user ID or email")
		return 2
	}
	roleExplicit := *role != ""
	if roleExplicit && *role != "member" && *role != "admin" {
		fmt.Fprintln(stderr, "workspaces members add: --role must be member or admin")
		return 2
	}
	effectiveRole := *role
	if !roleExplicit {
		effectiveRole = "member"
	}
	ws, session, rc := resolveWorkspacePositional(pos, 0, "workspaces members add", stderr, client, store)
	if rc != 0 {
		return rc
	}
	userID, err := resolveMemberUser(session, pos[1])
	if err != nil {
		fmt.Fprintf(stderr, "workspaces members add: %v\n", err)
		return 1
	}
	// Read the members list first so an existing member is never overwritten
	// by accident (see the doc comment above).
	_, payload, err := session.do(http.MethodGet, workspaceMembersPath(session, ws.ID), nil, nil)
	if err != nil {
		fmt.Fprintf(stderr, "workspaces members add: %v\n", err)
		return 1
	}
	var members []workspaceMemberView
	if err := json.Unmarshal(payload, &members); err != nil {
		fmt.Fprintf(stderr, "workspaces members add: decode response: %v\n", err)
		return 1
	}
	var existing *workspaceMemberView
	for i := range members {
		if members[i].UserID == userID {
			existing = &members[i]
			break
		}
	}
	if existing != nil {
		if !roleExplicit {
			fmt.Fprintf(stdout, "%s is already a member of workspace %s (role %s); nothing to change.\n", pos[1], ws.Name, existing.Role)
			return 0
		}
		if existing.Role == *role {
			fmt.Fprintf(stdout, "%s already has role %s in workspace %s; nothing to change.\n", pos[1], *role, ws.Name)
			return 0
		}
		if !confirmWrite(stdin, stderr, *yes, fmt.Sprintf("Change role of %s in workspace %s (%s) from %s to %s? Pass --yes to confirm without prompting.", pos[1], ws.Name, ws.ID, existing.Role, *role)) {
			return 2
		}
		if _, _, err := session.do(http.MethodPost, workspaceMembersPath(session, ws.ID), nil, map[string]string{"user_id": userID, "role": *role}); err != nil {
			fmt.Fprintf(stderr, "workspaces members add: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Changed role of %s in workspace %s from %s to %s.\n", pos[1], ws.Name, existing.Role, *role)
		return 0
	}
	if !confirmWrite(stdin, stderr, *yes, fmt.Sprintf("Add %s to workspace %s (%s) with role %s? Pass --yes to confirm without prompting.", pos[1], ws.Name, ws.ID, effectiveRole)) {
		return 2
	}
	if _, _, err := session.do(http.MethodPost, workspaceMembersPath(session, ws.ID), nil, map[string]string{"user_id": userID, "role": effectiveRole}); err != nil {
		fmt.Fprintf(stderr, "workspaces members add: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Added %s to workspace %s (role %s).\n", pos[1], ws.Name, effectiveRole)
	return 0
}

// resolveMemberUser resolves the USER argument of members add: a user ID is
// sent as-is; anything else is an email matched case-insensitively against
// the users list (every page). An email matching no user or several users is
// an error, so the CLI never guesses.
func resolveMemberUser(session *apiSession, user string) (string, error) {
	if _, err := uuid.Parse(user); err == nil {
		return user, nil
	}
	email := strings.TrimSpace(user)
	all, err := listAllUsers(session, 200)
	if err != nil {
		return "", fmt.Errorf("resolve user %q: %v", email, err)
	}
	var matches []string
	for _, u := range all {
		if strings.EqualFold(u.Email, email) {
			matches = append(matches, u.userID())
		}
	}
	switch {
	case len(matches) == 0:
		return "", fmt.Errorf("no user with email %q", email)
	case len(matches) > 1:
		return "", fmt.Errorf("%d users match email %q: %s", len(matches), email, strings.Join(matches, ", "))
	}
	return matches[0], nil
}

func pickDefaultWorkspace(workspaces []workspaceInfo) (workspaceInfo, bool) {
	if len(workspaces) == 0 {
		return workspaceInfo{}, false
	}
	for _, ws := range workspaces {
		if ws.IsDefault {
			return ws, true
		}
	}
	return workspaces[0], true
}

func pickDefaultWorkspaceName(workspaces []workspaceInfo, err error) string {
	if err != nil {
		return ""
	}
	ws, ok := pickDefaultWorkspace(workspaces)
	if !ok {
		return ""
	}
	return ws.Name
}

func getOrganizationName(ctx context.Context, client *http.Client, baseURL, cliToken, orgID string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v1/organizations/"+url.PathEscape(orgID), nil)
	if err != nil {
		return "", fmt.Errorf("build organization request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+cliToken)
	status, body, err := doRequest(client, req, 8<<10)
	if err != nil {
		return "", fmt.Errorf("get organization: %w", err)
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("get organization returned %d", status)
	}
	var org struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(body, &org); err != nil {
		return "", fmt.Errorf("decode organization response: %w", err)
	}
	if org.Name == "" {
		return "", fmt.Errorf("organization name is empty")
	}
	return org.Name, nil
}

func listWorkspaces(ctx context.Context, client *http.Client, baseURL, cliToken string) ([]workspaceInfo, error) {
	orgID, err := organizationIDFromCLIToken(cliToken)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v1/organizations/"+url.PathEscape(orgID)+"/workspaces", nil)
	if err != nil {
		return nil, fmt.Errorf("build workspaces request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+cliToken)
	statusCode, body, err := doRequest(client, req, 4<<10) // TODO(HAI-362): explicit oversize error, AIP pagination, request_id on creates
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	if statusCode != http.StatusOK {
		return nil, withCLIUpgradeHint(client, fmt.Errorf("list workspaces returned %d", statusCode))
	}
	var list []workspaceInfo
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("decode workspaces response: %w", err)
	}
	return list, nil
}

// workspaceSelection is the workspace a command targets and where the value
// came from. fromIDEnv marks the deprecated KEI_WORKSPACE_ID, the only
// selection that may carry a UUID. pickDefault is set when no flag, env var
// or saved workspace is present — the caller should list workspaces and
// use the default (is_default) or first accessible.
type workspaceSelection struct {
	value       string
	fromIDEnv   bool
	pickDefault bool
}

// selectWorkspace applies the workspace selection precedence for a command:
// the --workspace flag value, then the KEI_WORKSPACE name, then the
// deprecated KEI_WORKSPACE_ID, then the workspace saved with
// kei workspaces use. When none of these are set, pickDefault is true —
// the caller should list workspaces and use the default (or first accessible).
func selectWorkspace(flagValue, baseURL string) (workspaceSelection, error) {
	if flagValue != "" {
		return workspaceSelection{value: flagValue}, nil
	}
	if name := os.Getenv("KEI_WORKSPACE"); name != "" {
		return workspaceSelection{value: name}, nil
	}
	if id := os.Getenv("KEI_WORKSPACE_ID"); id != "" {
		return workspaceSelection{value: id, fromIDEnv: true}, nil
	}
	saved, err := loadCurrentWorkspace(baseURL)
	if err != nil {
		return workspaceSelection{}, err
	}
	if saved != "" {
		return workspaceSelection{value: saved}, nil
	}
	return workspaceSelection{pickDefault: true}, nil
}

// deprecationNote is the one-line notice printed when a command falls back
// to the deprecated KEI_WORKSPACE_ID.
const deprecationNote = "KEI_WORKSPACE_ID is deprecated; set KEI_WORKSPACE to a workspace name or run kei workspaces use"

// resolveWorkspaceSelection resolves a selection to a workspace ID. The
// deprecated KEI_WORKSPACE_ID still accepts UUIDs; every other selection must
// be a name. When pickDefault is set, the default workspace (is_default) is
// used, or the first accessible workspace if none is marked default.
func resolveWorkspaceSelection(ctx context.Context, client *http.Client, baseURL, cliToken string, sel workspaceSelection) (string, error) {
	if sel.pickDefault {
		workspaces, err := listWorkspaces(ctx, client, baseURL, cliToken)
		if err != nil {
			return "", err
		}
		ws, ok := pickDefaultWorkspace(workspaces)
		if !ok {
			return "", fmt.Errorf("no workspaces found; use kei workspaces list or set KEI_WORKSPACE")
		}
		return ws.ID, nil
	}
	if sel.fromIDEnv {
		return resolveWorkspaceID(ctx, client, baseURL, cliToken, sel.value)
	}
	ws, err := resolveWorkspaceByName(ctx, client, baseURL, cliToken, sel.value)
	if err != nil {
		return "", err
	}
	return ws.ID, nil
}

func resolveScopedWorkspace(ctx context.Context, client *http.Client, baseURL, cliToken string, sel workspaceSelection) (string, error) {
	if sel.pickDefault || sel.value == "" {
		workspaces, err := listWorkspaces(ctx, client, baseURL, cliToken)
		if err != nil {
			return "", err
		}
		choices := make([]string, 0, len(workspaces))
		for _, ws := range workspaces {
			choices = append(choices, fmt.Sprintf("%s (%s)", ws.Name, ws.ID))
		}
		return "", fmt.Errorf("workspace is required; available workspaces: %s", strings.Join(choices, ", "))
	}
	ws, err := resolveWorkspaceRow(ctx, client, baseURL, cliToken, sel.value)
	if err != nil {
		return "", err
	}
	return ws.ID, nil
}

// resolveWorkspaceRow resolves a workspace NAME or ID against the org
// workspaces list and returns the full row, so commands can name the
// workspace in their messages. IDs match exactly; names match exactly and
// must be unique. Errors list the available workspaces as "name (id)".
func resolveWorkspaceRow(ctx context.Context, client *http.Client, baseURL, cliToken, value string) (workspaceInfo, error) {
	workspaces, err := listWorkspaces(ctx, client, baseURL, cliToken)
	if err != nil {
		return workspaceInfo{}, fmt.Errorf("resolve workspace: %w", err)
	}
	for _, ws := range workspaces {
		if ws.ID == value {
			return ws, nil
		}
	}
	choices := make([]string, 0, len(workspaces))
	for _, ws := range workspaces {
		choices = append(choices, fmt.Sprintf("%s (%s)", ws.Name, ws.ID))
	}
	var match *workspaceInfo
	for i := range workspaces {
		if workspaces[i].Name == value {
			if match != nil {
				return workspaceInfo{}, fmt.Errorf("multiple workspaces match name %q; available workspaces: %s", value, strings.Join(choices, ", "))
			}
			match = &workspaces[i]
		}
	}
	if match != nil {
		return *match, nil
	}
	return workspaceInfo{}, fmt.Errorf("workspace %q not found; available workspaces: %s", value, strings.Join(choices, ", "))
}

func resolveWorkspaceID(ctx context.Context, client *http.Client, baseURL, cliToken, workspace string) (string, error) {
	if _, err := uuid.Parse(workspace); err == nil {
		return workspace, nil
	}
	ws, err := resolveWorkspaceByName(ctx, client, baseURL, cliToken, workspace)
	if err != nil {
		return "", err
	}
	return ws.ID, nil
}

// resolveWorkspaceByName resolves a workspace NAME against the access-aware
// workspace list. UUID-shaped input is rejected: users select workspaces by
// name, and the deprecated KEI_WORKSPACE_ID is the only ID path.
func resolveWorkspaceByName(ctx context.Context, client *http.Client, baseURL, cliToken, name string) (workspaceInfo, error) {
	if _, err := uuid.Parse(name); err == nil {
		return workspaceInfo{}, fmt.Errorf("workspace %q looks like a UUID; use the workspace name instead (kei workspaces list)", name)
	}
	workspaces, err := listWorkspaces(ctx, client, baseURL, cliToken)
	if err != nil {
		return workspaceInfo{}, fmt.Errorf("resolve workspace: %w", err)
	}

	var matches []workspaceInfo
	for _, w := range workspaces {
		if w.Name == name {
			matches = append(matches, w)
		}
	}

	if len(matches) == 0 {
		if len(workspaces) == 0 {
			return workspaceInfo{}, fmt.Errorf("no workspaces found; use kei workspaces list to see available workspaces")
		}
		names := make([]string, len(workspaces))
		for i, w := range workspaces {
			names[i] = w.Name
		}
		return workspaceInfo{}, fmt.Errorf("workspace %q not found; available workspaces: %s", name, strings.Join(names, ", "))
	}

	if len(matches) > 1 {
		return workspaceInfo{}, fmt.Errorf("multiple workspaces match name %q; pick a unique name", name)
	}

	return matches[0], nil
}

// currentWorkspacesPath is the file that stores the current workspace name
// per server URL, so each login on this host remembers its own choice.
func currentWorkspacesPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "kei", "current-workspaces.json"), nil
}

func readCurrentWorkspaces() (map[string]string, error) {
	path, err := currentWorkspacesPath()
	if err != nil {
		return nil, err
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]string{}, nil
		}
		return nil, fmt.Errorf("read current workspaces: %w", err)
	}
	byServer := map[string]string{}
	if err := json.Unmarshal(contents, &byServer); err != nil {
		return nil, fmt.Errorf("read current workspaces: %w", err)
	}
	return byServer, nil
}

// saveCurrentWorkspace records name as the current workspace for the login on
// serverURL.
func saveCurrentWorkspace(serverURL, name string) error {
	base, err := normalizedKeiWebURL(serverURL)
	if err != nil {
		return err
	}
	byServer, err := readCurrentWorkspaces()
	if err != nil {
		return err
	}
	byServer[base] = name
	path, err := currentWorkspacesPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	contents, err := json.MarshalIndent(byServer, "", "  ")
	if err != nil {
		return fmt.Errorf("encode current workspaces: %w", err)
	}
	if err := os.WriteFile(path, append(contents, '\n'), 0o600); err != nil {
		return fmt.Errorf("write current workspaces: %w", err)
	}
	return nil
}

// loadCurrentWorkspace returns the workspace name saved as current for
// serverURL, or "" when none is saved.
func loadCurrentWorkspace(serverURL string) (string, error) {
	base, err := normalizedKeiWebURL(serverURL)
	if err != nil {
		return "", err
	}
	byServer, err := readCurrentWorkspaces()
	if err != nil {
		return "", err
	}
	return byServer[base], nil
}
