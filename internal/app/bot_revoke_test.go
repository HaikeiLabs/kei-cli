package app

import (
	"bytes"
	"encoding/base64"
	"io"
	"net/http"

	"strings"
	"testing"
)

type botLifecycleTransport func(*http.Request) (*http.Response, error)

func (f botLifecycleTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBotLifecycleCommands(t *testing.T) {
	for _, action := range []string{"revoke", "disable"} {
		t.Run(action, func(t *testing.T) {
			calls := 0
			status := http.StatusNoContent
			client := &http.Client{Transport: botLifecycleTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != http.MethodPost || r.URL.RequestURI() != "/api/v1/organizations/org-1/runtime-installations/"+updateInstallationID+":"+action {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.RequestURI())
				}
				var body []byte
				if r.Body != nil {
					body, _ = io.ReadAll(r.Body)
				}
				if len(body) != 0 {
					t.Errorf("unexpected body: %q", body)
				}
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
			})}
			t.Setenv("KEI_WEB_URL", "https://example.invalid")
			payload := base64.RawURLEncoding.EncodeToString([]byte(`{"org_id":"org-1"}`))
			store := &memoryCredentialStore{server: "https://example.invalid", token: "header." + payload + ".signature"}
			run := func(args ...string) (int, string, string) {
				var out, err bytes.Buffer
				code := runBotCommand(append([]string{action}, args...), &out, &err, strings.NewReader("yes\n"), client, store)
				return code, out.String(), err.String()
			}
			code, _, stderr := run(updateInstallationID)
			if code != 2 || calls != 0 || !strings.Contains(stderr, "--yes") {
				t.Errorf("confirmation: code=%d calls=%d stderr=%q", code, calls, stderr)
			}
			code, out, stderr := run(updateInstallationID, "--yes")
			if code != 0 || calls != 1 || !strings.Contains(out, "token") || !strings.Contains(out, "immediately") {
				t.Errorf("success: code=%d calls=%d stdout=%q stderr=%q", code, calls, out, stderr)
			}
			code, out, stderr = run("--installation", updateInstallationID, "--yes", "--json", "--workspace", "example")
			if code != 0 || calls != 2 || !strings.Contains(out, `"status"`) {
				t.Errorf("json: code=%d calls=%d stdout=%q stderr=%q", code, calls, out, stderr)
			}
			for _, tc := range []struct {
				status int
				want   string
			}{{404, "not found"}, {403, "admin"}} {
				status = tc.status
				code, _, stderr = run(updateInstallationID, "--yes")
				if code != 1 || !strings.Contains(strings.ToLower(stderr), tc.want) {
					t.Errorf("status=%d code=%d stderr=%q", status, code, stderr)
				}
			}
		})
	}
}
