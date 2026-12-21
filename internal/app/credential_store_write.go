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

// A workspace can have a credential store of its own, which overrides the
// organization's (ADR-036). The organization's store is the one on the default
// workspace, so writing that workspace's store would change it for every
// workspace without its own; these commands refuse it.

// workspaceCredentialStore is the store in effect for a workspace. WorkspaceID
// names the workspace it belongs to: another one when the workspace has none
// of its own.
type workspaceCredentialStore struct {
	WorkspaceID      string `json:"workspace_id"`
	SecretBackend    string `json:"secret_backend"`
	SecretNamePrefix string `json:"secret_name_prefix"`
}

// workspaceStoreOutput is the --json output of a workspace write. It leaves
// out backend_config, as credential-store get does.
type workspaceStoreOutput struct {
	WorkspaceID string `json:"workspace_id"`
	Workspace   string `json:"workspace"`
	credentialStoreSummary
}

func (s workspaceCredentialStore) String() string {
	return fmt.Sprintf("%s, secret names start with %s", terminalSafe(s.SecretBackend), terminalSafe(s.SecretNamePrefix))
}

// blankWorkspace reports a --workspace that was given without a value, as an
// unset shell variable does. Treating it as absent would write the
// organization's store instead.
func blankWorkspace(fs *flag.FlagSet, command, value string, stderr io.Writer) bool {
	given := false
	fs.Visit(func(f *flag.Flag) { given = given || f.Name == "workspace" })
	if !given || strings.TrimSpace(value) != "" {
		return false
	}
	fmt.Fprintf(stderr, "%s: --workspace needs a workspace name or ID\n", command)
	return true
}

// openWorkspaceStore resolves the workspace and reads the store in effect for
// it; nil means the API found none, which is also its answer for a disabled
// store of the workspace.
func openWorkspaceStore(command, workspace string, stderr io.Writer, client *http.Client, store credentialStore) (*orgSession, workspaceInfo, *workspaceCredentialStore, bool) {
	fail := func(err error) (*orgSession, workspaceInfo, *workspaceCredentialStore, bool) {
		fmt.Fprintf(stderr, "%s: %s\n", command, terminalSafe(err.Error()))
		return nil, workspaceInfo{}, nil, false
	}
	session, ok := openOrgSession(command, workspaceSelection{}, stderr, client, store)
	if !ok {
		return nil, workspaceInfo{}, nil, false
	}
	ws, err := resolveWorkspaceRow(context.Background(), client, session.baseURL, session.token, workspace)
	if err != nil {
		return fail(err)
	}
	ws.Name = terminalSafe(ws.Name)
	if ws.IsDefault {
		return fail(fmt.Errorf("%s is the default workspace, so its store is the organization's store, which every workspace without its own uses; to change it, run kei credential-store put without --workspace", ws.Name))
	}
	session.workspaceID = ws.ID
	status, payload, err := session.do(http.MethodGet, credentialStorePath(session), nil, nil)
	if status == http.StatusNotFound {
		return session, ws, nil, true
	}
	if err != nil {
		return fail(fmt.Errorf("read the current store: %w", err))
	}
	var current workspaceCredentialStore
	if err := json.Unmarshal(payload, &current); err != nil {
		return fail(fmt.Errorf("read the current store: invalid response: %w", err))
	}
	return session, ws, &current, true
}

func putWorkspaceCredentialStore(workspace string, req patchCredentialStoreRequest, yes, jsonOutput bool, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	const command = "credential-store put"
	session, ws, current, ok := openWorkspaceStore(command, workspace, stderr, client, store)
	if !ok {
		return 1
	}
	next := workspaceCredentialStore{SecretBackend: *req.SecretBackend, SecretNamePrefix: *req.SecretNamePrefix}
	var action string
	switch {
	case current == nil || current.WorkspaceID == "":
		action = fmt.Sprintf("Set the credential store of workspace %s (%s) to %s, and make it active?", ws.Name, ws.ID, next)
	case current.WorkspaceID == ws.ID:
		action = fmt.Sprintf("Replace the credential store of workspace %s (%s)? Now: %s. New: %s.", ws.Name, ws.ID, current, next)
	default:
		action = fmt.Sprintf("Give workspace %s (%s) its own credential store (%s)? It stops using the organization's store, and secrets stored there are not moved.", ws.Name, ws.ID, next)
	}
	if !confirmWrite(stdin, stderr, yes, action+" Pass --yes to confirm without prompting.") {
		return 2
	}
	// The workspace route replaces the whole store and makes it active unless
	// told otherwise, so the request names every field.
	active := "active"
	req.Status = &active
	req.UpdateMask.Paths = append(req.UpdateMask.Paths, "status")
	_, payload, err := session.do(http.MethodPatch, credentialStorePath(session), url.Values{"allow_missing": {"true"}}, req)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", command, terminalSafe(err.Error()))
		return 1
	}
	if !jsonOutput {
		fmt.Fprintf(stdout, "Workspace %s (%s) now uses its own credential store: %s.\n", ws.Name, ws.ID, next)
		return 0
	}
	out := workspaceStoreOutput{WorkspaceID: ws.ID, Workspace: ws.Name}
	if err := json.Unmarshal(payload, &out.credentialStoreSummary); err != nil {
		fmt.Fprintf(stderr, "%s: the store was saved, but the response is invalid: %v\n", command, err)
		return 1
	}
	return writeStoreJSON(command, out, stdout, stderr)
}

func runCredentialStoreDelete(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	const command = "credential-store delete"
	lc := newCommandFlags("credential-store", "delete", "Delete a workspace's own credential store", stdout, stderr)
	workspace := workspaceFlag(lc.fs)
	yes := yesFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "credential-store delete takes no positional arguments")
		return 2
	}
	if blankWorkspace(lc.fs, command, *workspace, stderr) || !requireFlags(lc.fs, stderr, "workspace") {
		return 2
	}
	session, ws, current, ok := openWorkspaceStore(command, *workspace, stderr, client, store)
	if !ok {
		return 1
	}
	noStore := func() int {
		fmt.Fprintf(stderr, "%s: workspace %s (%s) has no credential store of its own\n", command, ws.Name, ws.ID)
		return 1
	}
	details := ""
	if current != nil && current.WorkspaceID != "" {
		if current.WorkspaceID != ws.ID {
			return noStore()
		}
		details = " (" + current.String() + ")"
	}
	if !confirmWrite(stdin, stderr, *yes, fmt.Sprintf("Delete the credential store of workspace %s (%s)%s? The workspace then uses the organization's store, if there is one. Secrets in the backend are not deleted. Pass --yes to confirm without prompting.", ws.Name, ws.ID, details)) {
		return 2
	}
	status, _, err := session.do(http.MethodDelete, credentialStorePath(session), nil, nil)
	switch {
	case status == http.StatusNotFound:
		return noStore()
	case status == http.StatusInternalServerError:
		// The API refuses to delete a store that credentials refer to, and
		// answers that with a plain 500.
		fmt.Fprintf(stderr, "%s: %s; this is also the answer when the store still holds credentials\n", command, terminalSafe(err.Error()))
		return 1
	case err != nil:
		fmt.Fprintf(stderr, "%s: %s\n", command, terminalSafe(err.Error()))
		return 1
	}
	if *jsonOutput {
		return writeStoreJSON(command, map[string]string{"workspace_id": ws.ID, "workspace": ws.Name, "status": "deleted"}, stdout, stderr)
	}
	fmt.Fprintf(stdout, "Deleted the credential store of workspace %s (%s).\n", ws.Name, ws.ID)
	return 0
}

func writeStoreJSON(command string, value any, stdout, stderr io.Writer) int {
	if err := json.NewEncoder(stdout).Encode(value); err != nil {
		fmt.Fprintf(stderr, "%s: encode output: %v\n", command, err)
		return 1
	}
	return 0
}
