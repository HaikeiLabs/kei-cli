package app

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// recordingConnectSteps replaces every side-effecting step of kei connect with
// a recorder, so a test can assert the order and which steps a re-run skips.
// The setup step writes a real runtime config so the second run sees the
// credential already on disk.
func recordingConnectSteps(order *[]string) connectSteps {
	record := func(name string) func(*connectFlow) error {
		return func(*connectFlow) error { *order = append(*order, name); return nil }
	}
	return connectSteps{
		initInstallation: func(f *connectFlow) error {
			*order = append(*order, "init")
			f.installationID = "11111111-1111-1111-1111-111111111111"
			return nil
		},
		issueCredential: func(f *connectFlow) error {
			*order = append(*order, "credential")
			f.runtimeToken = "runtime-secret"
			return nil
		},
		setup: func(f *connectFlow) error {
			*order = append(*order, "setup")
			return saveRuntimeConfig(f.configPath, runtimeConfig{
				ControlPlaneURL: f.controlPlaneURL,
				RuntimeToken:    f.runtimeToken,
				HarnessURL:      "http://127.0.0.1:8088",
			})
		},
		bootstrap:      record("bootstrap"),
		installService: record("service"),
		addHarness:     record("add"),
		syncHarness:    record("sync"),
		// The question has its own tests in bot_connections_test.go.
		ownerConnections: func(*connectFlow) {},
	}
}

// connectConsole answers the org and workspace lookups kei connect makes before
// it starts the steps.
func connectConsole(t *testing.T) (*httptest.Server, *memoryCredentialStore) {
	t.Helper()
	_, server, _ := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		switch r.Path {
		case "/api/v1/organizations/org-1":
			_, _ = w.Write([]byte(`{"id":"org-1","name":"Acme Corp"}`))
		case "/api/v1/organizations/org-1/workspaces":
			_, _ = w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main","is_default":true}]`))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/transcript-settings":
			_, _ = w.Write([]byte(`{"state":"disabled"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	})
	return server, &memoryCredentialStore{server: server.URL, token: testCLIToken}
}

func TestConnectRunsStepsInOrderAndPrintsOrgAndWorkspace(t *testing.T) {
	server, store := connectConsole(t)
	t.Setenv("HOME", t.TempDir())

	var order []string
	var stdout, stderr bytes.Buffer
	code := runConnectCommand([]string{"claude-code", "--workspace", "Main", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store, recordingConnectSteps(&order))
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr.String())
	}
	if got := strings.Join(order, ","); got != "init,credential,setup,bootstrap,service,sync" {
		t.Fatalf("step order = %q, want init,credential,setup,bootstrap,service,sync", got)
	}
	if !strings.Contains(stdout.String(), "Acme Corp") {
		t.Fatalf("stdout missing org name: %q", stdout.String())
	}
	if !strings.Contains(stdout.String(), "Main") {
		t.Fatalf("stdout missing workspace name: %q", stdout.String())
	}
	if strings.Contains(stdout.String(), "runtime-secret") || strings.Contains(stderr.String(), "runtime-secret") {
		t.Fatalf("connect output leaked the credential: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestConnectCommandIsWired(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Main("dev", "connect", nil, &stdout, &stderr, strings.NewReader(""))
	if code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "connect requires exactly one harness") {
		t.Fatalf("stderr = %q; connect is not wired into Main", stderr.String())
	}
}

func TestConnectRerunSkipsCompletedSteps(t *testing.T) {
	server, store := connectConsole(t)
	home := t.TempDir()
	t.Setenv("HOME", home)

	configPath := filepath.Join(home, ".config", "kei.yaml")
	if err := saveRuntimeConfig(configPath, runtimeConfig{
		ControlPlaneURL: "https://control.example.test",
		RuntimeToken:    "runtime-secret",
		HarnessURL:      "http://127.0.0.1:8088",
	}); err != nil {
		t.Fatal(err)
	}

	var order []string
	var stdout, stderr bytes.Buffer
	code := runConnectCommand([]string{"claude-code", "--workspace", "Main", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store, recordingConnectSteps(&order))
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr.String())
	}
	if got := strings.Join(order, ","); got != "bootstrap,service,sync" {
		t.Fatalf("re-run order = %q, want bootstrap,service,sync (init/credential/setup skipped)", got)
	}
}

func TestConnectWithoutYesStopsBeforeSteps(t *testing.T) {
	server, store := connectConsole(t)
	t.Setenv("HOME", t.TempDir())

	var order []string
	var stdout, stderr bytes.Buffer
	code := runConnectCommand([]string{"claude-code", "--workspace", "Main"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store, recordingConnectSteps(&order))
	if code != 2 {
		t.Fatalf("exit = %d, want 2 on decline", code)
	}
	if !strings.Contains(stderr.String(), "Connect this machine to Kei?") {
		t.Fatalf("stderr missing the confirmation prompt: %q", stderr.String())
	}
	if len(order) != 0 {
		t.Fatalf("declined but steps ran: %v", order)
	}
	if strings.Contains(stdout.String(), "Connected") {
		t.Fatalf("declined but connect reported success: %q", stdout.String())
	}
}

func TestConnectYesAsksNothing(t *testing.T) {
	server, store := connectConsole(t)
	t.Setenv("HOME", t.TempDir())

	var order []string
	var stdout, stderr bytes.Buffer
	code := runConnectCommand([]string{"claude-code", "--workspace", "Main", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store, recordingConnectSteps(&order))
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr.String())
	}
	if strings.Contains(stderr.String(), "Connect this machine to Kei?") {
		t.Fatalf("--yes still prompted: %q", stderr.String())
	}
	if len(order) != 6 {
		t.Fatalf("steps = %v, want all six", order)
	}
}

func TestConnectResolvesWorkspaceNameToID(t *testing.T) {
	var initBody, credBody map[string]any
	_, server, _ := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		switch {
		case r.Path == "/api/v1/organizations/org-1":
			_, _ = w.Write([]byte(`{"id":"org-1","name":"Acme Corp"}`))
		case r.Path == "/api/v1/organizations/org-1/workspaces":
			_, _ = w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main","is_default":true}]`))
		case r.Path == "/api/v1/organizations/org-1/workspaces/"+testWorkspaceID+"/transcript-settings":
			_, _ = w.Write([]byte(`{"state":"disabled"}`))
		case r.Method == http.MethodPost && r.Path == "/api/v1/organizations/org-1/runtime-installations":
			initBody = r.Body
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"11111111-1111-1111-1111-111111111111","platform":"cli","status":"pending"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.Path, ":issueCredential"):
			credBody = r.Body
			_, _ = w.Write([]byte(`{"runtime_token":"runtime-secret"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	})
	t.Setenv("HOME", t.TempDir())
	store := &memoryCredentialStore{server: server.URL, token: testCLIToken}

	steps := recordingConnectSteps(&[]string{})
	steps.initInstallation = connectInitInstallation
	steps.issueCredential = connectIssueCredential
	var stdout, stderr bytes.Buffer
	code := runConnectCommand([]string{"opencode", "--workspace", "Main", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store, steps)
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr.String())
	}
	if initBody["workspace_id"] != testWorkspaceID {
		t.Fatalf("bot init workspace_id = %v, want resolved %s", initBody["workspace_id"], testWorkspaceID)
	}
	if credBody["workspace_id"] != testWorkspaceID {
		t.Fatalf("credential workspace_id = %v, want resolved %s", credBody["workspace_id"], testWorkspaceID)
	}
	// The installation, and the default agent named after it, serve every
	// harness on the machine, so the name must not be the first harness's
	// kind (HAI-1430).
	if got, want := initBody["display_name"], connectInstallationName(); got != want {
		t.Fatalf("bot init display_name = %v, want %q", got, want)
	}
}

func TestConnectInstallationNameIsTheMachine(t *testing.T) {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "kei"
	}
	if got := connectInstallationName(); got != host {
		t.Fatalf("connectInstallationName() = %q, want the machine name %q", got, host)
	}
	for _, kind := range []string{"claude_code", "codex", "opencode", "cursor", "custom"} {
		if strings.HasPrefix(connectInstallationName(), kind+"@") {
			t.Fatalf("installation name %q is named after harness %s", connectInstallationName(), kind)
		}
	}
}

func TestConnectUsesDefaultWorkspaceWithoutFlag(t *testing.T) {
	_, server, _ := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		switch r.Path {
		case "/api/v1/organizations/org-1":
			_, _ = w.Write([]byte(`{"id":"org-1","name":"Acme Corp"}`))
		case "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/transcript-settings":
			_, _ = w.Write([]byte(`{"state":"disabled"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	})
	t.Setenv("HOME", t.TempDir())
	store := &memoryCredentialStore{server: server.URL, token: testCLIToken}

	var usedWorkspace string
	steps := recordingConnectSteps(&[]string{})
	steps.initInstallation = func(f *connectFlow) error {
		usedWorkspace = f.workspaceID
		f.installationID = "11111111-1111-1111-1111-111111111111"
		return nil
	}
	var stdout, stderr bytes.Buffer
	code := runConnectCommand([]string{"codex", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store, steps)
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr.String())
	}
	if usedWorkspace != testWorkspaceID {
		t.Fatalf("workspace id = %q, want the default %q", usedWorkspace, testWorkspaceID)
	}
	if !strings.Contains(stdout.String(), "Workspace: Main") {
		t.Fatalf("stdout = %q, want the default workspace name", stdout.String())
	}
}

func TestConnectUnknownWorkspaceStopsBeforeSteps(t *testing.T) {
	server, store := connectConsole(t)
	t.Setenv("HOME", t.TempDir())

	var order []string
	var stdout, stderr bytes.Buffer
	code := runConnectCommand([]string{"claude-code", "--workspace", "Nope", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store, recordingConnectSteps(&order))
	if code != 1 {
		t.Fatalf("exit = %d, want 1 for an unknown workspace", code)
	}
	if !strings.Contains(stderr.String(), "not found") {
		t.Fatalf("stderr = %q, want a not-found error", stderr.String())
	}
	if len(order) != 0 {
		t.Fatalf("unknown workspace but steps ran: %v", order)
	}
}

func TestConnectSetupRunsTheRealSetupPathAndVerifiesTheToken(t *testing.T) {
	const installationID = "11111111-1111-1111-1111-111111111111"
	var whoamiAuth string
	_, server, _ := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		switch {
		case r.Path == "/api/v1/organizations/org-1":
			_, _ = w.Write([]byte(`{"id":"org-1","name":"Acme Corp"}`))
		case r.Path == "/api/v1/organizations/org-1/workspaces":
			_, _ = w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main","is_default":true}]`))
		case r.Path == "/api/v1/organizations/org-1/workspaces/"+testWorkspaceID+"/transcript-settings":
			_, _ = w.Write([]byte(`{"state":"disabled"}`))
		case r.Method == http.MethodPost && r.Path == "/api/v1/organizations/org-1/runtime-installations":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"` + installationID + `","platform":"cli","status":"pending"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.Path, ":issueCredential"):
			_, _ = w.Write([]byte(`{"runtime_token":"runtime-secret"}`))
		case r.Path == "/api/v1/runtime/whoami":
			whoamiAuth = r.Auth
			_, _ = w.Write([]byte(`{"id":"` + installationID + `","org_id":"org-1","platform":"cli"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.Path)
			w.WriteHeader(http.StatusTeapot)
		}
	})
	home := t.TempDir()
	t.Setenv("HOME", home)
	store := &memoryCredentialStore{server: server.URL, token: testCLIToken}

	steps := recordingConnectSteps(&[]string{})
	steps.initInstallation = connectInitInstallation
	steps.issueCredential = connectIssueCredential
	steps.setup = connectSetup
	var stdout, stderr bytes.Buffer
	code := runConnectCommand([]string{"claude-code", "--workspace", "Main", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store, steps)
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr.String())
	}
	if whoamiAuth != "Bearer runtime-secret" {
		t.Fatalf("setup did not verify the runtime token (whoami auth=%q)", whoamiAuth)
	}
	if strings.Contains(stdout.String(), "runtime-secret") || strings.Contains(stderr.String(), "runtime-secret") {
		t.Fatalf("connect leaked the credential: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
	config, err := loadRuntimeConfig(filepath.Join(home, ".config", "kei.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if config.RuntimeToken != "runtime-secret" {
		t.Fatalf("config runtime token was not saved")
	}
}

// TestConnectShowsOrgNameWhenListRoute401s verifies that even if the old list-all
// orgs endpoint would 401, the single-org endpoint is used and the name is shown.
func TestConnectShowsOrgNameWhenListRoute401s(t *testing.T) {
	mux := http.NewServeMux()
	// The old list-all endpoint is not on the console allowlist, so it 401s.
	// The new code does not call this endpoint, but we register it to demonstrate
	// it would not block the single-org lookup.
	mux.HandleFunc("/api/v1/organizations", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("/api/v1/organizations/org-1", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"id":"org-1","name":"Acme Corp"}`))
	})
	mux.HandleFunc("/api/v1/organizations/org-1/workspaces", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main","is_default":true}]`))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	t.Setenv("HOME", t.TempDir())
	t.Setenv("KEI_WEB_URL", server.URL)
	t.Setenv("KEI_WORKSPACE", "")
	t.Setenv("KEI_WORKSPACE_ID", "")
	store := &memoryCredentialStore{server: server.URL, token: testCLIToken}

	var stdout, stderr bytes.Buffer
	code := runConnectCommand([]string{"claude-code", "--workspace", "Main", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store, recordingConnectSteps(&[]string{}))
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Acme Corp") {
		t.Fatalf("stdout missing org name: %q", stdout.String())
	}
	// The old list endpoint is not called, so its 401 should never appear.
	if strings.Contains(stderr.String(), "401") {
		t.Fatalf("stderr should not mention the 401 from the list route (not called): %q", stderr.String())
	}
}

// TestConnectFallsBackToOrgIDWhenOrgAPIFails verifies that when the single-org
// endpoint fails, connect prints a warning to stderr and uses the org ID
// instead of aborting.
func TestConnectFallsBackToOrgIDWhenOrgAPIFails(t *testing.T) {
	mux := http.NewServeMux()
	// The single-org endpoint returns 401, simulating what happens when the
	// endpoint is not reachable or returns an error.
	mux.HandleFunc("/api/v1/organizations/org-1", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("/api/v1/organizations/org-1/workspaces", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main","is_default":true}]`))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	t.Setenv("HOME", t.TempDir())
	t.Setenv("KEI_WEB_URL", server.URL)
	t.Setenv("KEI_WORKSPACE", "")
	t.Setenv("KEI_WORKSPACE_ID", "")
	store := &memoryCredentialStore{server: server.URL, token: testCLIToken}

	var stdout, stderr bytes.Buffer
	code := runConnectCommand([]string{"claude-code", "--workspace", "Main", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store, recordingConnectSteps(&[]string{}))
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "warning") {
		t.Fatalf("expected a warning on stderr, got: %q", stderr.String())
	}
	if !strings.Contains(stdout.String(), "org-1") {
		t.Fatalf("expected org ID fallback in stdout, got: %q", stdout.String())
	}
}

// TestConnectHarnessKindCursor pins the cursor mapping: a desktop harness
// configured by sync alone, like claude-code/codex/opencode.
func TestConnectHarnessKindCursor(t *testing.T) {
	kind, addHarness, ok := connectHarnessKind("cursor")
	if !ok || kind != "cursor" || addHarness {
		t.Fatalf("connectHarnessKind(cursor) = %q, %v, %v; want cursor, false, true", kind, addHarness, ok)
	}
	if _, _, ok := connectHarnessKind("cursor-code"); ok {
		t.Fatal("cursor-code must not resolve")
	}
}

func TestConnectInstallationNameConflicts(t *testing.T) {
	for _, tc := range []struct {
		name         string
		conflicts    int
		other        bool
		wantRequests int
		wantError    bool
	}{
		{"normal", 0, false, 1, false},
		{"first taken", 1, false, 2, false},
		{"several taken", 3, false, 4, false},
		{"all taken", 100, false, 5, true},
		{"other conflict", 1, true, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var names []string
			_, server, _ := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
				if r.Method != http.MethodPost || r.Path != "/api/v1/organizations/org-1/runtime-installations" {
					t.Errorf("unexpected request %s %s", r.Method, r.Path)
					w.WriteHeader(http.StatusTeapot)
					return
				}
				name, _ := r.Body["display_name"].(string)
				names = append(names, name)
				if len(names) <= tc.conflicts {
					w.WriteHeader(http.StatusConflict)
					if tc.other {
						_, _ = w.Write([]byte(`{"error":{"code":409,"message":"other conflict","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"FAILED_PRECONDITION"}]}}`))
					} else {
						_, _ = w.Write([]byte(`{"error":{"code":409,"message":"name already used","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"ALREADY_EXISTS"}]}}`))
					}
					return
				}
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"id":"new-installation"}`))
			})
			var output bytes.Buffer
			flow := &connectFlow{client: server.Client(), store: &memoryCredentialStore{server: server.URL, token: testCLIToken}, stdout: &output, workspaceID: testWorkspaceID, harnessName: "codex"}
			err := connectInitInstallation(flow)
			if (err != nil) != tc.wantError {
				t.Errorf("error = %v, want error %v", err, tc.wantError)
			}
			if len(names) != tc.wantRequests {
				t.Errorf("requests = %d, want %d", len(names), tc.wantRequests)
			}
			if len(names) == 0 {
				return
			}
			if names[0] != connectInstallationName() {
				t.Errorf("first name = %q", names[0])
			}
			for i, name := range names {
				if len(name) > 128 {
					t.Errorf("name too long: %q", name)
				}
				if i > 0 && !regexp.MustCompile(`-[0-9a-f]{4}$`).MatchString(name) {
					t.Errorf("invalid suffix: %q", name)
				}
			}
			if err == nil && len(names) > 1 && !strings.Contains(output.String(), names[len(names)-1]) {
				t.Errorf("output %q missing chosen name", output.String())
			}
			if tc.name == "all taken" && (err == nil || !strings.Contains(err.Error(), "taken") || !strings.Contains(err.Error(), "kei connect codex")) {
				t.Errorf("missing recovery guidance: %v", err)
			}
		})
	}
}

func TestLimitConnectName(t *testing.T) {
	name := strings.Repeat("a", 126) + "é" + "x"
	got := limitConnectName(name, 127)
	if got != strings.Repeat("a", 126) {
		t.Fatalf("truncated name = %q", got)
	}
}

func TestBotInitTakenNameError(t *testing.T) {
	_, server, _ := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":409,"message":"an installation with this name already exists","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"ALREADY_EXISTS"}]}}`))
	})
	var stdout, stderr bytes.Buffer
	code := runBotInitCommand([]string{"--platform", "cli", "--name", "taken"}, &stdout, &stderr, server.Client(), &memoryCredentialStore{server: server.URL, token: testCLIToken})
	want := "bot init failed: create installation returned HTTP 409: ALREADY_EXISTS: an installation with this name already exists\n"
	if code != 1 || stderr.String() != want {
		t.Fatalf("exit = %d, stderr = %q, want %q", code, stderr.String(), want)
	}
}

// TestConnectFailureNamesCleanupCommands: a delete is refused until the
// credential is revoked, so the hint names both commands in that order.
func TestConnectFailureNamesCleanupCommands(t *testing.T) {
	const id = "11111111-1111-1111-1111-111111111111"
	fail := func(*connectFlow) error { return fmt.Errorf("step failed") }
	for _, tc := range []struct {
		step     string
		breakIt  func(*connectSteps)
		wantHint bool
	}{
		{"bot init", func(s *connectSteps) { s.initInstallation = fail }, false},
		{"credential", func(s *connectSteps) { s.issueCredential = fail }, true},
		{"setup", func(s *connectSteps) { s.setup = fail }, true},
		// The configuration is saved by now, so a re-run resumes.
		{"runtime bootstrap", func(s *connectSteps) { s.bootstrap = fail }, false},
	} {
		t.Run(tc.step, func(t *testing.T) {
			server, store := connectConsole(t)
			t.Setenv("HOME", t.TempDir())
			steps := recordingConnectSteps(&[]string{})
			tc.breakIt(&steps)
			var stdout, stderr bytes.Buffer
			code := runConnectCommand([]string{"codex", "--yes"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store, steps)
			want := "connect: " + tc.step + ": step failed\n"
			if tc.wantHint {
				want += "Installation " + id + " was created; inspect it with kei bot list. If it is not needed, remove it with these commands, in this order. Revoking stops the installation at once.\n" +
					"  kei bot revoke " + id + "\n  kei bot delete " + id + "\n"
			}
			if code != 1 || !strings.HasSuffix(stderr.String(), want) {
				t.Fatalf("exit = %d, stderr = %q, want suffix %q", code, stderr.String(), want)
			}
		})
	}
}
