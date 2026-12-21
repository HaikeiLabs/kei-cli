package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

const (
	testLogsInstallation = "12345678-1234-1234-1234-123456789012"
	testLogsPath         = "/api/v1/organizations/" + testProfileOrgID + "/workspaces/" + testWorkspaceID + "/runtime-installations/" + testLogsInstallation + "/logs"
	testBotPath          = "/api/v1/organizations/" + testProfileOrgID + "/runtime-installations/" + testLogsInstallation
	testLogEntries       = `{"id":"e3","class":"decision","observed_at":"2026-12-19T10:03:00Z","decision":{"span_id":"s","agent_id":"a-1","invoking_subject":"user@example.com","tool_name":"shell","decision":"deny","policy_id":"p-1"}},` +
		`{"id":"e2","class":"connectivity","observed_at":"2026-12-19T10:02:00Z","connectivity":{"from_state":"never_seen","to_state":"connected"}},` +
		`{"id":"e1","class":"lifecycle","observed_at":"2026-12-19T10:01:00Z","lifecycle":{"event_type":"runtime.started","outcome":"ok","source":"kei-proxy","runtime_version":"0.22.1"}}`
)

func logsPage(entries, next string) string {
	return `{"installation_id":"` + testLogsInstallation + `","connectivity":{"state":"connected","last_heartbeat_at":"2026-12-19T10:04:00Z","transitions_count":1},"entries":[` + entries + `],"next_page_token":"` + next + `"}`
}

// logsConsole serves one bot and its logs. workspaceID is the workspace the
// bot's details name.
func logsConsole(t *testing.T, workspaceID string, logs func(w http.ResponseWriter, query url.Values)) (*fakeConsole, *memoryCredentialStore) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	return newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		query, _ := url.ParseQuery(r.Query)
		switch r.Path {
		case testBotPath:
			_, _ = w.Write([]byte(`{"id":"` + testLogsInstallation + `","display_name":"Build bot","workspace_id":"` + workspaceID + `"}`))
		case "/api/v1/organizations/" + testProfileOrgID + "/runtime-installations":
			_, _ = w.Write([]byte(`{"runtime_installations":[{"id":"` + testLogsInstallation + `","display_name":"Build bot","platform":"cli"}]}`))
		case testLogsPath:
			logs(w, query)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func runBotLogs(store credentialStore, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = runBotCommand(append([]string{"logs"}, args...), &out, &errOut, strings.NewReader(""), http.DefaultClient, store)
	return code, out.String(), errOut.String()
}

func logRequests(f *fakeConsole) []consoleRequest {
	var requests []consoleRequest
	for _, r := range f.all() {
		if strings.HasSuffix(r.Path, "/logs") {
			requests = append(requests, r)
		}
	}
	return requests
}

func TestBotLogs(t *testing.T) {
	for name, args := range map[string][]string{
		"by ID":             {testLogsInstallation},
		"by name":           {"Build bot"},
		"by flag":           {"--installation", testLogsInstallation},
		"workspace by name": {testLogsInstallation, "--workspace", "Main"},
		"workspace by ID":   {"--workspace", testWorkspaceID, testLogsInstallation},
	} {
		t.Run(name, func(t *testing.T) {
			fake, store := logsConsole(t, testWorkspaceID, func(w http.ResponseWriter, _ url.Values) {
				_, _ = w.Write([]byte(logsPage(testLogEntries, "")))
			})
			code, stdout, stderr := runBotLogs(store, args...)
			if code != 0 || stderr != "" {
				t.Fatalf("exit = %d, stderr=%s", code, stderr)
			}
			requests := logRequests(fake)
			if len(requests) != 1 {
				t.Fatalf("log requests = %v, want one", requests)
			}
			assertRequest(t, requests[0], http.MethodGet, testLogsPath)
			for _, want := range []string{"connected", "TIME", "2026-12-19T10:01:00Z", "runtime.started", "0.22.1", "never_seen -> connected", "deny", "shell", "user@example.com"} {
				if !strings.Contains(stdout, want) {
					t.Errorf("output lacks %q:\n%s", want, stdout)
				}
			}
		})
	}
}

// With --workspace the bot's details are not read: only members of the
// organization can read them, and the workspace is already known.
func TestBotLogsWorkspaceFlagSkipsDetails(t *testing.T) {
	fake, store := logsConsole(t, "", func(w http.ResponseWriter, _ url.Values) { _, _ = w.Write([]byte(logsPage("", ""))) })
	code, stdout, stderr := runBotLogs(store, testLogsInstallation, "--workspace", "Main")
	if code != 0 || !strings.Contains(stdout, "No log entries") {
		t.Fatalf("exit = %d, stdout=%q, stderr=%s", code, stdout, stderr)
	}
	assertRequest(t, fake.only(t), http.MethodGet, testLogsPath)
}

func TestBotLogsFilters(t *testing.T) {
	fake, store := logsConsole(t, testWorkspaceID, func(w http.ResponseWriter, _ url.Values) { _, _ = w.Write([]byte(logsPage("", ""))) })
	code, _, stderr := runBotLogs(store, testLogsInstallation, "--class", "lifecycle, decision", "--from", "2026-12-19T00:00:00Z", "--to", "2026-12-20T00:00:00Z", "--limit", "20")
	if code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, stderr)
	}
	got, _ := url.ParseQuery(logRequests(fake)[0].Query)
	want := url.Values{"class": {"lifecycle,decision"}, "since": {"2026-12-19T00:00:00Z"}, "until": {"2026-12-20T00:00:00Z"}, "page_size": {"20"}}
	if got.Encode() != want.Encode() {
		t.Errorf("query = %s, want %s", got.Encode(), want.Encode())
	}
}

// pagedLogs serves total entries with ids e0, e1, ... in pages of page_size.
func pagedLogs(t *testing.T, total int) func(http.ResponseWriter, url.Values) {
	return func(w http.ResponseWriter, query url.Values) {
		size, _ := strconv.Atoi(query.Get("page_size"))
		if size < 1 || size > 500 || query.Get("class") != "lifecycle" {
			t.Errorf("query = %s, want a page_size of 1 to 500 and the same filter on every page", query.Encode())
		}
		start, _ := strconv.Atoi(query.Get("page_token"))
		end := min(start+size, total)
		var entries []string
		for i := start; i < end; i++ {
			entries = append(entries, fmt.Sprintf(`{"id":"e%d","class":"lifecycle","observed_at":"2026-12-19T10:00:00Z","lifecycle":{"event_type":"runtime.started"}}`, i))
		}
		next := ""
		if end < total {
			next = strconv.Itoa(end)
		}
		_, _ = w.Write([]byte(logsPage(strings.Join(entries, ","), next)))
	}
}

func TestBotLogsPages(t *testing.T) {
	for _, tc := range []struct {
		total, limit, wantEntries, wantRequests int
		wantMore                                bool
	}{
		{1200, 700, 700, 2, true},
		{600, 1000, 600, 2, false},
		{3, 3, 3, 1, false},
	} {
		fake, store := logsConsole(t, testWorkspaceID, pagedLogs(t, tc.total))
		code, stdout, stderr := runBotLogs(store, testLogsInstallation, "--class", "lifecycle", "--limit", strconv.Itoa(tc.limit), "--json")
		var out struct {
			InstallationID string            `json:"installation_id"`
			Connectivity   map[string]any    `json:"connectivity"`
			Entries        []json.RawMessage `json:"entries"`
			NextPageToken  string            `json:"next_page_token"`
		}
		if err := json.Unmarshal([]byte(stdout), &out); err != nil || code != 0 {
			t.Fatalf("%+v: exit = %d, err = %v, stderr=%s", tc, code, err, stderr)
		}
		if len(out.Entries) != tc.wantEntries || len(logRequests(fake)) != tc.wantRequests {
			t.Errorf("%+v: %d entries in %d requests", tc, len(out.Entries), len(logRequests(fake)))
		}
		if out.InstallationID != testLogsInstallation || out.Connectivity["state"] != "connected" {
			t.Errorf("%+v: output lacks the installation or its connectivity", tc)
		}
		if (out.NextPageToken != "") != tc.wantMore || strings.Contains(stderr, "--limit") != tc.wantMore {
			t.Errorf("%+v: next_page_token = %q, stderr=%q", tc, out.NextPageToken, stderr)
		}
	}
}

// A server that repeats its token or sends empty pages must not loop forever.
func TestBotLogsStopsOnRepeatedToken(t *testing.T) {
	fake, store := logsConsole(t, testWorkspaceID, func(w http.ResponseWriter, _ url.Values) { _, _ = w.Write([]byte(logsPage("", "same"))) })
	code, _, stderr := runBotLogs(store, testLogsInstallation)
	if code != 1 || len(logRequests(fake)) != 2 || !strings.Contains(stderr, "same page") {
		t.Errorf("exit = %d after %d requests, stderr=%q", code, len(logRequests(fake)), stderr)
	}
}

func TestBotLogsErrors(t *testing.T) {
	answer := func(status int, message string) func(http.ResponseWriter, url.Values) {
		return func(w http.ResponseWriter, _ url.Values) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"code":` + strconv.Itoa(status) + `,"message":"` + message + `"}}`))
		}
	}
	for _, tc := range []struct {
		name      string
		workspace string
		logs      func(http.ResponseWriter, url.Values)
		args      []string
		code      int
		requests  int
		want      string
	}{
		{"not found", testWorkspaceID, answer(404, "installation not found"), []string{testLogsInstallation}, 1, 1, "installation not found"},
		{"no access", testWorkspaceID, answer(403, "you are not a member of this workspace"), []string{testLogsInstallation}, 1, 1, "not a member"},
		{"control characters", testWorkspaceID, answer(400, `bad\u001b[2J`), []string{testLogsInstallation}, 1, 1, "bad"},
		{"no credential yet", "", nil, []string{testLogsInstallation}, 1, 0, "kei bot credential"},
		{"unknown name", testWorkspaceID, nil, []string{"Nope"}, 2, 0, "no bot is named"},
		{"unknown workspace", testWorkspaceID, nil, []string{testLogsInstallation, "--workspace", "Nope"}, 1, 0, "not found"},
		{"blank workspace", testWorkspaceID, nil, []string{testLogsInstallation, "--workspace", ""}, 2, 0, "--workspace"},
		{"blank name", testWorkspaceID, nil, []string{""}, 2, 0, "must not be empty"},
		{"bad class", testWorkspaceID, nil, []string{testLogsInstallation, "--class", "other"}, 2, 0, "--class"},
		{"bad time", testWorkspaceID, nil, []string{testLogsInstallation, "--from", "yesterday"}, 2, 0, "--from"},
		{"bad limit", testWorkspaceID, nil, []string{testLogsInstallation, "--limit", "0"}, 2, 0, "--limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, store := logsConsole(t, tc.workspace, tc.logs)
			code, stdout, stderr := runBotLogs(store, tc.args...)
			if code != tc.code || stdout != "" || !strings.Contains(stderr, tc.want) || strings.Contains(stderr, "\x1b") {
				t.Errorf("exit = %d, stdout=%q, stderr=%q, want %d and %q", code, stdout, stderr, tc.code, tc.want)
			}
			if len(logRequests(fake)) != tc.requests {
				t.Errorf("log requests = %d, want %d", len(logRequests(fake)), tc.requests)
			}
		})
	}
}

func TestBotLogsTerminalSafe(t *testing.T) {
	_, store := logsConsole(t, testWorkspaceID, func(w http.ResponseWriter, _ url.Values) {
		_, _ = w.Write([]byte(logsPage(`{"id":"e1","class":"decision","observed_at":"2026-12-19T10:03:00Z","decision":{"invoking_subject":"a\nb","tool_name":"sh\u001b[2Jell\tx","decision":"allow"}}`, "")))
	})
	code, stdout, stderr := runBotLogs(store, testLogsInstallation)
	if code != 0 || strings.Contains(stdout, "\x1b") || strings.Contains(stdout, "a\nb") {
		t.Errorf("exit = %d, stdout=%q, stderr=%q", code, stdout, stderr)
	}
}

func TestBotLogsHelp(t *testing.T) {
	code, stdout, _ := runBotLogs(nil, "--help")
	if code != 0 || !strings.Contains(stdout, "kei bot logs [INSTALLATION]") || !strings.Contains(stdout, "--json") {
		t.Errorf("exit = %d, stdout=%q", code, stdout)
	}
	if got := dispatchedCommandPath("bot", []string{"logs", "Build bot"}); got != "bot.logs" {
		t.Errorf("client header command = %q, want bot.logs", got)
	}
}
