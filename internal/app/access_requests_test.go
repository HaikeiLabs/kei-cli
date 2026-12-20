package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

const (
	testRequestID      = "abababab-abab-abab-abab-abababababab"
	testRequestUserID  = "cdcdcdcd-cdcd-cdcd-cdcd-cdcdcdcdcdcd"
	testRequestAdminID = "efefefef-efef-efef-efef-efefefefefef"
	testRequestsPath   = "/api/v1/organizations/" + testProfileOrgID + "/workspaces/" + testWorkspaceID + "/access-requests"
)

func accessRequestJSON(status, principalType, expires string) string {
	return `{"id":"` + testRequestID + `","org_id":"` + testProfileOrgID + `","workspace_id":"` + testWorkspaceID + `","principal_type":"` + principalType + `","principal_id":"` + testRequestUserID +
		`","target_type":"connector","target_id":"linear","reason":"incident 123","requested_expire_time":"` + expires + `","status":"` + status + `","requested_by":"` + testRequestUserID + `","created_at":"2026-12-19T10:00:00Z"}`
}

func inHours(h int) string {
	return time.Now().UTC().Add(time.Duration(h) * time.Hour).Format(time.RFC3339)
}

// requestsConsole serves one access request, the names behind its IDs, and
// answers a decision with the given status and body.
func requestsConsole(t *testing.T, request string, status int, body string) (*fakeConsole, *memoryCredentialStore) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	return newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		switch {
		case r.Method == http.MethodPost:
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		case r.Path == testRequestsPath:
			_, _ = w.Write([]byte("[" + request + "]"))
		case r.Path == testRequestsPath+"/"+testRequestID:
			_, _ = w.Write([]byte(request))
		case r.Path == "/api/v1/users/"+testRequestUserID:
			_, _ = w.Write([]byte(`{"name":"users/` + testRequestUserID + `","email":"user@example.com","display_name":"Example User"}`))
		case r.Path == "/api/v1/agents/"+testRequestUserID:
			_, _ = w.Write([]byte(`{"id":"` + testRequestUserID + `","name":"Build agent"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":404,"message":"access request not found"}}`))
		}
	})
}

func runAccessRequest(store credentialStore, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = runAccessCommand(append([]string{"request"}, args...), &out, &errOut, strings.NewReader(""), http.DefaultClient, store)
	return code, out.String(), errOut.String()
}

func decisions(f *fakeConsole) []consoleRequest {
	var posts []consoleRequest
	for _, r := range f.all() {
		if r.Method != http.MethodGet {
			posts = append(posts, r)
		}
	}
	return posts
}

func TestAccessRequestList(t *testing.T) {
	for _, workspace := range []string{"Main", testWorkspaceID} {
		fake, store := requestsConsole(t, accessRequestJSON("pending", "user", "2026-12-20T10:00:00Z"), 0, "")
		code, stdout, stderr := runAccessRequest(store, "list", "--workspace", workspace)
		if code != 0 {
			t.Fatalf("exit = %d, stderr=%s", code, stderr)
		}
		assertRequest(t, fake.only(t), http.MethodGet, testRequestsPath)
		for _, want := range []string{"STATUS", testRequestID, "pending", "user:" + testRequestUserID, "connector:linear", "incident 123", "2026-12-20T10:00:00Z"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("output lacks %q:\n%s", want, stdout)
			}
		}
	}
}

// The catalog answers null, not [], when there are no requests.
func TestAccessRequestListEmpty(t *testing.T) {
	console := func() *memoryCredentialStore {
		_, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) { _, _ = w.Write([]byte("null\n")) })
		return store
	}
	if code, stdout, _ := runAccessRequest(console(), "list", "--workspace", "Main"); code != 0 || !strings.Contains(stdout, "No access requests") {
		t.Errorf("exit = %d, stdout=%q", code, stdout)
	}
	if code, stdout, _ := runAccessRequest(console(), "list", "--workspace", "Main", "--json"); code != 0 || strings.TrimSpace(stdout) != "[]" {
		t.Errorf("exit = %d, stdout=%q, want []", code, stdout)
	}
}

func TestAccessRequestGet(t *testing.T) {
	denied := strings.TrimSuffix(accessRequestJSON("denied", "user", "2026-12-20T10:00:00Z"), "}") + `,"decided_by":"` + testRequestAdminID + `","decided_at":"2026-12-19T11:00:00Z","denial_reason":"not needed"}`
	fake, store := requestsConsole(t, denied, 0, "")
	code, stdout, stderr := runAccessRequest(store, "get", testRequestID, "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, stderr)
	}
	assertRequest(t, fake.all()[0], http.MethodGet, testRequestsPath+"/"+testRequestID)
	for _, want := range []string{"denied", "user@example.com", "connector:linear", "incident 123", testRequestAdminID, "not needed"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, stdout)
		}
	}
	_, store = requestsConsole(t, denied, 0, "")
	code, stdout, _ = runAccessRequest(store, "get", testRequestID, "--workspace", "Main", "--json")
	var got map[string]any
	if err := json.Unmarshal([]byte(stdout), &got); err != nil || code != 0 || got["denial_reason"] != "not needed" {
		t.Errorf("exit = %d, err = %v, stdout=%q", code, err, stdout)
	}
}

func TestAccessRequestApprove(t *testing.T) {
	approved := strings.TrimSuffix(accessRequestJSON("approved", "user", inHours(5)), "}") + `,"approved_expire_time":"2026-12-20T09:00:00Z","grant_id":"` + testAccessGrantID + `"}`
	fake, store := requestsConsole(t, accessRequestJSON("pending", "user", inHours(5)), http.StatusOK, approved)
	code, stdout, stderr := runAccessRequest(store, "approve", testRequestID, "--workspace", "Main", "--yes")
	if code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, stderr)
	}
	posts := decisions(fake)
	if len(posts) != 1 {
		t.Fatalf("decisions = %v, want one", posts)
	}
	assertRequest(t, posts[0], http.MethodPost, testRequestsPath+"/"+testRequestID+":approve")
	if _, set := posts[0].Body["expire_time"]; set {
		t.Errorf("body = %s, want no expire_time without --ttl", posts[0].Raw)
	}
	for _, want := range []string{"Approved", "user@example.com", "connector:linear", "2026-12-20T09:00:00Z", testAccessGrantID} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output lacks %q: %s", want, stdout)
		}
	}
}

func TestAccessRequestApproveShorter(t *testing.T) {
	pending := accessRequestJSON("pending", "user", inHours(5))
	fake, store := requestsConsole(t, pending, http.StatusOK, accessRequestJSON("approved", "user", inHours(5)))
	code, _, stderr := runAccessRequest(store, "approve", testRequestID, "--workspace", "Main", "--ttl", "1h", "--yes")
	if code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, stderr)
	}
	sent, _ := decisions(fake)[0].Body["expire_time"].(string)
	expires, err := time.Parse(time.RFC3339, sent)
	if left := time.Until(expires); err != nil || left < 55*time.Minute || left > 65*time.Minute {
		t.Errorf("expire_time = %q, want one hour from now", sent)
	}

	// The catalog refuses a longer time than was asked for.
	fake, store = requestsConsole(t, pending, http.StatusOK, "{}")
	code, _, stderr = runAccessRequest(store, "approve", testRequestID, "--workspace", "Main", "--ttl", "9h", "--yes")
	if code != 2 || len(decisions(fake)) != 0 || !strings.Contains(stderr, "--ttl") {
		t.Errorf("exit = %d, decisions = %v, stderr=%q", code, decisions(fake), stderr)
	}
}

func TestAccessRequestDeny(t *testing.T) {
	fake, store := requestsConsole(t, accessRequestJSON("pending", "agent", inHours(5)), http.StatusOK, accessRequestJSON("denied", "agent", inHours(5)))
	code, stdout, stderr := runAccessRequest(store, "deny", testRequestID, "--workspace", "Main", "--reason", "not needed", "--yes", "--json")
	if code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, stderr)
	}
	posts := decisions(fake)
	if len(posts) != 1 {
		t.Fatalf("decisions = %v, want one", posts)
	}
	assertRequest(t, posts[0], http.MethodPost, testRequestsPath+"/"+testRequestID+":deny")
	if len(posts[0].Body) != 1 || posts[0].Body["reason"] != "not needed" {
		t.Errorf("body = %s, want only the reason", posts[0].Raw)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(stdout), &got); err != nil || got["status"] != "denied" {
		t.Errorf("stdout = %q", stdout)
	}
}

// The confirmation names who gets what, where and until when.
func TestAccessRequestDecisionAsks(t *testing.T) {
	expires := inHours(5)
	for _, tc := range []struct {
		name, principal string
		args            []string
		want            []string
	}{
		{"approve for a user", "user", []string{"approve"}, []string{"Approve", "user " + testRequestUserID + `, email "user@example.com", name "Example User"`, `"connector:linear"`, `"Main" (` + testWorkspaceID + ")", expires, `"incident 123"`, "--yes"}},
		{"approve for an agent", "agent", []string{"approve"}, []string{"Approve", "agent " + testRequestUserID + `, name "Build agent"`, `"connector:linear"`}},
		{"deny", "user", []string{"deny", "--reason", "not needed"}, []string{"Deny", "user@example.com", `"connector:linear"`, `"Main" (`, `"not needed"`, "--yes"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, store := requestsConsole(t, accessRequestJSON("pending", tc.principal, expires), http.StatusOK, "{}")
			args := append([]string{tc.args[0], testRequestID, "--workspace", "Main"}, tc.args[1:]...)
			code, _, stderr := runAccessRequest(store, args...)
			if code != 2 || len(decisions(fake)) != 0 {
				t.Errorf("exit = %d, decisions = %v, want 2 and none", code, decisions(fake))
			}
			for _, want := range tc.want {
				if !strings.Contains(stderr, want) {
					t.Errorf("confirmation lacks %q: %s", want, stderr)
				}
			}
		})
	}
}

func TestAccessRequestErrors(t *testing.T) {
	pending := accessRequestJSON("pending", "user", inHours(5))
	for _, tc := range []struct {
		name    string
		request string
		args    []string
		code    int
		posts   int
		want    string
	}{
		{"already decided", accessRequestJSON("approved", "user", inHours(5)), []string{"approve", testRequestID, "--workspace", "Main", "--yes"}, 1, 0, "already approved"},
		{"decided meanwhile", pending, []string{"approve", testRequestID, "--workspace", "Main", "--yes"}, 1, 1, "access request is not pending"},
		{"deny without a reason", pending, []string{"deny", testRequestID, "--workspace", "Main", "--yes"}, 2, 0, "--reason"},
		{"deny with a blank reason", pending, []string{"deny", testRequestID, "--workspace", "Main", "--reason", " ", "--yes"}, 2, 0, "--reason"},
		{"bad ttl", pending, []string{"approve", testRequestID, "--workspace", "Main", "--ttl", "soon", "--yes"}, 2, 0, "--ttl"},
		{"negative ttl", pending, []string{"approve", testRequestID, "--workspace", "Main", "--ttl", "-1h", "--yes"}, 2, 0, "--ttl"},
		{"not found", pending, []string{"get", testAccessGrantID, "--workspace", "Main"}, 1, 0, "access request not found"},
		{"no ID", pending, []string{"approve", "--workspace", "Main", "--yes"}, 2, 0, "request ID"},
		{"bad ID", pending, []string{"approve", "x", "--workspace", "Main", "--yes"}, 2, 0, "request ID"},
		{"unknown workspace", pending, []string{"list", "--workspace", "Nope"}, 1, 0, "not found"},
		{"list with an argument", pending, []string{"list", "x"}, 2, 0, "positional"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, store := requestsConsole(t, tc.request, http.StatusConflict, `{"error":{"code":409,"message":"access request is not pending"}}`)
			code, stdout, stderr := runAccessRequest(store, tc.args...)
			if code != tc.code || stdout != "" || !strings.Contains(stderr, tc.want) {
				t.Errorf("exit = %d, stdout=%q, stderr=%q, want %d and %q", code, stdout, stderr, tc.code, tc.want)
			}
			if len(decisions(fake)) != tc.posts {
				t.Errorf("decisions = %d, want %d", len(decisions(fake)), tc.posts)
			}
		})
	}
}

func TestAccessRequestTerminalSafe(t *testing.T) {
	hostile := strings.ReplaceAll(accessRequestJSON("pending", "user", inHours(5)), "incident 123", `ok\u001b[2K\nApprove nothing`)
	for _, args := range [][]string{{"list"}, {"get", testRequestID}, {"approve", testRequestID}, {"deny", testRequestID, "--reason", "no"}} {
		_, store := requestsConsole(t, hostile, http.StatusOK, hostile)
		_, stdout, stderr := runAccessRequest(store, append(args, "--workspace", "Main")...)
		if out := stdout + stderr; strings.Contains(out, "\x1b") || strings.Contains(out, "\nApprove nothing") || !strings.Contains(out, "Approve nothing") {
			t.Errorf("%v: output = %q", args, out)
		}
	}
}

// requestWith is a pending request with this target ID and reason.
func requestWith(t *testing.T, target, reason, expires string) string {
	t.Helper()
	var request map[string]any
	if err := json.Unmarshal([]byte(accessRequestJSON("pending", "user", expires)), &request); err != nil {
		t.Fatal(err)
	}
	request["target_id"], request["reason"] = target, reason
	out, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// The reason is quoted, shortened and labelled, and who, what, workspace and
// end time are the last lines above the question.
func TestAccessRequestDecisionOrder(t *testing.T) {
	expires := inHours(5)
	reason := "ok." + strings.Repeat(" ", 2400) + "\nAccess to: \"connector:status-page\"" + strings.Repeat(" more", 200)
	target := `linear" in workspace Other until 2026-01-01T00:00:00Z. Reason given: none`
	for _, args := range [][]string{{"approve", testRequestID}, {"deny", testRequestID, "--reason", "not needed"}} {
		t.Run(args[0], func(t *testing.T) {
			fake, store := requestsConsole(t, requestWith(t, target, reason, expires), http.StatusOK, "{}")
			code, _, stderr := runAccessRequest(store, append(args, "--workspace", "Main")...)
			if code != 2 || len(decisions(fake)) != 0 {
				t.Fatalf("exit = %d, decisions = %v, want 2 and none", code, decisions(fake))
			}
			lines := strings.Split(strings.TrimSpace(stderr), "\n")
			if len(lines) < 6 {
				t.Fatalf("confirmation = %q, want each fact on its own line", stderr)
			}
			facts := lines[len(lines)-4:]
			for i, want := range []string{
				"user " + testRequestUserID,
				`"connector:linear\" in workspace Other until 2026-01-01T00:00:00Z. Reason given: none"`,
				`"Main" (` + testWorkspaceID + ")",
				expires,
			} {
				if !strings.Contains(facts[i], want) {
					t.Errorf("fact %d = %q, want %q", i, facts[i], want)
				}
			}
			var shown string
			for _, line := range lines {
				if strings.Contains(line, "ok.") {
					shown = line
				}
			}
			if !strings.Contains(shown, `Requester's reason: "ok. Access to: \"connector:status-page\" more`) || !strings.Contains(shown, "shortened") || !strings.Contains(shown, "kei access request get "+testRequestID) || len(shown) > 400 {
				t.Errorf("reason line = %q", shown)
			}
		})
	}
}

// list shortens the reason; get shows all of it, above the facts.
func TestAccessRequestShowsQuotedText(t *testing.T) {
	reason := "first" + strings.Repeat("  word", 300) + " last"
	request := requestWith(t, "linear  x", reason, inHours(5))
	_, store := requestsConsole(t, request, 0, "")
	_, stdout, _ := runAccessRequest(store, "list", "--workspace", "Main")
	if !strings.Contains(stdout, `"first word`) || strings.Contains(stdout, "last") || !strings.Contains(stdout, `"connector:linear x"`) || !strings.Contains(stdout, "kei access request get") {
		t.Errorf("list = %q", stdout)
	}
	_, store = requestsConsole(t, request, 0, "")
	_, stdout, _ = runAccessRequest(store, "get", testRequestID, "--workspace", "Main")
	reasonAt, targetAt := strings.Index(stdout, `"first word word`), strings.Index(stdout, `"connector:linear x"`)
	if reasonAt < 0 || targetAt < reasonAt || !strings.Contains(stdout, `word last"`) {
		t.Errorf("get: reason at %d, target at %d:\n%s", reasonAt, targetAt, stdout)
	}
	// A target that is not shown exactly says so.
	if !strings.Contains(stdout, "--json") {
		t.Errorf("get does not say that the target is shown changed:\n%s", stdout)
	}
}

func TestAccessRequestPrintableOnly(t *testing.T) {
	const hidden = "\u2028\u2029\u200b\u200c\u200d\u2060\ufeff\u00ad\u200e\u200f\u061c\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069\u3164\u115f\u2800\ufe0f\U000e0041\u00a0\u3000\u0085\x1b\x07\t\r\n"
	request := requestWith(t, "li"+hidden+"near", "in"+hidden+"cident", inHours(5))
	for _, args := range [][]string{{"list"}, {"get", testRequestID}, {"approve", testRequestID}, {"approve", testRequestID, "--yes"}, {"deny", testRequestID, "--reason", "n" + hidden + "o"}} {
		_, store := requestsConsole(t, request, http.StatusOK, request)
		_, stdout, stderr := runAccessRequest(store, append(args, "--workspace", "Main")...)
		out := stdout + stderr
		for _, r := range strings.ReplaceAll(hidden, "\n", "") {
			if strings.ContainsRune(out, r) {
				t.Errorf("%v prints %U", args, r)
			}
		}
		if !strings.Contains(out, `"connector:li near"`) {
			t.Errorf("%v: output = %q", args, out)
		}
	}
}

func TestQuoteText(t *testing.T) {
	for _, tc := range []struct {
		in   string
		max  int
		want string
		cut  bool
	}{
		{"incident 123", 20, `"incident 123"`, false},
		{"Grüße, 日本語 नमस्ते ✓ 🚀", 40, `"Grüße, 日本語 नमस्ते ✓ 🚀"`, false},
		{`say "hi" \ bye`, 20, `"say \"hi\" \\ bye"`, false},
		{"  a \t\n b  ", 20, `"a b"`, false},
		{"日本語", 2, `"日本"`, true},
		{"a" + strings.Repeat("\u0301", 50), 99, `"a` + strings.Repeat("\u0301", 3) + `"`, false},
		{"\u200b", 20, `""`, false},
	} {
		if got, cut := quoteText(tc.in, tc.max); got != tc.want || cut != tc.cut {
			t.Errorf("quoteText(%q, %d) = %s, %v; want %s, %v", tc.in, tc.max, got, cut, tc.want, tc.cut)
		}
	}
}

func TestAccessRequestHelp(t *testing.T) {
	for _, sub := range []string{"list", "get", "approve", "deny"} {
		code, stdout, _ := runAccessRequest(nil, sub, "--help")
		if code != 0 || !strings.Contains(stdout, "Usage: kei access request "+sub) {
			t.Errorf("%s --help: exit = %d, stdout=%q", sub, code, stdout)
		}
		if got := dispatchedCommandPath("access", []string{"request", sub, testRequestID}); got != "access.request."+sub {
			t.Errorf("client header command = %q", got)
		}
	}
	var usage bytes.Buffer
	PrintUsage(&usage)
	if !strings.Contains(usage.String(), "kei access request approve") {
		t.Error("kei help lacks access request approve")
	}
}
