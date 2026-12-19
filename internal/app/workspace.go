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
		{name: "create", summary: "Create a new workspace"},
		{name: "members", summary: "List or add workspace members"},
	},
}

// usageWorkspaces is the kei help entry for kei workspaces.
var usageWorkspaces = registerUsage(usageAreaWorkspaces, 10, "kei workspaces list [--json] | create --name NAME [--json] [--yes]", "list or create workspaces")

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
	case "members":
		return runWorkspaceMembersCommand(rest, stdout, stderr, stdin, client, store)
	default:
		panic("unexpected subcommand: " + sub)
	}
}

// runWorkspaceUseCommand saves the named workspace as the current one for the
// login on this host, so later commands can omit --workspace.
func runWorkspaceUseCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("workspaces", "use", "Set the current workspace", stdout, stderr).WithArgs("NAME")
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 1 {
		fmt.Fprintln(stderr, "workspaces use requires one workspace NAME")
		return 2
	}
	name := lc.fs.Arg(0)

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
	workspace, err := resolveWorkspaceByName(context.Background(), client, baseURL, cliToken, name)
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
	// A blank argument would resolve to nothing useful; refuse it before any
	// request leaves the CLI.
	if strings.TrimSpace(pos[0]) == "" {
		fmt.Fprintln(stderr, "workspaces members list requires a non-blank workspace name or ID")
		return 2
	}
	session, ok := openAPISession("workspaces members list", stderr, client, store)
	if !ok {
		return 1
	}
	ws, err := resolveWorkspaceArg(session, pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "workspaces members list: %v\n", err)
		return 1
	}
	_, payload, err := session.do(http.MethodGet, "/api/v1/organizations/"+url.PathEscape(session.orgID)+"/workspaces/"+url.PathEscape(ws.ID)+"/members", nil, nil)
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

// runWorkspaceMembersAdd adds a user to a workspace. USER is a user ID, or
// an email resolved through the users list. The workspace role defaults to
// member; the catalog enforces org membership and seat capacity.
func runWorkspaceMembersAdd(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("workspaces", "members add", "Add a user to a workspace", stdout, stderr).WithArgs("WORKSPACE USER")
	role := lc.fs.String("role", "member", "workspace role: member or admin")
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
	if strings.TrimSpace(pos[0]) == "" {
		fmt.Fprintln(stderr, "workspaces members add requires a non-blank workspace name or ID")
		return 2
	}
	if strings.TrimSpace(pos[1]) == "" {
		fmt.Fprintln(stderr, "workspaces members add requires a non-blank user ID or email")
		return 2
	}
	if *role != "member" && *role != "admin" {
		fmt.Fprintln(stderr, "workspaces members add: --role must be member or admin")
		return 2
	}
	session, ok := openAPISession("workspaces members add", stderr, client, store)
	if !ok {
		return 1
	}
	ws, err := resolveWorkspaceArg(session, pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "workspaces members add: %v\n", err)
		return 1
	}
	userID, err := resolveMemberUser(session, pos[1])
	if err != nil {
		fmt.Fprintf(stderr, "workspaces members add: %v\n", err)
		return 1
	}
	if !confirmWrite(stdin, stderr, *yes, fmt.Sprintf("Add %s to workspace %s (%s) with role %s? Pass --yes to confirm without prompting.", pos[1], ws.Name, ws.ID, *role)) {
		return 2
	}
	if _, _, err := session.do(http.MethodPost, "/api/v1/organizations/"+url.PathEscape(session.orgID)+"/workspaces/"+url.PathEscape(ws.ID)+"/members", nil, map[string]string{"user_id": userID, "role": *role}); err != nil {
		fmt.Fprintf(stderr, "workspaces members add: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Added %s to workspace %s (role %s).\n", pos[1], ws.Name, *role)
	return 0
}

// resolveMemberUser resolves the USER argument of members add: a user ID is
// sent as-is; anything else is an email matched case-insensitively against
// the users list (paginated). An email matching no user or several users is
// an error, so the CLI never guesses.
func resolveMemberUser(session *apiSession, user string) (string, error) {
	if _, err := uuid.Parse(user); err == nil {
		return user, nil
	}
	email := strings.TrimSpace(user)
	var matches []string
	pageToken := ""
	for {
		query := url.Values{"page_size": {"200"}}
		if pageToken != "" {
			query.Set("page_token", pageToken)
		}
		_, payload, err := session.do(http.MethodGet, "/api/v1/users", query, nil)
		if err != nil {
			return "", fmt.Errorf("resolve user %q: %v", email, err)
		}
		var page struct {
			Users         []identityUser `json:"users"`
			NextPageToken string         `json:"next_page_token"`
		}
		if err := json.Unmarshal(payload, &page); err != nil {
			return "", fmt.Errorf("resolve user %q: decode response: %v", email, err)
		}
		for _, u := range page.Users {
			if strings.EqualFold(u.Email, email) {
				matches = append(matches, u.userID())
			}
		}
		if page.NextPageToken == "" {
			break
		}
		pageToken = page.NextPageToken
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
