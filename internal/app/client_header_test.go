package app

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// writeHarnessConfig writes the runtime config Main's harness commands load.
func writeHarnessConfig(t *testing.T, path, controlPlaneURL string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	body := "control_plane_url: " + controlPlaneURL + "\nruntime_token: test-token\nharness_url: " + controlPlaneURL + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestMainHarnessSyncSendsXKeiClient checks the real Main wiring: every
// control-plane request from `kei harness sync --dry-run` carries the client
// header, with the dispatched subcommand path and no flags or values.
func TestMainHarnessSyncSendsXKeiClient(t *testing.T) {
	tests := []struct {
		name    string
		version string
		want    string
	}{
		{"build version", "v1.2.3", "kei-cli/v1.2.3; cmd=harness.sync"},
		{"unset version", "", "kei-cli/dev; cmd=harness.sync"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)

			var mu sync.Mutex
			var headers []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				headers = append(headers, r.Header.Get("X-Kei-Client"))
				mu.Unlock()
				if r.URL.Path == "/api/v1/runtime/whoami" {
					_, _ = w.Write([]byte(`{"id":"runtime-id","org_id":"org-id","platform":"cli"}`))
					return
				}
				http.Error(w, "bundle unavailable", http.StatusInternalServerError)
			}))
			defer server.Close()
			t.Setenv("KEI_WEB_URL", server.URL)
			writeHarnessConfig(t, filepath.Join(home, ".config", "kei.yaml"), server.URL)

			var stdout, stderr bytes.Buffer
			Main(tt.version, "harness", []string{"sync", "--dry-run"}, &stdout, &stderr, strings.NewReader(""))

			mu.Lock()
			defer mu.Unlock()
			if len(headers) == 0 {
				t.Fatalf("no control-plane request was made; stderr=%s", stderr.String())
			}
			for i, got := range headers {
				if got != tt.want {
					t.Fatalf("request %d X-Kei-Client = %q, want %q; stderr=%s", i, got, tt.want, stderr.String())
				}
			}
		})
	}
}

func TestDispatchedCommandPathNeverCarriesArguments(t *testing.T) {
	tests := []struct {
		command string
		args    []string
		want    string
	}{
		{"harness", []string{"sync", "--dry-run"}, "harness.sync"},
		{"groups", []string{"members", "add", "11111111-1111-1111-1111-111111111111", "--workspace", "Main"}, "groups.members.add"},
		{"users", []string{"get", "22222222-2222-2222-2222-222222222222"}, "users.get"},
		{"connectors", []string{"update", "33333333-3333-3333-3333-333333333333", "--workspace", "Main"}, "connectors.update"},
		{"credential-store", []string{"delete", "--workspace", "Main"}, "credential-store.delete"},
		{"invitations", []string{"list", "--json"}, "invitations.list"},
		{"invitations", []string{"revoke", "user@example.com", "--yes"}, "invitations.revoke"},
		{"bot", []string{"init", "--platform", "cli", "--name", "My Bot"}, "bot.init"},
		{"skills", []string{"status"}, "skills.status"},
		{"login", []string{"--no-browser"}, "login"},
	}
	for _, tt := range tests {
		if got := dispatchedCommandPath(tt.command, tt.args); got != tt.want {
			t.Errorf("dispatchedCommandPath(%q, %q) = %q, want %q", tt.command, tt.args, got, tt.want)
		}
	}
	if got := clientHeaderValue("", "harness.sync"); got != "kei-cli/dev; cmd=harness.sync" {
		t.Errorf("unset version header = %q", got)
	}
}

// TestMainSkillsStatusDoesNotSendXKeiClientToGitHub checks that a request to
// a non-Kei host (the GitHub contents API used by skills status) does not
// carry the control-plane header.
func TestMainSkillsStatusDoesNotSendXKeiClientToGitHub(t *testing.T) {
	home := skillsHome(t)
	t.Chdir(t.TempDir())

	var mu sync.Mutex
	var headers []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		headers = append(headers, r.Header.Get("X-Kei-Client"))
		mu.Unlock()
		_, _ = w.Write([]byte(`[]`))
	}))
	defer server.Close()
	haikeiSkillsAPI(t, server)
	writeSkillsLock(t, filepath.Join(home, ".agents", ".skill-lock.json"), map[string]map[string]string{
		"haikei": haikeiLockEntry("old-hash"),
	})

	var stdout, stderr bytes.Buffer
	if code := Main("v1.2.3", "skills", []string{"status"}, &stdout, &stderr, strings.NewReader("")); code != 0 {
		t.Fatalf("skills status exit=%d stderr=%s", code, stderr.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(headers) == 0 {
		t.Fatal("skills status made no upstream request")
	}
	for i, got := range headers {
		if got != "" {
			t.Fatalf("request %d to non-Kei host carried X-Kei-Client = %q", i, got)
		}
	}
}

// TestTransportExpiredCLILogin401 pins the shared-client behavior behind
// HAI-1440: a 401 to a Bearer-authenticated request on a CLI control-plane
// host is a rejected login, so the transport returns the typed expired-login
// error and every command tells the operator to run kei login. A 401 on an
// unauthenticated request, on a runtime control-plane host (runtime token,
// not the CLI login), or any non-401 answer passes through unchanged.
func TestTransportExpiredCLILogin401(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	newTestClient := func() *http.Client {
		return newHTTPClient("1.2.3", "feedback", 5*time.Second)
	}

	t.Run("bearer request to a CLI host is the typed expired-login error", func(t *testing.T) {
		t.Setenv("KEI_WEB_URL", server.URL)
		req, err := http.NewRequest(http.MethodGet, server.URL+"/api/v1/organizations/x/audit-encryption-keys", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer cli-session-token")
		resp, err := newTestClient().Do(req)
		if err == nil {
			t.Fatalf("401 on a CLI bearer request passed through: status %d", resp.StatusCode)
		}
		var expired *expiredLoginError
		if !errors.As(err, &expired) {
			t.Fatalf("error = %v, want an *expiredLoginError", err)
		}
		if expired.StatusCode != http.StatusUnauthorized {
			t.Fatalf("StatusCode = %d, want %d", expired.StatusCode, http.StatusUnauthorized)
		}
		if !strings.Contains(err.Error(), "your kei login has expired or was revoked") || !strings.Contains(err.Error(), "kei login") {
			t.Fatalf("message = %q, want the expired-login guidance", err.Error())
		}
	})

	t.Run("401 without a login token passes through", func(t *testing.T) {
		t.Setenv("KEI_WEB_URL", server.URL)
		req, err := http.NewRequest(http.MethodGet, server.URL+"/api/v1/deviceAuthorizations", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := newTestClient().Do(req)
		if err != nil {
			t.Fatalf("unauthenticated 401 must pass through, got error: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", resp.StatusCode)
		}
	})

	t.Run("401 to a runtime control-plane host passes through", func(t *testing.T) {
		t.Setenv("KEI_WEB_URL", server.URL)
		t.Setenv("KEI_RUNTIME_CONTROL_PLANE_URL", server.URL)
		req, err := http.NewRequest(http.MethodGet, server.URL+"/api/v1/runtime/whoami", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer runtime-token")
		resp, err := newTestClient().Do(req)
		if err != nil {
			t.Fatalf("runtime-token 401 must pass through, got error: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", resp.StatusCode)
		}
	})

	t.Run("non-401 answers pass through unchanged", func(t *testing.T) {
		okServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":7,"message":"no"}}`))
		}))
		defer okServer.Close()
		t.Setenv("KEI_WEB_URL", okServer.URL)
		req, err := http.NewRequest(http.MethodGet, okServer.URL+"/api/v1/anything", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer cli-session-token")
		resp, err := newTestClient().Do(req)
		if err != nil {
			t.Fatalf("non-401 answer must pass through, got error: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", resp.StatusCode)
		}
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != `{"error":{"code":7,"message":"no"}}` {
			t.Fatalf("body = %q, want the untouched 403 body", body)
		}
	})
}
