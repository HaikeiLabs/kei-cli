package app

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"

	"github.com/HaikeiLabs/kei-cli/internal/harness"
)

// maxBotLogsPage is the largest page the logs route returns.
const maxBotLogsPage = 500

var botLogClasses = []string{"lifecycle", "connectivity", "decision"}

// botLogsPage is one page of the logs route. Entries stay raw so that --json
// also prints fields this CLI does not know.
type botLogsPage struct {
	InstallationID string            `json:"installation_id"`
	Connectivity   json.RawMessage   `json:"connectivity"`
	Entries        []json.RawMessage `json:"entries"`
	NextPageToken  string            `json:"next_page_token"`
}

// botLogEntry is the part of an entry the table shows. The field named like
// Class is set.
type botLogEntry struct {
	Class      string `json:"class"`
	ObservedAt string `json:"observed_at"`
	Lifecycle  struct {
		EventType      string `json:"event_type"`
		Outcome        string `json:"outcome"`
		Source         string `json:"source"`
		RuntimeVersion string `json:"runtime_version"`
	} `json:"lifecycle"`
	Connectivity struct {
		FromState string `json:"from_state"`
		ToState   string `json:"to_state"`
	} `json:"connectivity"`
	Decision struct {
		InvokingSubject string `json:"invoking_subject"`
		ToolName        string `json:"tool_name"`
		Decision        string `json:"decision"`
	} `json:"decision"`
}

// usageBotLogs is the kei help entry for kei bot logs.
var usageBotLogs = registerUsage(usageAreaRuntimes, 125, "kei bot logs [INSTALLATION] [--workspace WORKSPACE] [--class lifecycle,connectivity,decision] [--from TIME] [--to TIME] [--limit N] [--json]", "show what Kei recorded for an installation: starts, connection changes and decisions")

// runBotLogsCommand prints an installation's records from the Logs API
// (ADR-024), newest first, as the console's installation page does.
func runBotLogsCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	const command = "bot logs"
	lc := newCommandFlags("bot", "logs", "Show what Kei recorded for an installation, newest first. INSTALLATION is a name or ID (default: the bot this machine is set up with)", stdout, stderr).WithArgs("[INSTALLATION]")
	workspace := workspaceFlagHelp(lc.fs, "workspace name or ID of the installation (default: looked up)")
	class := lc.fs.String("class", "", "only these kinds of entry, comma-separated: lifecycle, connectivity, decision")
	from := lc.fs.String("from", "", "only entries at or after this RFC 3339 time")
	to := lc.fs.String("to", "", "only entries before this RFC 3339 time")
	limit := lc.fs.Int("limit", 50, "maximum entries to show")
	asJSON := jsonFlag(lc.fs)
	sel, code, ok := parseBotSelector(lc, args)
	if !ok {
		return code
	}
	if id, err := uuid.Parse(sel.name); err == nil {
		sel = botSelector{installation: id.String()}
	}
	workspaceGiven := false
	lc.fs.Visit(func(f *flag.Flag) { workspaceGiven = workspaceGiven || f.Name == "workspace" })
	query, err := botLogsQuery(*class, *from, *to, *limit)
	if err == nil && workspaceGiven && strings.TrimSpace(*workspace) == "" {
		err = fmt.Errorf("--workspace needs a workspace name or ID")
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", command, err)
		return 2
	}

	session, ok := openAPISession(command, stderr, client, store)
	if !ok {
		return 1
	}
	id, code, ok := sel.find(command, session, stderr)
	if !ok {
		return code
	}
	workspaceID, err := botLogsWorkspace(session, id, *workspace)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", command, terminalSafe(err.Error()))
		return 1
	}
	path := "/api/v1/organizations/" + url.PathEscape(session.orgID) + "/workspaces/" + url.PathEscape(workspaceID) + "/runtime-installations/" + url.PathEscape(id) + "/logs"
	page, err := fetchBotLogs(session, path, query, *limit)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", command, terminalSafe(err.Error()))
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		err = enc.Encode(page)
	} else {
		err = printBotLogs(stdout, page)
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", command, err)
		return 1
	}
	if page.NextPageToken != "" {
		fmt.Fprintln(stderr, "More entries match; raise --limit, or narrow the time with --from and --to.")
	}
	return 0
}

func botLogsQuery(class, from, to string, limit int) (url.Values, error) {
	query := url.Values{}
	classes := splitList(class)
	for _, c := range classes {
		if !slices.Contains(botLogClasses, c) {
			return nil, fmt.Errorf("--class must be %s, not %q", strings.Join(botLogClasses, ", "), c)
		}
	}
	if len(classes) > 0 {
		query.Set("class", strings.Join(classes, ","))
	}
	if err := validateAuditTimeRange(from, to); err != nil {
		return nil, err
	}
	if from != "" {
		query.Set("since", from)
	}
	if to != "" {
		query.Set("until", to)
	}
	if limit < 1 {
		return nil, fmt.Errorf("--limit must be at least 1")
	}
	return query, nil
}

// botLogsWorkspace is the workspace the logs are read through: the one given,
// or the one of the installation's newest credential. The logs are the same
// through every workspace the installation has a credential for.
func botLogsWorkspace(session *apiSession, installationID, given string) (string, error) {
	if given != "" {
		ws, err := resolveWorkspaceArg(session, given)
		return ws.ID, err
	}
	bot, err := getRuntimeInstallationStatus(context.Background(), session.client, session.baseURL, session.token, session.orgID, installationID)
	if err != nil {
		return "", fmt.Errorf("look up the installation's workspace: %w", err)
	}
	if bot.WorkspaceID == "" {
		return "", fmt.Errorf("installation %s has no credential yet, so it has no logs; create one with kei bot credential", installationID)
	}
	return bot.WorkspaceID, nil
}

// fetchBotLogs reads up to limit entries. The next page token of the result is
// set when more entries match.
func fetchBotLogs(session *apiSession, path string, query url.Values, limit int) (botLogsPage, error) {
	result := botLogsPage{Entries: []json.RawMessage{}}
	for {
		query.Set("page_size", strconv.Itoa(min(limit-len(result.Entries), maxBotLogsPage)))
		_, payload, err := session.do(http.MethodGet, path, query, nil)
		if err != nil {
			return result, err
		}
		var page botLogsPage
		if err := json.Unmarshal(payload, &page); err != nil {
			return result, fmt.Errorf("decode response: %w", err)
		}
		if page.NextPageToken != "" && page.NextPageToken == result.NextPageToken {
			return result, fmt.Errorf("the server returned the same page twice")
		}
		page.Entries = append(result.Entries, page.Entries...)
		result = page
		if result.NextPageToken == "" || len(result.Entries) >= limit {
			return result, nil
		}
		query.Set("page_token", result.NextPageToken)
	}
}

func printBotLogs(w io.Writer, page botLogsPage) error {
	var connectivity struct {
		State           string     `json:"state"`
		LastHeartbeatAt *time.Time `json:"last_heartbeat_at"`
	}
	if len(page.Connectivity) > 0 {
		if err := json.Unmarshal(page.Connectivity, &connectivity); err != nil {
			return fmt.Errorf("decode connectivity: %w", err)
		}
	}
	heartbeat := "never"
	if connectivity.LastHeartbeatAt != nil {
		heartbeat = harness.RelativeTime(time.Since(*connectivity.LastHeartbeatAt))
	}
	fmt.Fprintf(w, "Installation %s: %s, last heartbeat %s\n\n", terminalSafe(page.InstallationID), dashIfEmpty(terminalSafe(connectivity.State)), heartbeat)
	if len(page.Entries) == 0 {
		fmt.Fprintln(w, "No log entries found.")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "TIME\tKIND\tEVENT\tDETAILS")
	for _, raw := range page.Entries {
		var entry botLogEntry
		if err := json.Unmarshal(raw, &entry); err != nil {
			return fmt.Errorf("decode log entry: %w", err)
		}
		event, details := entry.describe()
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", dashIfEmpty(terminalSafe(entry.ObservedAt)), dashIfEmpty(terminalSafe(entry.Class)), dashIfEmpty(terminalSafe(event)), dashIfEmpty(terminalSafe(details)))
	}
	return tw.Flush()
}

func (e botLogEntry) describe() (event, details string) {
	var parts []string
	add := func(label, value string) {
		if value != "" {
			parts = append(parts, label+value)
		}
	}
	switch e.Class {
	case "lifecycle":
		event = e.Lifecycle.EventType
		add("", e.Lifecycle.Outcome)
		add("from ", e.Lifecycle.Source)
		add("version ", e.Lifecycle.RuntimeVersion)
	case "connectivity":
		event = e.Connectivity.FromState + " -> " + e.Connectivity.ToState
	case "decision":
		event = e.Decision.Decision
		add("tool ", e.Decision.ToolName)
		add("for ", e.Decision.InvokingSubject)
	}
	return event, strings.Join(parts, ", ")
}
