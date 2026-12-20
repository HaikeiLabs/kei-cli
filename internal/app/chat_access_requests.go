package app

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"text/tabwriter"
)

var usageChatAccessRequests = registerUsage(usageAreaWorkspaces, 155, "kei chat-access-requests list [--page-size N] [--page-token TOKEN] [--json] | decide ID --approve --group GROUP [--group GROUP ...] [--yes] [--json] | decide ID --deny [--reason TEXT] [--yes] [--json]", "list or decide chat access requests")

var chatAccessRequestsGroup = commandGroup{name: "chat-access-requests", commands: []groupCommand{{name: "list", summary: "List pending chat access requests"}, {name: "decide", summary: "Approve or deny a chat access request"}}}

type chatAccessRequest struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
	User      struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
		Email       string `json:"email"`
	} `json:"user"`
	Identity struct {
		Platform       string `json:"platform"`
		TenantID       string `json:"tenant_id"`
		PlatformUserID string `json:"platform_user_id"`
	} `json:"identity"`
	Origin struct {
		InstallationID   string  `json:"installation_id"`
		InstallationName string  `json:"installation_name"`
		WorkspaceID      string  `json:"workspace_id"`
		WorkspaceName    string  `json:"workspace_name"`
		AgentID          *string `json:"agent_id,omitempty"`
	} `json:"origin"`
}

func runChatAccessRequestsCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := chatAccessRequestsGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "list":
		return runChatAccessRequestsList(rest, stdout, stderr, client, store)
	case "decide":
		return runChatAccessRequestsDecide(rest, stdout, stderr, stdin, client, store)
	}
	panic("unexpected subcommand: " + sub)
}

func runChatAccessRequestsDecide(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("chat-access-requests", "decide", "Approve or deny a chat access request", stdout, stderr).WithArgs("ID")
	approve := lc.fs.Bool("approve", false, "approve the request")
	deny := lc.fs.Bool("deny", false, "deny the request")
	var groups repeatedStrings
	lc.fs.Var(&groups, "group", "group name or ID (repeatable; required for approval)")
	reason := lc.fs.String("reason", "", "reason for denial")
	yes := yesFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	if helpRequested(args) {
		lc.printUsage(lc.stdout)
		return 0
	}
	pos, err := parsePositionals(lc.fs, args, 1)
	if err != nil || len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		fmt.Fprintln(stderr, "chat-access-requests decide requires a request ID")
		return 2
	}
	if *approve == *deny || (*approve && (len(groups) == 0 || *reason != "")) || (*deny && len(groups) != 0) {
		fmt.Fprintln(stderr, "chat-access-requests decide: choose exactly one of --approve (with --group) or --deny (optionally with --reason)")
		return 2
	}
	session, ok := openAPISession("chat-access-requests decide", stderr, client, store)
	if !ok {
		return 1
	}
	body := struct {
		Decision     string   `json:"decision"`
		WorkspaceID  string   `json:"workspace_id,omitempty"`
		GroupIDs     []string `json:"group_ids,omitempty"`
		DenialReason string   `json:"denial_reason,omitempty"`
	}{}
	var assignment string
	if *deny {
		body.Decision = "deny"
		body.DenialReason = *reason
	} else {
		body.Decision = "approve"
		path := "/api/v1/organizations/" + url.PathEscape(session.orgID) + "/chat-identity-access-requests/" + url.PathEscape(pos[0]) + "/assignment-options"
		_, payload, err := session.do(http.MethodGet, path, nil, nil)
		if err != nil {
			fmt.Fprintf(stderr, "chat-access-requests decide: list assignment options: %s\n", terminalSafe(err.Error()))
			return 1
		}
		var options struct {
			Workspaces []struct {
				ID     string `json:"id"`
				Name   string `json:"name"`
				Groups []struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"groups"`
			} `json:"workspaces"`
		}
		if err := json.Unmarshal(payload, &options); err != nil {
			fmt.Fprintf(stderr, "chat-access-requests decide: decode assignment options: %v\n", err)
			return 1
		}
		var groupNames []string
		var workspaceName string
		for _, group := range groups {
			var matches []string
			var groupName, workspaceID string
			for _, ws := range options.Workspaces {
				for _, g := range ws.Groups {
					if group == g.ID || group == g.Name {
						matches = append(matches, g.ID)
						groupName = cmp.Or(g.Name, g.ID)
						workspaceID = ws.ID
						workspaceName = cmp.Or(ws.Name, ws.ID)
					}
				}
			}
			if len(matches) == 0 {
				fmt.Fprintf(stderr, "chat-access-requests decide: group %q was not found among the groups this request can be assigned to\n", group)
				return 1
			}
			if len(matches) > 1 {
				fmt.Fprintf(stderr, "chat-access-requests decide: %d groups are named %q; use the ID: %s\n", len(matches), group, terminalSafe(strings.Join(matches, ", ")))
				return 1
			}
			if body.WorkspaceID != "" && body.WorkspaceID != workspaceID {
				fmt.Fprintln(stderr, "chat-access-requests decide: groups must belong to the same workspace")
				return 1
			}
			body.WorkspaceID = workspaceID
			body.GroupIDs = append(body.GroupIDs, matches[0])
			groupNames = append(groupNames, groupName)
		}
		assignment = fmt.Sprintf(" and add the user to %s in %s", strings.Join(groupNames, ", "), workspaceName)
	}
	if !confirmWrite(stdin, stderr, *yes, terminalSafe(fmt.Sprintf("%s chat access request %s%s? Pass --yes to confirm without prompting.", strings.ToUpper(body.Decision[:1])+body.Decision[1:], pos[0], assignment))) {
		return 2
	}
	_, _, err = session.do(http.MethodPost, "/api/v1/chat-identity-access-requests/"+url.PathEscape(pos[0])+":decide", nil, body)
	if err != nil {
		fmt.Fprintf(stderr, "chat-access-requests decide: %s\n", terminalSafe(err.Error()))
		return 1
	}
	if *jsonOutput {
		if err := json.NewEncoder(stdout).Encode(struct {
			ID       string `json:"id"`
			Decision string `json:"decision"`
		}{pos[0], body.Decision}); err != nil {
			fmt.Fprintf(stderr, "chat-access-requests decide: encode output: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "Chat access request %s: %s.\n", pos[0], body.Decision)
	return 0
}

func runChatAccessRequestsList(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("chat-access-requests", "list", "List pending chat access requests", stdout, stderr)
	pageSize := lc.fs.Int("page-size", 50, "page size (1-100)")
	pageToken := lc.fs.String("page-token", "", "page token from a previous response")
	jsonOutput := jsonFlag(lc.fs)
	if helpRequested(args) {
		lc.printUsage(lc.stdout)
		return 0
	}
	if _, err := parsePositionals(lc.fs, args, 0); err != nil {
		fmt.Fprintln(stderr, "chat-access-requests list takes no positional arguments")
		return 2
	}
	if *pageSize < 1 || *pageSize > 100 {
		fmt.Fprintln(stderr, "chat-access-requests list: --page-size must be between 1 and 100")
		return 2
	}
	session, ok := openAPISession("chat-access-requests list", stderr, client, store)
	if !ok {
		return 1
	}
	query := url.Values{"page_size": {strconv.Itoa(*pageSize)}}
	if *pageToken != "" {
		query.Set("page_token", *pageToken)
	}
	_, payload, err := session.do(http.MethodGet, "/api/v1/organizations/"+url.PathEscape(session.orgID)+"/chat-identity-access-requests", query, nil)
	if err != nil {
		fmt.Fprintf(stderr, "chat-access-requests list: %s\n", terminalSafe(err.Error()))
		return 1
	}
	var page struct {
		Requests      []chatAccessRequest `json:"requests"`
		NextPageToken string              `json:"next_page_token,omitempty"`
	}
	if err := json.Unmarshal(payload, &page); err != nil {
		fmt.Fprintf(stderr, "chat-access-requests list: decode response: %v\n", err)
		return 1
	}
	if page.Requests == nil {
		page.Requests = []chatAccessRequest{}
	}
	if *jsonOutput {
		if err := json.NewEncoder(stdout).Encode(page); err != nil {
			fmt.Fprintf(stderr, "chat-access-requests list: encode output: %v\n", err)
			return 1
		}
		return 0
	}
	if len(page.Requests) == 0 {
		fmt.Fprintln(stdout, "No pending chat access requests.")
	} else {
		table := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(table, "ID\tUSER\tEMAIL\tPLATFORM\tWORKSPACE\tCREATED")
		for _, r := range page.Requests {
			fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\n", terminalSafe(r.ID), terminalSafe(r.User.DisplayName), terminalSafe(r.User.Email), terminalSafe(r.Identity.Platform), terminalSafe(r.Origin.WorkspaceName), terminalSafe(r.CreatedAt))
		}
		_ = table.Flush()
	}
	if page.NextPageToken != "" {
		fmt.Fprintf(stdout, "Next page token: %s\n", page.NextPageToken)
	}
	return 0
}
