package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
)

// overviewResponse is the body of GET /api/v1/organizations/{org}/workspaces/{ws}/overview
// (kei docs/design-runtime-agent-ids.md, "Overview endpoint").
type overviewResponse struct {
	OrganizationID string                        `json:"organization_id"`
	WorkspaceID    string                        `json:"workspace_id"`
	GeneratedAt    string                        `json:"generated_at"`
	Tiles          overviewTiles                 `json:"tiles"`
	Gaps           map[string]overviewGapSummary `json:"gaps,omitempty"`
}

// overviewTiles are the dashboard tiles. The tiles' JSON keys mention
// sessions; the CLI prints them under the dashboard labels (K3), which
// never use that word.
type overviewTiles struct {
	Runtimes struct {
		Total     int `json:"total"`
		Connected int `json:"connected"`
	} `json:"runtimes"`
	RunningAgents struct {
		Total              int `json:"total"`
		IdleTimeoutSeconds int `json:"idle_timeout_seconds"`
	} `json:"active_sessions"`
	CheckedActions struct {
		Count      int `json:"count"`
		WindowDays int `json:"window_days"`
	} `json:"sessions_with_checked_action"`
}

// overviewGapSummary carries the count of one gap. The per-gap details
// (items, threshold, window) stay in the body --json prints.
type overviewGapSummary struct {
	Count int `json:"count"`
}

// overviewGapLabels maps the known gap keys to their dashboard wording.
// Unknown keys fall back to the raw key, sorted after the known ones.
var overviewGapLabels = map[string]string{
	"pending_approvals":          "Pending approvals",
	"repeated_denials":           "Repeated denials",
	"agents_without_policy":      "Agents without policy",
	"people_without_named_group": "People without a named group",
}

// overviewGapOrder fixes the display order of the known gaps.
var overviewGapOrder = []string{
	"pending_approvals",
	"repeated_denials",
	"agents_without_policy",
	"people_without_named_group",
}

// runOverviewCommand implements "kei overview": it resolves the workspace
// with the usual selection precedence (--workspace, KEI_WORKSPACE, the saved
// workspace, the default) and prints the dashboard tiles and, when the
// response carries them, each gap with its count. --json prints the raw
// response body.
// usageOverview is the kei help entry for kei overview.
var usageOverview = registerUsage(usageAreaWorkspaces, 20, "kei overview [--workspace NAME|ID] [--json]", "workspace dashboard: runtimes, agents running now, trusted agents, gaps")

func runOverviewCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("", "overview", "Show the workspace dashboard: runtimes, agents running now, trusted agents and gaps", stdout, stderr)
	workspace := workspaceFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "kei overview accepts no positional arguments")
		return 2
	}
	sel, err := selectWorkspace(*workspace, keiWebURL())
	if err != nil {
		fmt.Fprintf(stderr, "overview: %v\n", err)
		return 2
	}
	if sel.fromIDEnv {
		fmt.Fprintln(stderr, deprecationNote)
	}
	baseURL, token, ok := loadCLIWebTokenAndBaseURL(store, stderr)
	if !ok {
		return 1
	}
	orgID, err := organizationIDFromCLIToken(token)
	if err != nil {
		fmt.Fprintf(stderr, "overview: %v; run kei login again\n", err)
		return 1
	}
	var workspaceID string
	if sel.pickDefault {
		workspaceID, err = resolveWorkspaceSelection(context.Background(), client, baseURL, token, sel)
	} else {
		workspaceID, err = resolveScopedWorkspace(context.Background(), client, baseURL, token, sel)
	}
	if err != nil {
		fmt.Fprintf(stderr, "overview: %v\n", err)
		return 1
	}

	endpoint := fmt.Sprintf("/api/v1/organizations/%s/workspaces/%s/overview",
		url.PathEscape(orgID), url.PathEscape(workspaceID))
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+endpoint, nil)
	if err != nil {
		fmt.Fprintf(stderr, "overview: build request: %v\n", err)
		return 2
	}
	req.Header.Set("Authorization", "Bearer "+token)
	status, body, err := doRequest(client, req, 1<<20)
	if err != nil {
		fmt.Fprintf(stderr, "overview: %v\n", withCLIUpgradeHint(client, err))
		return 1
	}
	if status != http.StatusOK {
		fmt.Fprintf(stderr, "overview: %s (HTTP %d)\n", apiErrorMessage(body), status)
		return 1
	}

	if *jsonOutput {
		var buf bytes.Buffer
		if err := json.Indent(&buf, body, "", "  "); err != nil {
			fmt.Fprintf(stderr, "overview: decode response: %v\n", err)
			return 1
		}
		buf.WriteByte('\n')
		_, _ = stdout.Write(buf.Bytes())
		return 0
	}

	var overview overviewResponse
	if err := json.Unmarshal(body, &overview); err != nil {
		fmt.Fprintf(stderr, "overview: decode response: %v\n", err)
		return 1
	}

	fmt.Fprintf(stdout, "Runtimes: %d total, %d connected\n",
		overview.Tiles.Runtimes.Total, overview.Tiles.Runtimes.Connected)
	fmt.Fprintf(stdout, "Agents running now: %d\n", overview.Tiles.RunningAgents.Total)
	fmt.Fprintf(stdout, "Trusted agents · 7 days: %d\n", overview.Tiles.CheckedActions.Count)

	if len(overview.Gaps) > 0 {
		fmt.Fprintln(stdout)
		fmt.Fprintln(stdout, "Gaps:")
		for _, key := range orderedGapKeys(overview.Gaps) {
			fmt.Fprintf(stdout, "  %s: %d\n", gapLabel(key), overview.Gaps[key].Count)
		}
	}
	return 0
}

// orderedGapKeys returns the known gaps in dashboard order followed by any
// unknown gap keys alphabetically, so output is deterministic.
func orderedGapKeys(gaps map[string]overviewGapSummary) []string {
	keys := make([]string, 0, len(gaps))
	var unknown []string
	for key := range gaps {
		if _, known := overviewGapLabels[key]; known {
			keys = append(keys, key)
		} else {
			unknown = append(unknown, key)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		return gapRank(keys[i]) < gapRank(keys[j])
	})
	sort.Strings(unknown)
	return append(keys, unknown...)
}

func gapRank(key string) int {
	for i, known := range overviewGapOrder {
		if known == key {
			return i
		}
	}
	return len(overviewGapOrder)
}

// gapLabel returns the dashboard wording for a gap key.
func gapLabel(key string) string {
	if label, known := overviewGapLabels[key]; known {
		return label
	}
	return key
}
