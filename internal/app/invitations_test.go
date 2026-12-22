package app

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// testInvitationMarker is a fake invitation token. Every invitation test
// plants it in the fake API responses and asserts it never reaches stdout or
// stderr: the invitation token is the secret capability to join the org, so
// the CLI must not print it in any mode or error path (HAI-1454).
const testInvitationMarker = "MARKERtoken0123456789abcdef"

func newInvitationsServer(t *testing.T, respond func(w http.ResponseWriter, r *http.Request)) (*httptest.Server, *memoryCredentialStore) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respond(w, r)
	}))
	t.Cleanup(server.Close)
	t.Setenv("KEI_WEB_URL", server.URL)
	t.Setenv("KEI_WORKSPACE", "")
	t.Setenv("KEI_WORKSPACE_ID", "")
	return server, &memoryCredentialStore{server: server.URL, token: testToken("org-1")}
}

// invitationsListResponse is the catalog's GET /api/v1/invitations body with
// the marker token planted in every row.
const invitationsListResponse = `[
	{"id":"11111111-1111-1111-1111-111111111111","org_id":"org-1","email":"pending@example.com","role":"member","token":"` + testInvitationMarker + `","status":"pending","workspace_id":"` + testWorkspaceID + `","created_at":"2026-12-10T10:00:00Z","expires_at":"2026-12-17T10:00:00Z"},
	{"id":"22222222-2222-2222-2222-222222222222","org_id":"org-1","email":"accepted@example.com","role":"admin","token":"` + testInvitationMarker + `","status":"accepted","created_at":"2026-12-09T10:00:00Z","expires_at":"2026-12-16T10:00:00Z"}
]`

func requireInvitationsList(t *testing.T, r *http.Request) {
	t.Helper()
	requireBearer(t, r)
	if r.Method != http.MethodGet || r.URL.Path != "/api/v1/invitations" {
		t.Fatalf("request = %s %s", r.Method, r.URL.Path)
	}
	if got := r.URL.Query().Get("org_id"); got != "org-1" {
		t.Fatalf("list org_id = %q, want org-1", got)
	}
}

func TestInvitationsListShowsSafeFields(t *testing.T) {
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireInvitationsList(t, r)
		_, _ = w.Write([]byte(invitationsListResponse))
	})
	var stdout, stderr bytes.Buffer
	if code := runInvitationsCommand([]string{"list"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	out := stdout.String() + stderr.String()
	if strings.Contains(out, testInvitationMarker) {
		t.Fatalf("list printed the invitation token: %q", out)
	}
	for _, want := range []string{"pending@example.com", "accepted@example.com", "member", "admin", "pending", "accepted", testWorkspaceID, "2026-12-17T10:00:00Z", "11111111-1111-1111-1111-111111111111"} {
		if !strings.Contains(out, want) {
			t.Fatalf("list output missing %q: %q", want, out)
		}
	}
}

func TestInvitationsListJSONHasNoToken(t *testing.T) {
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireInvitationsList(t, r)
		_, _ = w.Write([]byte(invitationsListResponse))
	})
	var stdout, stderr bytes.Buffer
	if code := runInvitationsCommand([]string{"list", "--json"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	out := stdout.String() + stderr.String()
	if strings.Contains(out, testInvitationMarker) {
		t.Fatalf("list --json printed the invitation token: %q", out)
	}
	if strings.Contains(out, "\"token\"") {
		t.Fatalf("list --json printed a token field: %q", out)
	}
	for _, want := range []string{"\"email\":\"pending@example.com\"", "\"status\":\"pending\"", "\"workspace_id\":\"" + testWorkspaceID + "\"", "\"expires_at\":\"2026-12-17T10:00:00Z\"", "\"id\":\"11111111-1111-1111-1111-111111111111\""} {
		if !strings.Contains(out, want) {
			t.Fatalf("list --json missing %q: %q", want, out)
		}
	}
}

func TestInvitationsRevokeRedactsTokenOnFailedDelete(t *testing.T) {
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/invitations":
			requireInvitationsList(t, r)
			_, _ = w.Write([]byte(invitationsListResponse))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/invitations/"+testInvitationMarker:
			// Echo the request URL in the error body, the way a proxy or
			// gateway error page could: the failed-DELETE message must not
			// surface the token from the URL.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"code":502,"reason":"UPSTREAM","message":"upstream refused ` + r.URL.String() + `"}}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runInvitationsCommand([]string{"revoke", "pending@example.com", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code == 0 {
		t.Fatalf("revoke against a failing DELETE exit=0, want nonzero")
	}
	out := stdout.String() + stderr.String()
	if strings.Contains(out, testInvitationMarker) {
		t.Fatalf("failed revoke printed the invitation token: %q", out)
	}
}

func TestInvitationsRevokeMatchesEmailCaseInsensitively(t *testing.T) {
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/invitations":
			requireInvitationsList(t, r)
			_, _ = w.Write([]byte(invitationsListResponse))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/invitations/"+testInvitationMarker:
			_, _ = w.Write([]byte(`{"status":"deleted"}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runInvitationsCommand([]string{"revoke", "PENDING@Example.com", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	out := stdout.String() + stderr.String()
	if strings.Contains(out, testInvitationMarker) {
		t.Fatalf("revoke printed the invitation token: %q", out)
	}
	if !strings.Contains(out, "pending@example.com") {
		t.Fatalf("revoke output missing the email: %q", out)
	}
}

func TestInvitationsRevokeRequiresConfirmation(t *testing.T) {
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			t.Errorf("DELETE issued without confirmation: %s", r.URL.String())
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		requireInvitationsList(t, r)
		_, _ = w.Write([]byte(invitationsListResponse))
	})
	var stdout, stderr bytes.Buffer
	// stdin is not a terminal, so the command must refuse without --yes.
	if code := runInvitationsCommand([]string{"revoke", "pending@example.com"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 2 {
		t.Fatalf("exit=%d want 2 stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "pending@example.com") || !strings.Contains(stderr.String(), "--yes") {
		t.Fatalf("confirmation prompt = %q", stderr.String())
	}
}

func TestInvitationsRevokeNoPendingMatch(t *testing.T) {
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireInvitationsList(t, r)
		_, _ = w.Write([]byte(invitationsListResponse))
	})
	var stdout, stderr bytes.Buffer
	if code := runInvitationsCommand([]string{"revoke", "nobody@example.com", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d want 1 stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "no pending invitation for \"nobody@example.com\"") {
		t.Fatalf("error = %q", stderr.String())
	}
}

func TestInvitationsRevokeOnlyConsidersPending(t *testing.T) {
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireInvitationsList(t, r)
		_, _ = w.Write([]byte(invitationsListResponse))
	})
	var stdout, stderr bytes.Buffer
	if code := runInvitationsCommand([]string{"revoke", "accepted@example.com", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d want 1 stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "no pending invitation for \"accepted@example.com\"") {
		t.Fatalf("error = %q", stderr.String())
	}
}

func TestInvitationsRevokeAmbiguousEmailListsIDsWithoutTokens(t *testing.T) {
	list := `[
		{"id":"33333333-3333-3333-3333-333333333333","org_id":"org-1","email":"dup@example.com","role":"member","token":"` + testInvitationMarker + `","status":"pending","created_at":"2026-12-10T10:00:00Z","expires_at":"2026-12-17T10:00:00Z"},
		{"id":"44444444-4444-4444-4444-444444444444","org_id":"org-1","email":"dup@example.com","role":"admin","token":"` + testInvitationMarker + `","status":"pending","created_at":"2026-12-11T10:00:00Z","expires_at":"2026-12-18T10:00:00Z"}
	]`
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			t.Errorf("DELETE issued for an ambiguous email: %s", r.URL.String())
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		requireInvitationsList(t, r)
		_, _ = w.Write([]byte(list))
	})
	var stdout, stderr bytes.Buffer
	if code := runInvitationsCommand([]string{"revoke", "DUP@example.com", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d want 1 stderr=%s", code, stderr.String())
	}
	out := stdout.String() + stderr.String()
	if strings.Contains(out, testInvitationMarker) {
		t.Fatalf("ambiguous revoke printed the invitation token: %q", out)
	}
	for _, want := range []string{"33333333-3333-3333-3333-333333333333", "44444444-4444-4444-4444-444444444444", "dup@example.com"} {
		if !strings.Contains(out, want) {
			t.Fatalf("ambiguous output missing %q: %q", want, out)
		}
	}
}

func TestInvitationsRevokeAmbiguousWithoutIDsStops(t *testing.T) {
	list := `[
		{"id":"","org_id":"org-1","email":"dup@example.com","role":"member","token":"` + testInvitationMarker + `","status":"pending","created_at":"2026-12-10T10:00:00Z","expires_at":"2026-12-17T10:00:00Z"},
		{"id":"","org_id":"org-1","email":"dup@example.com","role":"member","token":"` + testInvitationMarker + `2","status":"pending","created_at":"2026-12-11T10:00:00Z","expires_at":"2026-12-18T10:00:00Z"}
	]`
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			t.Errorf("DELETE issued for an ambiguous email without IDs: %s", r.URL.String())
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		requireInvitationsList(t, r)
		_, _ = w.Write([]byte(list))
	})
	var stdout, stderr bytes.Buffer
	if code := runInvitationsCommand([]string{"revoke", "dup@example.com", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d want 1 stderr=%s", code, stderr.String())
	}
	out := stdout.String() + stderr.String()
	if strings.Contains(out, testInvitationMarker) {
		t.Fatalf("ambiguous revoke printed the invitation token: %q", out)
	}
	if !strings.Contains(strings.ToLower(out), "invitation id") {
		t.Fatalf("ambiguous-without-IDs message = %q", out)
	}
}

func TestInvitationsRevokeByInvitationID(t *testing.T) {
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/invitations":
			requireInvitationsList(t, r)
			_, _ = w.Write([]byte(invitationsListResponse))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/invitations/"+testInvitationMarker:
			_, _ = w.Write([]byte(`{"status":"deleted"}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runInvitationsCommand([]string{"revoke", "11111111-1111-1111-1111-111111111111", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	out := stdout.String() + stderr.String()
	if strings.Contains(out, testInvitationMarker) {
		t.Fatalf("revoke printed the invitation token: %q", out)
	}
}

func TestInvitationsRevokeRedactsTokenOnTransportError(t *testing.T) {
	_, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireInvitationsList(t, r)
		_, _ = w.Write([]byte(invitationsListResponse))
	})
	// A transport that fails the DELETE the way the net/http client does:
	// the error message quotes the full request URL, token included.
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodDelete {
			return nil, &url.Error{Op: "Delete", URL: req.URL.String(), Err: errors.New("connection refused")}
		}
		return http.DefaultTransport.RoundTrip(req)
	})}
	var stdout, stderr bytes.Buffer
	if code := runInvitationsCommand([]string{"revoke", "pending@example.com", "--yes"}, &stdout, &stderr, strings.NewReader(""), client, store); code != 1 {
		t.Fatalf("exit=%d want 1 stderr=%s", code, stderr.String())
	}
	out := stdout.String() + stderr.String()
	if strings.Contains(out, testInvitationMarker) {
		t.Fatalf("transport error printed the invitation token: %q", out)
	}
	if !strings.Contains(out, "<redacted>") {
		t.Fatalf("transport error did not redact the URL: %q", out)
	}
}

func TestInvitationsListEmpty(t *testing.T) {
	for _, body := range []string{"[]", "null"} {
		server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
			requireInvitationsList(t, r)
			_, _ = w.Write([]byte(body))
		})
		var stdout, stderr bytes.Buffer
		if code := runInvitationsCommand([]string{"list"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
			t.Fatalf("list body %s: exit=%d stderr=%s", body, code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "No invitations.") {
			t.Fatalf("list body %s: stdout = %q", body, stdout.String())
		}

		server, store = newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
			requireInvitationsList(t, r)
			_, _ = w.Write([]byte(body))
		})
		stdout.Reset()
		stderr.Reset()
		if code := runInvitationsCommand([]string{"list", "--json"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
			t.Fatalf("list --json body %s: exit=%d stderr=%s", body, code, stderr.String())
		}
		if strings.TrimSpace(stdout.String()) != "[]" {
			t.Fatalf("list --json body %s: stdout = %q", body, stdout.String())
		}
	}
}

func TestInvitationsRevokeBlankArgument(t *testing.T) {
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("request sent for a blank argument: %s %s", r.Method, r.URL.String())
		w.WriteHeader(http.StatusInternalServerError)
	})
	for _, arg := range []string{"", "   ", "\t"} {
		var stdout, stderr bytes.Buffer
		if code := runInvitationsCommand([]string{"revoke", arg, "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 2 {
			t.Fatalf("revoke %q: exit=%d want 2 stderr=%s", arg, code, stderr.String())
		}
		out := stdout.String() + stderr.String()
		if !strings.Contains(out, "non-blank") {
			t.Fatalf("revoke %q: message = %q", arg, out)
		}
	}
}

func TestInvitationsHelpUsageLines(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runInvitationsCommand([]string{"list", "--help"}, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, &memoryCredentialStore{}); code != 0 {
		t.Fatalf("list --help exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Usage: kei invitations list [flags]") {
		t.Fatalf("list help = %q", stdout.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := runInvitationsCommand([]string{"revoke", "--help"}, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, &memoryCredentialStore{}); code != 0 {
		t.Fatalf("revoke --help exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Usage: kei invitations revoke EMAIL|INVITATION_ID [flags]") {
		t.Fatalf("revoke help = %q", stdout.String())
	}
}

func TestInvitationsUsageErrorsExit2(t *testing.T) {
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("request sent for a usage error: %s %s", r.Method, r.URL.String())
		w.WriteHeader(http.StatusInternalServerError)
	})
	cases := [][]string{
		{"list", "extra-argument"},
		{"revoke"},
		{"revoke", "a@example.com", "b@example.com", "--yes"},
	}
	for _, args := range cases {
		var stdout, stderr bytes.Buffer
		if code := runInvitationsCommand(args, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 2 {
			t.Fatalf("%v: exit=%d want 2 stderr=%s", args, code, stderr.String())
		}
	}
}

func TestInvitationsRevokeRedactsPathEscapedToken(t *testing.T) {
	// A token the catalog could never send, with characters url.PathEscape
	// rewrites, so the escaped DELETE URL differs from the raw token.
	const tricky = "tok/en@exa mple+&=pair"
	list := `[{
		"id":"55555555-5555-5555-5555-555555555555","org_id":"org-1","email":"tricky@example.com","role":"member",
		"token":"` + tricky + `","status":"pending","created_at":"2026-12-10T10:00:00Z","expires_at":"2026-12-17T10:00:00Z"
	}]`
	_, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireInvitationsList(t, r)
		_, _ = w.Write([]byte(list))
	})
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodDelete {
			return nil, &url.Error{Op: "Delete", URL: req.URL.String(), Err: errors.New("connection refused")}
		}
		return http.DefaultTransport.RoundTrip(req)
	})}
	var stdout, stderr bytes.Buffer
	if code := runInvitationsCommand([]string{"revoke", "tricky@example.com", "--yes"}, &stdout, &stderr, strings.NewReader(""), client, store); code != 1 {
		t.Fatalf("exit=%d want 1 stderr=%s", code, stderr.String())
	}
	out := stdout.String() + stderr.String()
	if strings.Contains(out, tricky) {
		t.Fatalf("transport error printed the raw token: %q", out)
	}
	if escaped := url.PathEscape(tricky); strings.Contains(out, escaped) {
		t.Fatalf("transport error printed the path-escaped token %q: %q", escaped, out)
	}
	if !strings.Contains(out, "<redacted>") {
		t.Fatalf("transport error did not redact the URL: %q", out)
	}
}

func TestInvitationsRevokeJSONRebuildsSafeFields(t *testing.T) {
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/invitations":
			requireInvitationsList(t, r)
			_, _ = w.Write([]byte(invitationsListResponse))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/invitations/"+testInvitationMarker:
			_, _ = w.Write([]byte(`{"status":"deleted"}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	})
	var stdout, stderr bytes.Buffer
	if code := runInvitationsCommand([]string{"revoke", "pending@example.com", "--yes", "--json"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	out := stdout.String() + stderr.String()
	if strings.Contains(out, testInvitationMarker) {
		t.Fatalf("revoke --json printed the invitation token: %q", out)
	}
	for _, want := range []string{"\"status\":\"deleted\"", "\"email\":\"pending@example.com\"", "\"id\":\"11111111-1111-1111-1111-111111111111\""} {
		if !strings.Contains(out, want) {
			t.Fatalf("revoke --json missing %q: %q", want, out)
		}
	}
}

func TestInvitationsListAPIError(t *testing.T) {
	server, store := newInvitationsServer(t, func(w http.ResponseWriter, r *http.Request) {
		requireInvitationsList(t, r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":403,"reason":"PERMISSION_DENIED","message":"only org owners and admins may list invitations"}}`))
	})
	var stdout, stderr bytes.Buffer
	if code := runInvitationsCommand([]string{"list"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store); code != 1 {
		t.Fatalf("exit=%d want 1 stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "only org owners and admins may list invitations") {
		t.Fatalf("error = %q", stderr.String())
	}
}

func TestInvitationsGroupHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runInvitationsCommand([]string{}, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, &memoryCredentialStore{}); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "\n  list ") || !strings.Contains(stdout.String(), "\n  revoke ") {
		t.Fatalf("group help = %q", stdout.String())
	}
}
