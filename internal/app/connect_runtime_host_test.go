package app

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	connectTestInstallationID = "11111111-1111-1111-1111-111111111111"
	connectTestAgentID        = "22222222-2222-2222-2222-222222222222"
	connectTestRuntimeToken   = "runtime-secret"
)

// connectHosts answers kei connect without a network. The login host serves the
// organization API and, like the hosted one, answers 401 on runtime paths
// unless it is also the runtime host. Any other host fails the test.
type connectHosts struct {
	t           *testing.T
	loginHost   string
	runtimeHost string
	requests    []string // "METHOD host/path"
	tokenHosts  map[string]bool
}

func (h *connectHosts) RoundTrip(r *http.Request) (*http.Response, error) {
	h.requests = append(h.requests, r.Method+" "+r.URL.Host+r.URL.Path)
	runtimePath := strings.HasPrefix(r.URL.Path, "/api/v1/runtime/")
	auth := r.Header.Get("Authorization")
	if strings.Contains(auth, connectTestRuntimeToken) {
		h.tokenHosts[r.URL.Host] = true
	}

	const org = "/api/v1/organizations/org-1"
	status, body := http.StatusOK, ""
	switch {
	case r.URL.Host != h.loginHost && r.URL.Host != h.runtimeHost:
		h.t.Errorf("request to unexpected host: %s %s", r.Method, r.URL)
		status = http.StatusTeapot
	case runtimePath && (r.URL.Host != h.runtimeHost || auth != "Bearer "+connectTestRuntimeToken):
		status = http.StatusUnauthorized
	case r.URL.Path == "/api/v1/runtime/whoami":
		body = `{"id":"` + connectTestInstallationID + `","org_id":"org-1","platform":"cli"}`
	case r.URL.Host != h.loginHost || auth != "Bearer "+testCLIToken:
		h.t.Errorf("organization call without the login or on the wrong host: %s %s", r.Method, r.URL)
		status = http.StatusTeapot
	case r.URL.Path == org:
		body = `{"id":"org-1","name":"Acme Corp"}`
	case r.URL.Path == org+"/workspaces":
		body = `[{"id":"` + testWorkspaceID + `","name":"Main","is_default":true}]`
	case r.URL.Path == org+"/workspaces/"+testWorkspaceID+"/transcript-settings":
		body = `{"state":"disabled"}`
	case r.Method == http.MethodPost && r.URL.Path == org+"/runtime-installations":
		status, body = http.StatusCreated, `{"id":"`+connectTestInstallationID+`","platform":"cli","status":"pending"}`
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":issueCredential"):
		body = `{"runtime_token":"` + connectTestRuntimeToken + `"}`
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/agents"):
		body = `[{"agent_id":"` + connectTestAgentID + `","is_default":true}]`
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/harnesses"):
		status, body = http.StatusCreated, `{"kind":"custom","agent_id":"`+connectTestAgentID+`","agent_name":"default"}`
	default:
		h.t.Errorf("unexpected request %s %s", r.Method, r.URL)
		status = http.StatusTeapot
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    r,
	}, nil
}

// newConnectHosts points kei connect at loginURL ("" is the built-in default)
// and a fresh home directory. It returns the fake hosts and the config path.
func newConnectHosts(t *testing.T, loginURL, runtimeURL string) (*connectHosts, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("KEI_WEB_URL", loginURL)
	t.Setenv("KEI_WORKSPACE", "")
	t.Setenv("KEI_WORKSPACE_ID", "")
	// connect does not read this variable; a request there fails the test.
	t.Setenv("KEI_RUNTIME_CONTROL_PLANE_URL", "https://unused.example.test")
	host := func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return u.Host
	}
	return &connectHosts{
		t:           t,
		loginHost:   host(keiWebURL()),
		runtimeHost: host(runtimeURL),
		tokenHosts:  map[string]bool{},
	}, filepath.Join(home, ".config", "kei.yaml")
}

// connect runs kei connect pi, the harness that also makes a runtime call
// after setup, with every step that talks to Kei over HTTP being the real one.
func (h *connectHosts) connect() {
	h.t.Helper()
	baseURL, err := normalizedKeiWebURL(keiWebURL())
	if err != nil {
		h.t.Fatal(err)
	}
	steps := recordingConnectSteps(&[]string{})
	steps.initInstallation = connectInitInstallation
	steps.issueCredential = connectIssueCredential
	steps.setup = connectSetup
	steps.addHarness = connectAddHarness
	var stdout, stderr bytes.Buffer
	store := &memoryCredentialStore{server: baseURL, token: testCLIToken}
	if code := runConnectCommand([]string{"pi", "--yes"}, &stdout, &stderr, strings.NewReader(""), &http.Client{Transport: h}, store, steps); code != 0 {
		h.t.Fatalf("exit = %d stderr=%s", code, stderr.String())
	}
}

func TestConnectSavesTheRuntimeHost(t *testing.T) {
	for _, tc := range []struct {
		name, loginURL, want string
	}{
		{"default login host", "", defaultRuntimeControlPlaneURL},
		{"default login host set explicitly", defaultKeiWebURL, defaultRuntimeControlPlaneURL},
		{"trailing slash", defaultKeiWebURL + "/", defaultRuntimeControlPlaneURL},
		{"upper case", "https://API.haikeilabs.com", defaultRuntimeControlPlaneURL},
		{"custom login host", "https://kei.example.test", "https://kei.example.test"},
		{"custom login host with a port", "https://kei.example.test:8443/", "https://kei.example.test:8443"},
		{"default host as a prefix", defaultKeiWebURL + ".example.test", defaultKeiWebURL + ".example.test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hosts, configPath := newConnectHosts(t, tc.loginURL, tc.want)
			hosts.connect()
			config, err := loadRuntimeConfig(configPath)
			if err != nil {
				t.Fatal(err)
			}
			if config.ControlPlaneURL != tc.want || config.RuntimeToken != connectTestRuntimeToken {
				t.Fatalf("saved control-plane URL = %q, token saved = %v; want %q with the new token", config.ControlPlaneURL, config.RuntimeToken == connectTestRuntimeToken, tc.want)
			}
			if len(hosts.tokenHosts) != 1 || !hosts.tokenHosts[hosts.runtimeHost] {
				t.Fatalf("runtime token was sent to %v, want only %s", hosts.tokenHosts, hosts.runtimeHost)
			}
		})
	}
}

func TestConnectSecondRunReusesTheSavedRuntimeHost(t *testing.T) {
	// The second saved host is a user's own choice; connect must not replace it.
	for _, saved := range []string{defaultRuntimeControlPlaneURL, "https://runtime.example.test"} {
		t.Run(saved, func(t *testing.T) {
			hosts, configPath := newConnectHosts(t, "", saved)
			if saved == defaultRuntimeControlPlaneURL {
				hosts.connect()
			} else if err := saveRuntimeConfig(configPath, runtimeConfig{
				ControlPlaneURL: saved,
				RuntimeToken:    connectTestRuntimeToken,
				HarnessURL:      "http://127.0.0.1:8088",
			}); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatal(err)
			}

			hosts.requests, hosts.tokenHosts = nil, map[string]bool{}
			hosts.connect()

			after, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatal("second run rewrote the saved configuration")
			}
			for _, request := range hosts.requests {
				if strings.HasSuffix(request, "/runtime-installations") || strings.HasSuffix(request, ":issueCredential") {
					t.Fatalf("second run repeated a completed step: %s", request)
				}
			}
			if len(hosts.tokenHosts) != 1 || !hosts.tokenHosts[hosts.runtimeHost] {
				t.Fatalf("runtime token was sent to %v, want only %s", hosts.tokenHosts, hosts.runtimeHost)
			}
		})
	}
}
