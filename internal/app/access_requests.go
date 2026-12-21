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
	"unicode"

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

// Lengths, in characters, at which quoted text is cut. The catalog allows
// 255 for a target, so a target is shown whole.
const (
	maxNameShown   = 100
	maxReasonShown = 200
	maxReasonList  = 60
)

// target is quoted: people who file a request may write any target.
func (r accessRequest) target() string {
	quoted, _ := quoteText(r.TargetType+":"+r.TargetID, len(r.TargetType)+1+len(r.TargetID))
	return quoted
}

// targetNote says when target does not show the target exactly.
func (r accessRequest) targetNote(workspaceID string) string {
	if exact := r.TargetType + ":" + r.TargetID; printable(exact) == exact {
		return ""
	}
	return " (some characters or spaces are not shown; exact text: kei access request get " + printable(r.ID) + " --workspace " + printable(workspaceID) + " --json)"
}

// printable keeps letters, digits, punctuation, symbols and single spaces, in
// any language. Everything else, such as control, format and invisible
// characters, becomes a space, and runs of spaces become one. A letter keeps
// at most three combining marks, so that text stays on its own line.
func printable(s string) string {
	var b strings.Builder
	marks := 0
	for _, r := range s {
		switch {
		case !unicode.IsPrint(r), unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector), r == '\u2800':
			r, marks = ' ', 0
		case unicode.IsMark(r):
			if marks++; marks > 3 {
				continue
			}
		default:
			marks = 0
		}
		b.WriteRune(r)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// quoteText makes text that someone else wrote recognizable as such: printable,
// in quotes, and at most max characters long. It reports whether it was cut.
func quoteText(s string, max int) (quoted string, cut bool) {
	text := []rune(printable(s))
	if len(text) > max {
		text, cut = text[:max], true
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(string(text)) + `"`, cut
}

func quoteName(s string) string {
	quoted, cut := quoteText(s, maxNameShown)
	if cut {
		quoted += "..."
	}
	return quoted
}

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
	fmt.Fprintf(s.stderr, "%s: %s\n", s.command, printable(err.Error()))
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
			name = ", email " + quoteName(user.Email)
			if user.DisplayName != "" {
				name += ", name " + quoteName(user.DisplayName)
			}
		}
	case "agent":
		var agent agentRead
		query := url.Values{"org_id": {s.orgID}, "workspace_id": {s.workspace.ID}}
		if _, payload, err := s.do(http.MethodGet, "/api/v1/agents/"+url.PathEscape(r.PrincipalID), query, nil); err == nil && json.Unmarshal(payload, &agent) == nil && agent.Name != "" {
			name = ", name " + quoteName(agent.Name)
		}
	}
	return printable(r.PrincipalType+" "+r.PrincipalID) + name
}

func (s *accessRequestSession) workspaceLabel() string {
	return quoteName(s.workspace.Name) + " (" + printable(s.workspace.ID) + ")"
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
	shortened := false
	for _, r := range requests {
		reason, cut := quoteText(r.Reason, maxReasonList)
		if cut {
			reason, shortened = reason+"...", true
		}
		until := r.RequestedExpireTime
		if r.ApprovedExpireTime != "" {
			until = r.ApprovedExpireTime
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", printable(r.ID), printable(r.Status), printable(r.PrincipalType+":"+r.PrincipalID), r.target(), printable(until), reason)
	}
	_ = tw.Flush()
	if shortened {
		fmt.Fprintln(stdout, "Long reasons are shortened. To see all of one, run kei access request get REQUEST_ID")
	}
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
	// The texts people wrote come first, so the facts stay together below them.
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	for _, row := range [][2]string{{"Requester's reason", request.Reason}, {"Denial reason", request.DenialReason}} {
		if row[1] != "" {
			quoted, _ := quoteText(row[1], len(row[1]))
			fmt.Fprintf(tw, "%s:\t%s\n", row[0], quoted)
		}
	}
	for _, row := range [][2]string{
		{"ID", printable(request.ID)},
		{"Status", printable(request.Status)},
		{"For", s.principal(request)},
		{"Target", request.target() + request.targetNote(s.workspace.ID)},
		{"Workspace", s.workspaceLabel()},
		{"Requested until", printable(request.RequestedExpireTime)},
		{"Requested by", printable(request.RequestedBy)},
		{"Created", printable(request.CreatedAt)},
		{"Decided by", printable(request.DecidedBy)},
		{"Decided", printable(request.DecidedAt)},
		{"Approved until", printable(request.ApprovedExpireTime)},
		{"Grant ID", printable(request.GrantID)},
	} {
		if row[1] != "" {
			fmt.Fprintf(tw, "%s:\t%s\n", row[0], row[1])
		}
	}
	_ = tw.Flush()
	return 0
}

// confirmDecision asks before a decision. The texts people wrote come first,
// quoted; what Kei knows comes last, one fact a line, right above the question.
func (s *accessRequestSession) confirmDecision(stdin io.Reader, yes bool, verb string, r accessRequest, denialReason, effect, who, until string) bool {
	var b strings.Builder
	fmt.Fprintf(&b, "%s access request %s? Pass --yes to confirm without prompting.\n", verb, printable(r.ID))
	reason, cut := quoteText(r.Reason, maxReasonShown)
	fmt.Fprintf(&b, "  Requester's reason: %s", reason)
	if cut {
		fmt.Fprintf(&b, " (shortened; all of it: kei access request get %s --workspace %s)", printable(r.ID), printable(s.workspace.ID))
	}
	if denialReason != "" {
		quoted, cut := quoteText(denialReason, maxReasonShown)
		fmt.Fprintf(&b, "\n  Your reason, saved with the request: %s", quoted)
		if cut {
			b.WriteString(" (shortened here, saved in full)")
		}
	}
	fmt.Fprintf(&b, "\n%s\n  Who:       %s\n  Target:    %s%s\n  Workspace: %s\n  Until:     %s", effect, who, r.target(), r.targetNote(s.workspace.ID), s.workspaceLabel(), printable(until))
	return confirmWrite(stdin, s.stderr, yes, b.String())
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
			fmt.Fprintf(stderr, "%s: --ttl ends later than requested (%s); an approval can only shorten the time\n", command, printable(until))
			return 2
		}
		until = shorter.Format(time.RFC3339)
		body["expire_time"] = until
	}
	who := s.principal(request)
	if !s.confirmDecision(stdin, *yes, "Approve", request, "", "Approving gives this access:", who, until) {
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
	fmt.Fprintf(stdout, "Approved access request %s: %s has access to %s in workspace %s until %s.\n", id, who, request.target(), s.workspaceLabel(), printable(until))
	if approved.GrantID != "" {
		fmt.Fprintf(stdout, "To end it earlier, run kei access grant revoke %s --workspace %s --yes\n", printable(approved.GrantID), printable(s.workspace.ID))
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
	if !s.confirmDecision(stdin, *yes, "Deny", request, *reason, "Denying means this access is not given:", who, request.RequestedExpireTime) {
		return 2
	}
	_, payload, err := s.decide(id, "deny", map[string]any{"reason": *reason})
	if err != nil {
		return s.fail(err)
	}
	if *jsonOutput {
		return writeIndentedJSON(stdout, stderr, command, payload)
	}
	fmt.Fprintf(stdout, "Denied access request %s: %s does not get access to %s in workspace %s.\n", id, who, request.target(), s.workspaceLabel())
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
