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
	"text/tabwriter"
	"time"

	"github.com/google/uuid"
)

// accessRequest asks for time-bound access to a target. Approving it creates
// an access grant.
type accessRequest struct {
	ID                  string `json:"id"`
	PrincipalType       string `json:"principal_type"`
	PrincipalID         string `json:"principal_id"`
	TargetType          string `json:"target_type"`
	TargetID            string `json:"target_id"`
	Reason              string `json:"reason"`
	RequestedExpireTime string `json:"requested_expire_time"`
	Status              string `json:"status"`
	RequestedBy         string `json:"requested_by"`
	CreatedAt           string `json:"created_at"`
	DecidedBy           string `json:"decided_by"`
	DecidedAt           string `json:"decided_at"`
	DenialReason        string `json:"denial_reason"`
	ApprovedExpireTime  string `json:"approved_expire_time"`
	GrantID             string `json:"grant_id"`
}

func (r accessRequest) target() string { return r.TargetType + ":" + r.TargetID }

var accessRequestGroup = commandGroup{
	name: "access request",
	commands: []groupCommand{
		{name: "list", summary: "List access requests"},
		{name: "get", summary: "Show an access request"},
		{name: "approve", summary: "Approve an access request, which creates an access grant"},
		{name: "deny", summary: "Deny an access request"},
	},
}

// usageAccessRequest holds the kei help entries for kei access request.
var usageAccessRequest = []usageEntry{
	registerUsage(usageAreaPolicies, 70, "kei access request list [--workspace WORKSPACE] [--json]", "list requests for access"),
	registerUsage(usageAreaPolicies, 80, "kei access request get REQUEST_ID [--workspace WORKSPACE] [--json]", "show one access request"),
	registerUsage(usageAreaPolicies, 90, "kei access request approve REQUEST_ID [--ttl DURATION] [--workspace WORKSPACE] [--json] [--yes]", "approve an access request, which creates an access grant"),
	registerUsage(usageAreaPolicies, 100, "kei access request deny REQUEST_ID --reason TEXT [--workspace WORKSPACE] [--json] [--yes]", "deny an access request"),
}

func runAccessRequestCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := accessRequestGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "list":
		return runAccessRequestList(rest, stdout, stderr, client, store)
	case "get":
		return runAccessRequestGet(rest, stdout, stderr, client, store)
	case "approve":
		return runAccessRequestApprove(rest, stdout, stderr, stdin, client, store)
	case "deny":
		return runAccessRequestDeny(rest, stdout, stderr, stdin, client, store)
	default:
		panic("unexpected subcommand: " + sub)
	}
}

// accessRequestSession sends the requests of one workspace.
type accessRequestSession struct {
	*apiSession
	command   string
	workspace workspaceInfo
	stderr    io.Writer
}

func openAccessRequestSession(command, workspace string, stderr io.Writer, client *http.Client, store credentialStore) (*accessRequestSession, bool) {
	session, ok := openAPISession(command, stderr, client, store)
	if !ok {
		return nil, false
	}
	s := &accessRequestSession{apiSession: session, command: command, stderr: stderr}
	sel, err := selectWorkspace(workspace, session.baseURL)
	if err != nil {
		s.fail(err)
		return nil, false
	}
	if sel.fromIDEnv {
		fmt.Fprintln(stderr, deprecationNote)
	}
	// Without a selection this is the default workspace, as for access grants.
	id, err := resolveWorkspaceSelection(context.Background(), client, session.baseURL, session.token, sel)
	if err == nil {
		s.workspace, err = resolveWorkspaceRow(context.Background(), client, session.baseURL, session.token, id)
	}
	if err != nil {
		s.fail(err)
		return nil, false
	}
	return s, true
}

func (s *accessRequestSession) fail(err error) int {
	fmt.Fprintf(s.stderr, "%s: %s\n", s.command, terminalSafe(err.Error()))
	return 1
}

// path is the collection, or "/{id}" and "/{id}:verb" below it.
func (s *accessRequestSession) path(suffix string) string {
	return "/api/v1/organizations/" + url.PathEscape(s.orgID) + "/workspaces/" + url.PathEscape(s.workspace.ID) + "/access-requests" + suffix
}

func (s *accessRequestSession) get(id string) (accessRequest, []byte, error) {
	var request accessRequest
	_, payload, err := s.do(http.MethodGet, s.path("/"+id), nil, nil)
	if err != nil {
		return request, nil, err
	}
	if err := json.Unmarshal(payload, &request); err != nil {
		return request, nil, fmt.Errorf("decode response: %w", err)
	}
	return request, payload, nil
}

// principal names who the request is for. The request has only an ID, so the
// name is looked up; without it the ID alone is shown.
func (s *accessRequestSession) principal(r accessRequest) string {
	name := ""
	switch r.PrincipalType {
	case "user":
		var user identityUser
		if _, payload, err := s.do(http.MethodGet, "/api/v1/users/"+url.PathEscape(r.PrincipalID), nil, nil); err == nil && json.Unmarshal(payload, &user) == nil && user.Email != "" {
			name = strings.TrimSpace(user.DisplayName + " <" + user.Email + ">")
		}
	case "agent":
		var agent agentRead
		query := url.Values{"org_id": {s.orgID}, "workspace_id": {s.workspace.ID}}
		if _, payload, err := s.do(http.MethodGet, "/api/v1/agents/"+url.PathEscape(r.PrincipalID), query, nil); err == nil && json.Unmarshal(payload, &agent) == nil {
			name = agent.Name
		}
	}
	if name == "" {
		return terminalSafe(r.PrincipalType + " " + r.PrincipalID)
	}
	return terminalSafe(r.PrincipalType + " " + name + " (" + r.PrincipalID + ")")
}

func (s *accessRequestSession) workspaceLabel() string {
	return terminalSafe(s.workspace.Name + " (" + s.workspace.ID + ")")
}

// accessRequestID reads the single REQUEST_ID argument and the flags.
func accessRequestID(lc leafCommand, args []string) (id string, code int, ok bool) {
	if rc, ok := parseLeaf(lc, reorderInterspersedArgs(lc.fs, args)); !ok {
		return "", rc, false
	}
	if lc.fs.NArg() == 1 {
		if parsed, err := uuid.Parse(lc.fs.Arg(0)); err == nil {
			return parsed.String(), 0, true
		}
	}
	fmt.Fprintf(lc.stderr, "%s %s requires one request ID; see kei access request list\n", lc.group, lc.name)
	return "", 2, false
}

func runAccessRequestList(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	const command = "access request list"
	lc := newCommandFlags("access request", "list", "List a workspace's access requests, newest first", stdout, stderr)
	workspace := workspaceFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	if rc, ok := parseLeaf(lc, args); !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintf(stderr, "%s takes no positional arguments\n", command)
		return 2
	}
	s, ok := openAccessRequestSession(command, *workspace, stderr, client, store)
	if !ok {
		return 1
	}
	_, payload, err := s.do(http.MethodGet, s.path(""), nil, nil)
	if err != nil {
		return s.fail(err)
	}
	requests := []accessRequest{}
	if err := json.Unmarshal(payload, &requests); err != nil {
		return s.fail(fmt.Errorf("decode response: %w", err))
	}
	if *jsonOutput {
		if len(requests) == 0 {
			payload = []byte("[]")
		}
		return writeIndentedJSON(stdout, stderr, command, payload)
	}
	if len(requests) == 0 {
		fmt.Fprintln(stdout, "No access requests found.")
		return 0
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATUS\tPRINCIPAL\tTARGET\tUNTIL\tREASON")
	for _, r := range requests {
		until := r.RequestedExpireTime
		if r.ApprovedExpireTime != "" {
			until = r.ApprovedExpireTime
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", terminalSafe(r.ID), terminalSafe(r.Status), terminalSafe(r.PrincipalType+":"+r.PrincipalID), terminalSafe(r.target()), terminalSafe(until), terminalSafe(r.Reason))
	}
	_ = tw.Flush()
	return 0
}

func runAccessRequestGet(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	const command = "access request get"
	lc := newCommandFlags("access request", "get", "Show an access request", stdout, stderr).WithArgs("REQUEST_ID")
	workspace := workspaceFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	id, code, ok := accessRequestID(lc, args)
	if !ok {
		return code
	}
	s, ok := openAccessRequestSession(command, *workspace, stderr, client, store)
	if !ok {
		return 1
	}
	request, payload, err := s.get(id)
	if err != nil {
		return s.fail(err)
	}
	if *jsonOutput {
		return writeIndentedJSON(stdout, stderr, command, payload)
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	for _, row := range [][2]string{
		{"ID", request.ID},
		{"Status", request.Status},
		{"For", s.principal(request)},
		{"Target", request.target()},
		{"Workspace", s.workspaceLabel()},
		{"Reason", request.Reason},
		{"Requested until", request.RequestedExpireTime},
		{"Requested by", request.RequestedBy},
		{"Created", request.CreatedAt},
		{"Decided by", request.DecidedBy},
		{"Decided", request.DecidedAt},
		{"Denial reason", request.DenialReason},
		{"Approved until", request.ApprovedExpireTime},
		{"Grant ID", request.GrantID},
	} {
		if row[1] != "" {
			fmt.Fprintf(tw, "%s:\t%s\n", row[0], terminalSafe(row[1]))
		}
	}
	_ = tw.Flush()
	return 0
}

func runAccessRequestApprove(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	const command = "access request approve"
	lc := newCommandFlags("access request", "approve", "Approve an access request, which creates an access grant", stdout, stderr).WithArgs("REQUEST_ID")
	workspace := workspaceFlag(lc.fs)
	ttl := lc.fs.Duration("ttl", 0, "end the access this long from now, e.g. 4h; never later than requested (default: as requested)")
	yes := yesFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	id, code, ok := accessRequestID(lc, args)
	if !ok {
		return code
	}
	ttlGiven := false
	lc.fs.Visit(func(f *flag.Flag) { ttlGiven = ttlGiven || f.Name == "ttl" })
	if ttlGiven && *ttl <= 0 {
		fmt.Fprintf(stderr, "%s: --ttl must be longer than 0\n", command)
		return 2
	}
	s, request, code := openPendingAccessRequest(command, id, *workspace, stderr, client, store)
	if s == nil {
		return code
	}
	until, body := request.RequestedExpireTime, map[string]any{}
	if *ttl > 0 {
		requested, err := time.Parse(time.RFC3339, request.RequestedExpireTime)
		if err != nil {
			return s.fail(fmt.Errorf("decode response: %w", err))
		}
		shorter := time.Now().UTC().Add(*ttl)
		if shorter.After(requested) {
			fmt.Fprintf(stderr, "%s: --ttl ends later than requested (%s); an approval can only shorten the time\n", command, terminalSafe(until))
			return 2
		}
		until = shorter.Format(time.RFC3339)
		body["expire_time"] = until
	}
	who := s.principal(request)
	if !confirmWrite(stdin, stderr, *yes, fmt.Sprintf("Approve access request %s? This gives %s access to %s in workspace %s until %s. Reason given: %s. Pass --yes to confirm without prompting.", id, who, terminalSafe(request.target()), s.workspaceLabel(), terminalSafe(until), terminalSafe(request.Reason))) {
		return 2
	}
	approved, payload, err := s.decide(id, "approve", body)
	if err != nil {
		return s.fail(err)
	}
	if *jsonOutput {
		return writeIndentedJSON(stdout, stderr, command, payload)
	}
	if approved.ApprovedExpireTime != "" {
		until = approved.ApprovedExpireTime
	}
	fmt.Fprintf(stdout, "Approved access request %s: %s has access to %s in workspace %s until %s.\n", id, who, terminalSafe(request.target()), s.workspaceLabel(), terminalSafe(until))
	if approved.GrantID != "" {
		fmt.Fprintf(stdout, "To end it earlier, run kei access grant revoke %s --workspace %s --yes\n", terminalSafe(approved.GrantID), terminalSafe(s.workspace.ID))
	}
	return 0
}

func runAccessRequestDeny(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	const command = "access request deny"
	lc := newCommandFlags("access request", "deny", "Deny an access request", stdout, stderr).WithArgs("REQUEST_ID")
	workspace := workspaceFlag(lc.fs)
	reason := lc.fs.String("reason", "", "why the request is denied; saved with the request (required)")
	yes := yesFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	id, code, ok := accessRequestID(lc, args)
	if !ok {
		return code
	}
	if strings.TrimSpace(*reason) == "" {
		fmt.Fprintf(stderr, "%s requires --reason\n", command)
		return 2
	}
	s, request, code := openPendingAccessRequest(command, id, *workspace, stderr, client, store)
	if s == nil {
		return code
	}
	who := s.principal(request)
	if !confirmWrite(stdin, stderr, *yes, fmt.Sprintf("Deny access request %s? %s does not get the requested access to %s in workspace %s. Reason given: %s. Your reason, saved with the request: %s. Pass --yes to confirm without prompting.", id, who, terminalSafe(request.target()), s.workspaceLabel(), terminalSafe(request.Reason), terminalSafe(*reason))) {
		return 2
	}
	_, payload, err := s.decide(id, "deny", map[string]any{"reason": *reason})
	if err != nil {
		return s.fail(err)
	}
	if *jsonOutput {
		return writeIndentedJSON(stdout, stderr, command, payload)
	}
	fmt.Fprintf(stdout, "Denied access request %s: %s does not get access to %s in workspace %s.\n", id, who, terminalSafe(request.target()), s.workspaceLabel())
	return 0
}

// openPendingAccessRequest reads a request that can still be decided. A nil
// session means the exit code is to be returned.
func openPendingAccessRequest(command, id, workspace string, stderr io.Writer, client *http.Client, store credentialStore) (*accessRequestSession, accessRequest, int) {
	s, ok := openAccessRequestSession(command, workspace, stderr, client, store)
	if !ok {
		return nil, accessRequest{}, 1
	}
	request, _, err := s.get(id)
	if err == nil && request.Status != "pending" {
		err = fmt.Errorf("access request %s is already %s", id, request.Status)
	}
	if err != nil {
		return nil, accessRequest{}, s.fail(err)
	}
	return s, request, 0
}

func (s *accessRequestSession) decide(id, verb string, body map[string]any) (accessRequest, []byte, error) {
	var decided accessRequest
	_, payload, err := s.do(http.MethodPost, s.path("/"+id+":"+verb), nil, body)
	if err != nil {
		return decided, nil, err
	}
	if err := json.Unmarshal(payload, &decided); err != nil {
		return decided, nil, fmt.Errorf("the decision was saved, but the response is invalid: %w", err)
	}
	return decided, payload, nil
}
