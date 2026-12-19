package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"text/tabwriter"
)

// usageInvitations is the kei help entry for kei invitations.
var usageInvitations = registerUsage(usageAreaWorkspaces, 150, "kei invitations list [--json] | revoke EMAIL|INVITATION_ID [--yes] [--json]", "list org invitations or revoke a pending one")

var invitationsGroup = commandGroup{
	name: "invitations",
	commands: []groupCommand{
		{name: "list", summary: "List the organization's invitations"},
		{name: "revoke", summary: "Revoke a pending invitation by email or invitation ID"},
	},
}

func runInvitationsCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := invitationsGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "list":
		return runInvitationsList(rest, stdout, stderr, client, store)
	case "revoke":
		return runInvitationsRevoke(rest, stdout, stderr, stdin, client, store)
	default:
		// dispatch already validated the subcommand, so this is unreachable.
		panic("unexpected subcommand: " + sub)
	}
}

// invitationView carries the fields of GET /api/v1/invitations the CLI
// prints. The API response also carries the invitation token — the secret
// capability to accept the invite — and this struct deliberately has no
// field for it, so a decoded row cannot leak the token into any output
// (HAI-1454).
type invitationView struct {
	ID          string  `json:"id"`
	Email       string  `json:"email"`
	Role        string  `json:"role"`
	Status      string  `json:"status"`
	WorkspaceID *string `json:"workspace_id,omitempty"`
	CreatedAt   string  `json:"created_at,omitempty"`
	ExpiresAt   string  `json:"expires_at,omitempty"`
}

// invitationWithToken decodes the same response for `invitations revoke`,
// which must send the token in the DELETE URL. The token stays in memory:
// every message the revoke path writes goes through redactInvitationTokens
// first, because transport and gateway errors can embed the request URL.
type invitationWithToken struct {
	invitationView
	Token string `json:"token"`
}

// redactInvitationTokens removes every known invitation token from a message
// before it is printed. Whoever holds a token can join the org, so even an
// HTTP client error quoting the DELETE URL must not surface it.
func redactInvitationTokens(message string, tokens []string) string {
	for _, token := range tokens {
		if token == "" {
			continue
		}
		message = strings.ReplaceAll(message, token, "<redacted>")
		// Errors quote the request URL, whose path carries the escaped form
		// of the token, not the raw one.
		if escaped := url.PathEscape(token); escaped != token {
			message = strings.ReplaceAll(message, escaped, "<redacted>")
		}
	}
	return message
}

func runInvitationsList(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("invitations", "list", "List the organization's invitations", stdout, stderr)
	jsonOutput := jsonFlag(lc.fs)
	if helpRequested(args) {
		lc.printUsage(lc.stdout)
		return 0
	}
	if _, err := parsePositionals(lc.fs, args, 0); err != nil {
		fmt.Fprintln(stderr, "invitations list takes no positional arguments")
		return 2
	}
	session, ok := openAPISession("invitations list", stderr, client, store)
	if !ok {
		return 1
	}
	_, payload, err := session.do(http.MethodGet, "/api/v1/invitations", url.Values{"org_id": {session.orgID}}, nil)
	if err != nil {
		fmt.Fprintf(stderr, "invitations list: %v\n", err)
		return 1
	}
	var invitations []invitationView
	if err := json.Unmarshal(payload, &invitations); err != nil {
		fmt.Fprintf(stderr, "invitations list: decode response: %v\n", err)
		return 1
	}
	if *jsonOutput {
		if invitations == nil {
			invitations = []invitationView{}
		}
		if err := json.NewEncoder(stdout).Encode(invitations); err != nil {
			fmt.Fprintf(stderr, "invitations list: encode output: %v\n", err)
			return 1
		}
		return 0
	}
	if len(invitations) == 0 {
		fmt.Fprintln(stdout, "No invitations.")
		return 0
	}
	table := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "ID\tEMAIL\tROLE\tWORKSPACE\tSTATUS\tCREATED\tEXPIRES")
	for _, inv := range invitations {
		workspace := ""
		if inv.WorkspaceID != nil {
			workspace = *inv.WorkspaceID
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", inv.ID, inv.Email, inv.Role, workspace, inv.Status, inv.CreatedAt, inv.ExpiresAt)
	}
	_ = table.Flush()
	return 0
}

func runInvitationsRevoke(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("invitations", "revoke", "Revoke a pending invitation", stdout, stderr).WithArgs("EMAIL|INVITATION_ID")
	yes := yesFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	if helpRequested(args) {
		lc.printUsage(lc.stdout)
		return 0
	}
	pos, err := parsePositionals(lc.fs, args, 1)
	if err != nil {
		fmt.Fprintln(stderr, "invitations revoke requires the invitee email or an invitation ID")
		return 2
	}
	// A blank argument would match a pending row with an empty id or email
	// below; refuse it before any request leaves the CLI.
	if strings.TrimSpace(pos[0]) == "" {
		fmt.Fprintln(stderr, "invitations revoke requires a non-blank email or invitation ID")
		return 2
	}
	session, ok := openAPISession("invitations revoke", stderr, client, store)
	if !ok {
		return 1
	}
	_, payload, err := session.do(http.MethodGet, "/api/v1/invitations", url.Values{"org_id": {session.orgID}}, nil)
	if err != nil {
		fmt.Fprintf(stderr, "invitations revoke: list invitations: %v\n", err)
		return 1
	}
	var invitations []invitationWithToken
	if err := json.Unmarshal(payload, &invitations); err != nil {
		fmt.Fprintf(stderr, "invitations revoke: decode response: %v\n", err)
		return 1
	}
	tokens := make([]string, 0, len(invitations))
	for _, inv := range invitations {
		tokens = append(tokens, inv.Token)
	}
	// sayf redacts every known invitation token before the message reaches
	// stderr: errors from the DELETE can quote the request URL, and the URL
	// contains the token.
	sayf := func(format string, a ...any) {
		fmt.Fprint(stderr, redactInvitationTokens(fmt.Sprintf("invitations revoke: "+format+"\n", a...), tokens))
	}
	matches, noIDs := matchPendingInvitations(invitations, pos[0])
	switch {
	case len(matches) == 0:
		sayf("no pending invitation for %q", pos[0])
		return 1
	case len(matches) > 1 && noIDs:
		sayf("%d pending invitations match %q and the API returned no invitation IDs to tell them apart; revoke one from the console instead", len(matches), pos[0])
		return 1
	case len(matches) > 1:
		sayf("%d pending invitations match %q; rerun with the invitation ID", len(matches), pos[0])
		for _, i := range matches {
			row := invitations[i]
			fmt.Fprintf(stderr, "  id %s  email %s  role %s  status %s  expires %s\n", row.ID, row.Email, row.Role, row.Status, row.ExpiresAt)
		}
		return 1
	}
	inv := invitations[matches[0]]
	if !confirmWrite(stdin, stderr, *yes, fmt.Sprintf("Revoke the pending invitation for %s (role %s)? Pass --yes to confirm without prompting.", inv.Email, inv.Role)) {
		return 2
	}
	_, payload, err = session.do(http.MethodDelete, "/api/v1/invitations/"+url.PathEscape(inv.Token), nil, nil)
	if err != nil {
		sayf("%v", err)
		return 1
	}
	status := "deleted"
	var deleted struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(payload, &deleted) == nil && deleted.Status != "" {
		status = deleted.Status
	}
	if *jsonOutput {
		out := struct {
			ID     string `json:"id,omitempty"`
			Email  string `json:"email,omitempty"`
			Status string `json:"status"`
		}{ID: inv.ID, Email: inv.Email, Status: status}
		if err := json.NewEncoder(stdout).Encode(out); err != nil {
			sayf("encode output: %v", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "Revoked the pending invitation for %s.\n", inv.Email)
	return 0
}

// matchPendingInvitations resolves the revoke target: the pending
// invitations whose email matches the argument case-insensitively, or whose
// non-secret invitation ID matches it. noIDs reports that several rows
// matched but the API returned no (distinct) invitation IDs to disambiguate
// by, so the CLI must stop instead of guessing.
func matchPendingInvitations(invitations []invitationWithToken, arg string) (matches []int, noIDs bool) {
	for i, inv := range invitations {
		if inv.Status != "pending" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(inv.Email), strings.TrimSpace(arg)) || (inv.ID != "" && strings.EqualFold(inv.ID, arg)) {
			matches = append(matches, i)
		}
	}
	if len(matches) <= 1 {
		return matches, false
	}
	ids := make(map[string]bool, len(matches))
	for _, i := range matches {
		if invitations[i].ID == "" {
			return matches, true
		}
		ids[strings.ToLower(invitations[i].ID)] = true
	}
	if len(ids) < len(matches) {
		return matches, true
	}
	return matches, false
}
