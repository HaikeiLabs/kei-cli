package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// overviewExampleBody is the example response of the workspace overview
// endpoint (kei docs/design-runtime-agent-ids.md, "Overview endpoint").
var overviewExampleBody = `{
  "organization_id": "org-1",
  "workspace_id": "` + testWorkspaceID + `",
  "generated_at": "2026-12-04T12:00:00Z",
  "tiles": {
    "runtimes": { "total": 3, "connected": 3 },
    "active_sessions": {
      "total": 5,
      "idle_timeout_seconds": 1800,
      "by_installation": [ { "installation_id": "44444444-4444-4444-4444-444444444444", "count": 2 } ]
    },
    "sessions_with_checked_action": { "count": 1284, "window_days": 7 }
  },
  "gaps": {
    "pending_approvals": {
      "count": 2,
      "items": [ { "role_request_id": "55555555-5555-5555-5555-555555555555", "user_id": "66666666-6666-6666-6666-666666666666", "requested_role": "org_owner" } ]
    },
    "repeated_denials": {
      "threshold": 3,
      "window_hours": 24,
      "count": 1,
      "items": [ { "agent_id": "77777777-7777-7777-7777-777777777777", "tool_name": "shell:rm", "denials": 7, "installation_id": "44444444-4444-4444-4444-444444444444" } ]
    },
    "agents_without_policy": {
      "count": 1,
      "items": [ { "agent_id": "77777777-7777-7777-7777-777777777777", "name": "triage-bot" } ]
    },
    "people_without_named_group": {
      "count": 4,
      "items": [ { "user_id": "66666666-6666-6666-6666-666666666666" } ]
    }
  }
}`

func runOverviewCommandTest(t *testing.T, server *httptest.Server, store credentialStore, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runOverviewCommand(args, &stdout, &stderr, server.Client(), store)
	return code, stdout.String(), stderr.String()
}

func TestOverviewPrintsTilesAndGaps(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(overviewExampleBody))
	})
	// No --workspace: the default-workspace selection resolves "Main".
	code, stdout, stderr := runOverviewCommandTest(t, server, store)
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	req := fake.only(t)
	if req.Method != http.MethodGet {
		t.Fatalf("method = %s, want GET", req.Method)
	}
	wantPath := "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/overview"
	if req.Path != wantPath {
		t.Fatalf("path = %s, want %s", req.Path, wantPath)
	}
	if req.Auth != "Bearer "+workspaceTestToken() {
		t.Fatalf("auth = %q, want the CLI token", req.Auth)
	}
	for _, want := range []string{
		"Runtimes: 3 total, 3 connected",
		"Agents running now: 5",
		"Trusted agents · 7 days: 1284",
		"Gaps:",
		"  Pending approvals: 2",
		"  Repeated denials: 1",
		"  Agents without policy: 1",
		"  People without a named group: 4",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("output missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(strings.ToLower(stdout), "session") {
		t.Fatalf("output mentions session; the dashboard never says session:\n%s", stdout)
	}
}

func TestOverviewJSONPrintsRawBody(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(overviewExampleBody))
	})
	code, stdout, stderr := runOverviewCommandTest(t, server, store, "--json", "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	req := fake.only(t)
	if !strings.Contains(req.Path, "/overview") {
		t.Fatalf("path = %s, want the overview endpoint", req.Path)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(stdout), &body); err != nil {
		t.Fatalf("--json output is not JSON: %v\n%s", err, stdout)
	}
	tiles := body["tiles"].(map[string]any)
	if got := tiles["active_sessions"].(map[string]any)["total"]; got != float64(5) {
		t.Fatalf("tiles.active_sessions.total = %v, want 5", got)
	}
	if got := tiles["runtimes"].(map[string]any)["connected"]; got != float64(3) {
		t.Fatalf("tiles.runtimes.connected = %v, want 3", got)
	}
	gaps := body["gaps"].(map[string]any)
	if got := gaps["repeated_denials"].(map[string]any)["threshold"]; got != float64(3) {
		t.Fatalf("gaps.repeated_denials.threshold = %v, want 3 (raw body kept)", got)
	}
	if got := gaps["people_without_named_group"].(map[string]any)["count"]; got != float64(4) {
		t.Fatalf("gaps.people_without_named_group.count = %v, want 4", got)
	}
}

func TestOverviewWithoutGaps(t *testing.T) {
	body := `{
		"organization_id": "org-1",
		"workspace_id": "` + testWorkspaceID + `",
		"generated_at": "2026-12-04T12:00:00Z",
		"tiles": {
			"runtimes": { "total": 0, "connected": 0 },
			"active_sessions": { "total": 0, "idle_timeout_seconds": 1800 },
			"sessions_with_checked_action": { "count": 0, "window_days": 7 }
		},
		"gaps": {}
	}`
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(body))
	})
	code, stdout, stderr := runOverviewCommandTest(t, server, store, "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "Runtimes: 0 total, 0 connected") ||
		!strings.Contains(stdout, "Agents running now: 0") ||
		!strings.Contains(stdout, "Trusted agents · 7 days: 0") {
		t.Fatalf("tiles missing from output:\n%s", stdout)
	}
	if strings.Contains(stdout, "Gaps:") || strings.Contains(stdout, "Pending approvals") {
		t.Fatalf("gaps printed although the response carries none:\n%s", stdout)
	}
}
