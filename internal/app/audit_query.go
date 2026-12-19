package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

// auditQueryRecord is the part of an audit:query record the table shows.
// --json prints the server's response as it came, so fields not listed here
// are not lost.
type auditQueryRecord struct {
	SpanID           string   `json:"span_id"`
	InvokedAt        string   `json:"invoked_at"`
	InvokingSubject  string   `json:"invoking_subject"`
	ToolName         string   `json:"tool_name"`
	Decision         string   `json:"decision"`
	ResourcesTouched []string `json:"resources_touched"`
	Framework        string   `json:"framework"`
	User             *struct {
		ID          string  `json:"id"`
		Email       string  `json:"email"`
		DisplayName *string `json:"display_name"`
	} `json:"user"`
	Agent *struct {
		ID          string  `json:"id"`
		DisplayName *string `json:"display_name"`
	} `json:"agent"`
}

type auditQueryResponse struct {
	Records []auditQueryRecord `json:"records"`
	HasMore bool               `json:"has_more"`
}

// runAuditQueryCommand searches the tool-call audit records of one workspace
// through the catalog's GET /api/v1/audit:query, as the console's Audit page
// does. The console's CLI bearer adds the organization from the token; the
// workspace is always sent, so the query is never scoped by a guess.
// usageAuditQuery is the kei help entry for kei audit query.
var usageAuditQuery = registerUsage(usageAreaAudit, 10, "kei audit query [--workspace WORKSPACE] [--decision allow|deny] [--from TIME] [--to TIME] [--resource R] [--user USER] [--group G] [--agent AGENT] [--origin interactive|automation] [--limit N] [--offset N] [--json]", "query audit records")

func runAuditQueryCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("audit", "query", "Search audit records for a workspace", stdout, stderr)
	workspace := workspaceFlagHelp(lc.fs, "workspace name or ID (default: the current or default workspace)")
	decision := lc.fs.String("decision", "", "only records with this decision: allow or deny")
	from := lc.fs.String("from", "", "only records at or after this RFC 3339 time")
	to := lc.fs.String("to", "", "only records at or before this RFC 3339 time")
	resource := lc.fs.String("resource", "", "only records that touched this resource")
	user := lc.fs.String("user", "", "only records attributed to this user (ID or email)")
	group := lc.fs.String("group", "", "only records whose subject was in this group")
	agent := lc.fs.String("agent", "", "only records from this agent (name or ID)")
	origin := lc.fs.String("origin", "", "only records from this caller origin: interactive or automation")
	limit := lc.fs.Int("limit", 50, "maximum records to return (the server caps it at 500)")
	offset := lc.fs.Int("offset", 0, "records to skip, for the next page")
	asJSON := jsonFlag(lc.fs)
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "audit query takes no positional arguments")
		return 2
	}
	if err := validateAuditQueryFlags(*decision, *from, *to, *origin, *limit, *offset); err != nil {
		fmt.Fprintf(stderr, "audit query: %v\n", err)
		return 2
	}

	session, ok := openAPISession("audit query", stderr, client, store)
	if !ok {
		return 1
	}
	workspaceID, err := resolveAuditWorkspace(session, *workspace, true)
	if err != nil {
		fmt.Fprintf(stderr, "audit query: %v\n", err)
		return 1
	}

	query := url.Values{"workspace_id": {workspaceID}, "limit": {strconv.Itoa(*limit)}}
	if *offset > 0 {
		query.Set("offset", strconv.Itoa(*offset))
	}
	for key, value := range map[string]string{
		"decision": *decision, "from": *from, "to": *to, "resource": *resource,
		"user": *user, "group": *group, "origin": *origin,
	} {
		if value != "" {
			query.Set(key, value)
		}
	}
	if *agent != "" {
		// The catalog matches the agent filter by ID only.
		agentID, err := resolveAgentID(session, *agent)
		if err != nil {
			fmt.Fprintf(stderr, "audit query: %v\n", err)
			return 1
		}
		query.Set("agent", agentID)
	}

	payload, ok := auditRequest(session, "audit query", http.MethodGet, "/api/v1/audit:query", query, nil, stderr)
	if !ok {
		return 1
	}
	var page auditQueryResponse
	if err := json.Unmarshal(payload, &page); err != nil {
		fmt.Fprintf(stderr, "audit query: decode response: %v\n", err)
		return 1
	}
	if *asJSON {
		return writeIndentedJSON(stdout, stderr, "audit query", payload)
	}
	if len(page.Records) == 0 {
		fmt.Fprintln(stdout, "No audit records found.")
		return 0
	}
	printAuditQueryTable(stdout, page.Records)
	if page.HasMore {
		fmt.Fprintf(stdout, "\nMore records match; rerun with --offset %d for the next page.\n", *offset+len(page.Records))
	}
	return 0
}

func validateAuditQueryFlags(decision, from, to, origin string, limit, offset int) error {
	switch decision {
	case "", "allow", "deny":
	default:
		return fmt.Errorf("--decision must be allow or deny, not %q", decision)
	}
	if err := validateAuditTimeRange(from, to); err != nil {
		return err
	}
	switch origin {
	case "", "interactive", "automation":
	default:
		return fmt.Errorf("--origin must be interactive or automation, not %q", origin)
	}
	if limit < 1 {
		return fmt.Errorf("--limit must be at least 1")
	}
	if offset < 0 {
		return fmt.Errorf("--offset must not be negative")
	}
	return nil
}

// validateAuditTimeRange checks --from and --to the way the catalog does
// (RFC 3339, to not before from), so a typo fails before any request.
func validateAuditTimeRange(from, to string) error {
	var start, end time.Time
	var err error
	if from != "" {
		if start, err = time.Parse(time.RFC3339Nano, from); err != nil {
			return fmt.Errorf("--from must be an RFC 3339 time such as 2026-12-01T00:00:00Z, not %q", from)
		}
	}
	if to != "" {
		if end, err = time.Parse(time.RFC3339Nano, to); err != nil {
			return fmt.Errorf("--to must be an RFC 3339 time such as 2026-12-17T00:00:00Z, not %q", to)
		}
	}
	if from != "" && to != "" && end.Before(start) {
		return fmt.Errorf("--to must not be before --from")
	}
	return nil
}

func printAuditQueryTable(w io.Writer, records []auditQueryRecord) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "TIME\tDECISION\tUSER\tAGENT\tTOOL\tRESOURCES")
	for _, r := range records {
		user := r.InvokingSubject
		if r.User != nil && r.User.Email != "" {
			user = r.User.Email
		}
		agent := "-"
		if r.Agent != nil {
			agent = r.Agent.ID
			if r.Agent.DisplayName != nil && *r.Agent.DisplayName != "" {
				agent = *r.Agent.DisplayName
			}
		}
		resources := strings.Join(r.ResourcesTouched, ",")
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			dashIfEmpty(r.InvokedAt), dashIfEmpty(r.Decision), dashIfEmpty(user), agent, dashIfEmpty(r.ToolName), dashIfEmpty(resources))
	}
	_ = tw.Flush()
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func writeIndentedJSON(stdout, stderr io.Writer, command string, payload []byte) int {
	var value any
	if err := json.Unmarshal(payload, &value); err != nil {
		fmt.Fprintf(stderr, "%s: decode response: %v\n", command, err)
		return 1
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(value); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", command, err)
		return 1
	}
	return 0
}

// resolveAuditWorkspace turns --workspace (a name or an ID) into a workspace
// ID, after KEI_WORKSPACE, KEI_WORKSPACE_ID and the saved workspace. With
// allowDefault, no selection at all means the organization's default
// workspace; without it, the error lists the workspaces to choose from.
func resolveAuditWorkspace(session *apiSession, flagValue string, allowDefault bool) (string, error) {
	sel, err := selectWorkspace(flagValue, session.baseURL)
	if err != nil {
		return "", err
	}
	ctx := context.Background()
	if sel.pickDefault && allowDefault {
		return resolveWorkspaceSelection(ctx, session.client, session.baseURL, session.token, sel)
	}
	return resolveScopedWorkspace(ctx, session.client, session.baseURL, session.token, sel)
}

// auditRequest sends one audit request with the CLI bearer and returns the
// body of a 2xx answer. Any other answer is reported on stderr: a policy
// denial from audit:query names the policy's reason, and every other refusal
// goes through auditHTTPError.
func auditRequest(session *apiSession, command, method, path string, query url.Values, body io.Reader, stderr io.Writer) ([]byte, bool) {
	endpoint := session.baseURL + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(context.Background(), method, endpoint, body)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", command, err)
		return nil, false
	}
	req.Header.Set("Authorization", "Bearer "+session.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	status, payload, err := doRequestWithLimit(session.client, req, 16<<20)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", command, withCLIUpgradeHint(session.client, err))
		return nil, false
	}
	if status < 200 || status > 299 {
		if reason, denied := auditPolicyDenial(payload); denied {
			fmt.Fprintf(stderr, "%s: denied by policy (HTTP %d): %s\n", command, status, reason)
			return nil, false
		}
		fmt.Fprintln(stderr, auditHTTPError(command, status, payload))
		return nil, false
	}
	return payload, true
}

// auditPolicyDenial reads the catalog's audit policy denial body,
// {"decision":"deny","reason":...}, which is not an AIP error.
func auditPolicyDenial(payload []byte) (string, bool) {
	var deny struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if json.Unmarshal(payload, &deny) != nil || deny.Decision != "deny" {
		return "", false
	}
	if deny.Reason == "" {
		deny.Reason = "no policy allows audit:read in this workspace"
	}
	return deny.Reason, true
}
