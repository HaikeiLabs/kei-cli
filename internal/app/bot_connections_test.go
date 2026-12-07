package app

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBotConnections(t *testing.T) {
	const id = "12345678-1234-1234-1234-123456789012"
	const forbidden = `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"only the installation's owner can turn on their connections"}}`
	for name, tc := range map[string]struct {
		args        []string
		answer      string
		interactive bool
		status      int
		body        string
		wantCode    int
		wantCall    string // the custom method called, or "" for no request
		wantOut     string
		wantErr     string
	}{
		"enable after yes":           {[]string{"enable", "--installation", id}, "y\n", true, 200, `{"owner_connections":{"enabled":true}}`, 0, "enableOwnerConnections", "can now use your connected accounts", "Anyone who has its credential"},
		"enable after no":            {[]string{"enable", "--installation", id}, "n\n", true, 200, "", 1, "", "", "nothing changed"},
		"enable after empty answer":  {[]string{"enable", "--installation", id}, "\n", true, 200, "", 1, "", "", "nothing changed"},
		"enable without a terminal":  {[]string{"enable", "--installation", id}, "y\n", false, 200, "", 2, "", "", "run it yourself in a terminal"},
		"enable has no --yes":        {[]string{"enable", "--installation", id, "--yes"}, "y\n", true, 200, "", 2, "", "", "flag provided but not defined"},
		"enable by someone else":     {[]string{"enable", "--installation", id}, "y\n", true, 403, forbidden, 1, "enableOwnerConnections", "", "only the installation's owner"},
		"enable not confirmed by it": {[]string{"enable", "--installation", id}, "y\n", true, 200, `{"owner_connections":{"enabled":false}}`, 1, "enableOwnerConnections", "", "unexpected answer"},
		"disable needs no terminal":  {[]string{"disable", "--installation", id}, "", false, 200, `{"owner_connections":{"enabled":false}}`, 0, "disableOwnerConnections", "can no longer use", ""},
		"missing installation":       {[]string{"disable"}, "", false, 200, "", 2, "", "", "missing required flag --installation"},
		"installation is not an id":  {[]string{"disable", "--installation", "../x"}, "", false, 200, "", 2, "", "", "must be a UUID"},
	} {
		t.Run(name, func(t *testing.T) {
			var calls []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.Method+" "+r.URL.Path)
				if r.Header.Get("Authorization") != "Bearer "+testCLIToken {
					t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			t.Setenv("KEI_WEB_URL", server.URL)
			var stdout, stderr bytes.Buffer
			code := runBotConnections(tc.args, &stdout, &stderr, strings.NewReader(tc.answer), tc.interactive, server.Client(), &memoryCredentialStore{server: server.URL, token: testCLIToken})
			if code != tc.wantCode || !strings.Contains(stdout.String(), tc.wantOut) || !strings.Contains(stderr.String(), tc.wantErr) {
				t.Errorf("code = %d, want %d\nstdout: %s\nstderr: %s", code, tc.wantCode, stdout.String(), stderr.String())
			}
			want := ""
			if tc.wantCall != "" {
				want = "POST /api/v1/organizations/org-1/runtime-installations/" + id + ":" + tc.wantCall
			}
			if strings.Join(calls, ",") != want {
				t.Errorf("calls = %q, want %q", calls, want)
			}
		})
	}
}

func TestBotStatusShowsOwnerConnections(t *testing.T) {
	const id = "12345678-1234-1234-1234-123456789012"
	for body, want := range map[string]string{
		`{"id":"` + id + `","status":"active","owner_connections":{"enabled":false}}`:                                                        `"owner_connections":{"enabled":false}`,
		`{"id":"` + id + `","status":"active","owner_connections":{"enabled":true,"enabled_by":"u-1","enable_time":"2026-01-02T03:04:05Z"}}`: `"owner_connections":{"enabled":true,"enabled_by":"u-1","enable_time":"2026-01-02T03:04:05Z"}`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }))
		t.Setenv("KEI_WEB_URL", server.URL)
		var stdout, stderr bytes.Buffer
		if code := runBotStatusCommand([]string{"--installation", id}, &stdout, &stderr, server.Client(), &memoryCredentialStore{server: server.URL, token: testCLIToken}); code != 0 || !strings.Contains(stdout.String(), want) {
			t.Errorf("code = %d, stdout = %s, stderr = %s; want %s", code, stdout.String(), stderr.String(), want)
		}
		server.Close()
	}
}
