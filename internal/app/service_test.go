package app

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	os.Setenv("KEI_SERVICE_TEST_GUARD", "1")
	os.Exit(m.Run())
}

func TestServiceDefinitionPath(t *testing.T) {
	t.Setenv("HOME", "/testhome")
	svcPath := serviceDefinitionPath()
	switch runtime.GOOS {
	case "darwin":
		want := "/testhome/Library/LaunchAgents/com.haikeilabs.kei-runtime.plist"
		if svcPath != want {
			t.Fatalf("serviceDefinitionPath = %q, want %q", svcPath, want)
		}
	case "linux":
		want := "/testhome/.config/systemd/user/kei.service"
		if svcPath != want {
			t.Fatalf("serviceDefinitionPath = %q, want %q", svcPath, want)
		}
	default:
		if svcPath != "" {
			t.Fatalf("serviceDefinitionPath = %q, want empty string on %s", svcPath, runtime.GOOS)
		}
	}
}

func TestServiceName(t *testing.T) {
	name := serviceName()
	switch runtime.GOOS {
	case "darwin":
		if name != "com.haikeilabs.kei-runtime" {
			t.Fatalf("serviceName = %q, want com.haikeilabs.kei-runtime", name)
		}
	case "linux":
		if name != "kei" {
			t.Fatalf("serviceName = %q, want kei", name)
		}
	default:
		if name != "kei" {
			t.Fatalf("serviceName = %q, want kei", name)
		}
	}
}

func TestServiceCommandRequiresSubcommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runServiceCommand([]string{}, &stdout, &stderr, http.DefaultClient, nil); code != 0 {
		t.Fatalf("expected exit 0 (help to stdout), got %d; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Usage:") {
		t.Fatalf("expected help in stdout, got: %s", stdout.String())
	}
}

func TestServiceCommandRejectsUnknownSubcommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runServiceCommand([]string{"unknown"}, &stdout, &stderr, http.DefaultClient, nil); code != 2 {
		t.Fatalf("expected exit 2, got %d", code)
	}
	if !strings.Contains(stderr.String(), "unknown service command") {
		t.Fatalf("expected unknown command error, got: %s", stderr.String())
	}
}

func TestServiceInstallRejectsExtraArgs(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runServiceInstallCommand([]string{"extra"}, &stdout, &stderr, http.DefaultClient, nil); code != 2 {
		t.Fatalf("expected exit 2, got %d", code)
	}
	if !strings.Contains(stderr.String(), "positional arguments") {
		t.Fatalf("expected positional args error, got: %s", stderr.String())
	}
}

func TestServiceUninstallRejectsExtraArgs(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runServiceUninstallCommand([]string{"extra"}, &stdout, &stderr); code != 2 {
		t.Fatalf("expected exit 2, got %d", code)
	}
	if !strings.Contains(stderr.String(), "positional arguments") {
		t.Fatalf("expected positional args error, got: %s", stderr.String())
	}
}

func TestServiceStatusRejectsExtraArgs(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runServiceStatusCommand([]string{"extra"}, &stdout, &stderr); code != 2 {
		t.Fatalf("expected exit 2, got %d", code)
	}
	if !strings.Contains(stderr.String(), "positional arguments") {
		t.Fatalf("expected positional args error, got: %s", stderr.String())
	}
}

func TestServiceStatusNotInstalled(t *testing.T) {
	t.Setenv("HOME", "/nonexistent/home/dir")
	svcPath := serviceDefinitionPath()
	if svcPath == "" {
		t.Skip("unsupported platform")
	}
	// Ensure the file does not exist
	os.Remove(svcPath)

	var stdout, stderr bytes.Buffer
	if code := runServiceStatusCommand([]string{}, &stdout, &stderr); code != 0 {
		t.Fatalf("status exit = %d, stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "not installed") {
		t.Fatalf("expected 'not installed', got: %s", stdout.String())
	}
}

func TestServiceInstallFailsWithBadConfig(t *testing.T) {
	tmpDir := t.TempDir()
	badConfig := filepath.Join(tmpDir, "nonexistent.json")
	t.Setenv("HOME", tmpDir)

	var stdout, stderr bytes.Buffer
	if code := runServiceInstallCommand([]string{"--config", badConfig}, &stdout, &stderr, http.DefaultClient, nil); code != 1 {
		t.Fatalf("expected exit 1, got %d", code)
	}
	if !strings.Contains(stderr.String(), "read config") {
		t.Fatalf("expected config read error, got: %s", stderr.String())
	}
}

func TestServiceInstallFailsUnsupportedPlatformByUnsettingHome(t *testing.T) {
	// Setting HOME to a non-existent dir makes serviceDefinitionPath return ""
	// but only if os.UserHomeDir() fails; on most platforms it won't fail.
	// Instead, we test the special case by checking the flag validation path first.
	// The unsupported platform branch is hit when runtime.GOOS is not darwin/linux.
	switch runtime.GOOS {
	case "darwin", "linux":
		t.Skip("this test only applies to unsupported platforms")
	}

	var stdout, stderr bytes.Buffer
	if code := runServiceInstallCommand([]string{}, &stdout, &stderr, http.DefaultClient, nil); code != 1 {
		t.Fatalf("expected exit 1, got %d", code)
	}
	if !strings.Contains(stderr.String(), "unsupported platform") {
		t.Fatalf("expected unsupported platform error, got: %s", stderr.String())
	}
}

func TestServiceUninstallFailsUnsupportedPlatform(t *testing.T) {
	switch runtime.GOOS {
	case "darwin", "linux":
		t.Skip("this test only applies to unsupported platforms")
	}

	var stdout, stderr bytes.Buffer
	if code := runServiceUninstallCommand([]string{}, &stdout, &stderr); code != 1 {
		t.Fatalf("expected exit 1, got %d", code)
	}
	if !strings.Contains(stderr.String(), "unsupported platform") {
		t.Fatalf("expected unsupported platform error, got: %s", stderr.String())
	}
}

func TestServiceDispatch(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	oldSysCommand := sysCommand
	sysCommand = func(name string, args ...string) *exec.Cmd {
		return exec.Command("true")
	}
	defer func() { sysCommand = oldSysCommand }()

	// Test that runServiceCommand dispatches to the correct subcommand
	tests := []struct {
		name    string
		args    []string
		wantSub string
	}{
		{"install", []string{"install", "--config", "/tmp/test.json"}, "service install"},
		{"uninstall", []string{"uninstall"}, "service uninstall"},
		{"status", []string{"status"}, "service status"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := runServiceCommand(tt.args, &stdout, &stderr, http.DefaultClient, nil)
			_ = code // We just verify it dispatches without panicking
		})
	}
}

func TestServiceInstallConfigFlagDefault(t *testing.T) {
	// When HOME points to a directory with no config, the default path
	// resolves to an empty config and service install should fail.
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	var stdout, stderr bytes.Buffer
	if code := runServiceInstallCommand([]string{}, &stdout, &stderr, http.DefaultClient, nil); code != 1 {
		t.Fatalf("expected exit 1 (config error), got %d", code)
	}
	if !strings.Contains(stderr.String(), "read config") && !strings.Contains(stderr.String(), "unsupported") {
		t.Fatalf("expected config read error or unsupported, got: %s", stderr.String())
	}
}

// TestRestartRuntimeServiceNotInstalled proves an upgrade/install never
// touches the service manager when the service is not installed.
func TestRestartRuntimeServiceNotInstalled(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	called := false
	oldSysCommand := sysCommand
	sysCommand = func(name string, args ...string) *exec.Cmd {
		called = true
		return exec.Command("true")
	}
	defer func() { sysCommand = oldSysCommand }()

	restarted, err := restartRuntimeService()
	if err != nil {
		t.Fatalf("restart error: %v", err)
	}
	if restarted {
		t.Fatalf("expected no restart when the service is not installed")
	}
	if called {
		t.Fatalf("sysCommand must not run when the service is not installed")
	}
}

func TestServeAgentDefinitionPath(t *testing.T) {
	t.Setenv("HOME", "/testhome")
	agentPath := serveAgentDefinitionPathFor(runtime.GOOS)
	switch runtime.GOOS {
	case "darwin":
		want := "/testhome/Library/LaunchAgents/com.haikeilabs.kei-proxy-serve.plist"
		if agentPath != want {
			t.Fatalf("serveAgentDefinitionPathFor = %q, want %q", agentPath, want)
		}
	case "linux":
		want := "/testhome/.config/systemd/user/kei-proxy-serve.service"
		if agentPath != want {
			t.Fatalf("serveAgentDefinitionPathFor = %q, want %q", agentPath, want)
		}
	default:
		if agentPath != "" {
			t.Fatalf("serveAgentDefinitionPathFor = %q, want empty string on %s", agentPath, runtime.GOOS)
		}
	}
}

func TestServeAgentName(t *testing.T) {
	name := serveAgentNameFor(runtime.GOOS)
	switch runtime.GOOS {
	case "darwin":
		if name != "com.haikeilabs.kei-proxy-serve" {
			t.Fatalf("serveAgentNameFor = %q, want com.haikeilabs.kei-proxy-serve", name)
		}
	case "linux":
		if name != "kei-proxy-serve" {
			t.Fatalf("serveAgentNameFor = %q, want kei-proxy-serve", name)
		}
	default:
		if name != "kei-proxy-serve" {
			t.Fatalf("serveAgentNameFor = %q, want kei-proxy-serve", name)
		}
	}
}

// TestRestartServeAgentNotInstalled proves an upgrade/install never touches
// the service manager for the serve agent when it is not installed.
func TestRestartServeAgentNotInstalled(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	called := false
	oldSysCommand := sysCommand
	sysCommand = func(name string, args ...string) *exec.Cmd {
		called = true
		return exec.Command("true")
	}
	defer func() { sysCommand = oldSysCommand }()

	restarted, err := restartServeAgent()
	if err != nil {
		t.Fatalf("restart error: %v", err)
	}
	if restarted {
		t.Fatalf("expected no restart when the serve agent is not installed")
	}
	if called {
		t.Fatalf("sysCommand must not run when the serve agent is not installed")
	}
}

// TestRestartServeAgentInstalled proves the restart goes through the
// sysCommand seam with the platform's restart command and never execs the real
// service manager.
func TestRestartServeAgentInstalled(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	agentPath := serveAgentDefinitionPathFor(runtime.GOOS)
	if agentPath == "" {
		t.Skip("unsupported platform")
	}
	if err := os.MkdirAll(filepath.Dir(agentPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agentPath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var gotName string
	var gotArgs []string
	oldSysCommand := sysCommand
	sysCommand = func(name string, args ...string) *exec.Cmd {
		gotName, gotArgs = name, args
		return exec.Command("true")
	}
	defer func() { sysCommand = oldSysCommand }()

	restarted, err := restartServeAgent()
	if err != nil {
		t.Fatalf("restart error: %v", err)
	}
	if !restarted {
		t.Fatalf("expected a restart when the serve agent is installed")
	}
	var wantName string
	var wantArgs []string
	switch runtime.GOOS {
	case "darwin":
		wantName = "launchctl"
		wantArgs = []string{"kickstart", "-k", "gui/" + execUserID() + "/com.haikeilabs.kei-proxy-serve"}
	case "linux":
		wantName = "systemctl"
		wantArgs = []string{"--user", "restart", "kei-proxy-serve"}
	default:
		t.Skip("unsupported platform")
	}
	if gotName != wantName || strings.Join(gotArgs, "\x00") != strings.Join(wantArgs, "\x00") {
		t.Fatalf("called %s %v, want %s %v", gotName, gotArgs, wantName, wantArgs)
	}
}

// --- HAI-1522: the service definition carries the user's OpenCode config ---
// location (XDG_CONFIG_HOME, OPENCODE_CONFIG) so the background policy sync
// updates the config file OpenCode actually reads.

// stubSysCommand replaces sysCommand with a success no-op for the duration of
// the test, so no real launchctl/systemctl is ever execed.
func stubSysCommand(t *testing.T) {
	t.Helper()
	old := sysCommand
	sysCommand = func(name string, args ...string) *exec.Cmd {
		return exec.Command("true")
	}
	t.Cleanup(func() { sysCommand = old })
}

// writeValidRuntimeConfig writes a minimal valid kei.yaml under dir and
// returns its path, so runServiceInstallCommand gets past config validation.
func writeValidRuntimeConfig(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "kei.yaml")
	contents := "control_plane_url: https://kei.example.com\n" +
		"runtime_token: test-token\n" +
		"harness_url: https://harness.example.com\n" +
		"proxy_path: /usr/local/bin/kei-proxy\n"
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// runTestServiceInstall installs the service with a stubbed service manager
// into HOME (already set by the caller) and returns the definition contents.
func runTestServiceInstall(t *testing.T, configPath string) []byte {
	t.Helper()
	stubSysCommand(t)
	var stdout, stderr bytes.Buffer
	if code := runServiceInstallCommand([]string{"--config", configPath}, &stdout, &stderr, http.DefaultClient, nil); code != 0 {
		t.Fatalf("service install exit = %d, stderr=%s", code, stderr.String())
	}
	data, err := os.ReadFile(serviceDefinitionPath())
	if err != nil {
		t.Fatalf("read installed definition: %v", err)
	}
	return data
}

func TestServiceInstallRecordsShellConfigEnv(t *testing.T) {
	switch runtime.GOOS {
	case "darwin", "linux":
	default:
		t.Skip("unsupported platform")
	}
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	xdg := filepath.Join(tmp, "xdg")
	oc := filepath.Join(tmp, "opencode", "opencode.json")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("OPENCODE_CONFIG", oc)
	configPath := writeValidRuntimeConfig(t, tmp)

	data := runTestServiceInstall(t, configPath)
	if !strings.Contains(string(data), xdg) {
		t.Fatalf("definition must record the shell's XDG_CONFIG_HOME %q; got:\n%s", xdg, data)
	}
	if !strings.Contains(string(data), oc) {
		t.Fatalf("definition must record the shell's OPENCODE_CONFIG %q; got:\n%s", oc, data)
	}
}

func TestServiceInstallOmitsUnsetConfigEnv(t *testing.T) {
	switch runtime.GOOS {
	case "darwin", "linux":
	default:
		t.Skip("unsupported platform")
	}
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("OPENCODE_CONFIG", "")
	configPath := writeValidRuntimeConfig(t, tmp)

	data := runTestServiceInstall(t, configPath)
	if strings.Contains(string(data), "XDG_CONFIG_HOME") {
		t.Fatalf("unset XDG_CONFIG_HOME must not appear in the definition:\n%s", data)
	}
	if strings.Contains(string(data), "OPENCODE_CONFIG") {
		t.Fatalf("unset OPENCODE_CONFIG must not appear in the definition:\n%s", data)
	}
	if runtime.GOOS == "darwin" && !strings.Contains(string(data), "/usr/local/bin:/usr/bin:/bin") {
		t.Fatalf("PATH entry lost:\n%s", data)
	}
}

func TestServiceInstallRejectsRelativeConfigEnv(t *testing.T) {
	switch runtime.GOOS {
	case "darwin", "linux":
	default:
		t.Skip("unsupported platform")
	}
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", "relative/xdg")
	t.Setenv("OPENCODE_CONFIG", "relative/opencode.json")
	configPath := writeValidRuntimeConfig(t, tmp)

	data := runTestServiceInstall(t, configPath)
	if strings.Contains(string(data), "XDG_CONFIG_HOME") || strings.Contains(string(data), "OPENCODE_CONFIG") {
		t.Fatalf("relative values must not be written into the definition:\n%s", data)
	}
}

func TestServiceInstallNeverWritesOtherEnvVars(t *testing.T) {
	switch runtime.GOOS {
	case "darwin", "linux":
	default:
		t.Skip("unsupported platform")
	}
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "xdg"))
	t.Setenv("OPENCODE_CONFIG", "")
	t.Setenv("KEI_RUNTIME_TOKEN", "secret-token-value")
	t.Setenv("SOME_RANDOM_VAR", "random-value")
	configPath := writeValidRuntimeConfig(t, tmp)

	data := runTestServiceInstall(t, configPath)
	if strings.Contains(string(data), "secret-token-value") {
		t.Fatal("the runtime token must never be written into the service definition")
	}
	if strings.Contains(string(data), "KEI_RUNTIME_TOKEN") || strings.Contains(string(data), "SOME_RANDOM_VAR") {
		t.Fatalf("only XDG_CONFIG_HOME and OPENCODE_CONFIG may be recorded:\n%s", data)
	}
}

func TestServiceInstallKeepsExistingConfigEnvWhenShellUnset(t *testing.T) {
	switch runtime.GOOS {
	case "darwin", "linux":
	default:
		t.Skip("unsupported platform")
	}
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	xdg := filepath.Join(tmp, "xdg")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	configPath := writeValidRuntimeConfig(t, tmp)
	runTestServiceInstall(t, configPath) // first install records the shell values

	// A later run from a shell without these variables (for example a cron
	// job or a bare sh) rewrites the definition; it must not drop them.
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("OPENCODE_CONFIG", "")
	data := runTestServiceInstall(t, configPath)
	if !strings.Contains(string(data), xdg) {
		t.Fatalf("re-install without shell vars must keep the recorded XDG_CONFIG_HOME %q; got:\n%s", xdg, data)
	}
}

func TestServiceInstallPrefersShellValueOverExisting(t *testing.T) {
	switch runtime.GOOS {
	case "darwin", "linux":
	default:
		t.Skip("unsupported platform")
	}
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	oldXDG := filepath.Join(tmp, "old-xdg")
	t.Setenv("XDG_CONFIG_HOME", oldXDG)
	configPath := writeValidRuntimeConfig(t, tmp)
	runTestServiceInstall(t, configPath)

	newXDG := filepath.Join(tmp, "new-xdg")
	t.Setenv("XDG_CONFIG_HOME", newXDG)
	data := runTestServiceInstall(t, configPath)
	if !strings.Contains(string(data), newXDG) {
		t.Fatalf("shell value %q must win; got:\n%s", newXDG, data)
	}
	if strings.Contains(string(data), oldXDG) {
		t.Fatalf("stale value %q must be replaced; got:\n%s", oldXDG, data)
	}
}

func TestServiceInstallSystemdRecordsShellConfigEnv(t *testing.T) {
	// Covers the systemd unit renderer on every platform by calling the
	// installer directly with a stubbed service manager.
	tmp := t.TempDir()
	xdg := filepath.Join(tmp, "xdg")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("OPENCODE_CONFIG", "")
	stubSysCommand(t)
	unitPath := filepath.Join(tmp, "systemd", "user", "kei.service")
	if err := installSystemdService(unitPath, "/usr/local/bin/kei", filepath.Join(tmp, "kei.yaml"), io.Discard); err != nil {
		t.Fatalf("installSystemdService: %v", err)
	}
	data, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "Environment=\"XDG_CONFIG_HOME="+xdg+"\"") {
		t.Fatalf("unit must record XDG_CONFIG_HOME as a quoted Environment line; got:\n%s", data)
	}
	if strings.Contains(string(data), "OPENCODE_CONFIG") {
		t.Fatalf("unset OPENCODE_CONFIG must not appear:\n%s", data)
	}
}

func TestServiceEnvEscaping(t *testing.T) {
	tmp := t.TempDir()
	tricky := filepath.Join(tmp, "we&ird <dir> \"q%\" name")
	t.Setenv("XDG_CONFIG_HOME", tricky)
	t.Setenv("OPENCODE_CONFIG", "")
	stubSysCommand(t)

	// plist: XML-escaped, round-trips through the parser.
	plistPath := filepath.Join(tmp, "Library", "LaunchAgents", "com.haikeilabs.kei-runtime.plist")
	if err := installLaunchdService(plistPath, "/usr/local/bin/kei", filepath.Join(tmp, "kei.yaml"), io.Discard); err != nil {
		t.Fatalf("installLaunchdService: %v", err)
	}
	data, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), tricky) {
		t.Fatalf("plist must escape the value, got raw %q:\n%s", tricky, data)
	}
	entries := parsePlistEnv(data)
	if len(entries) != 1 || entries[0].Key != "XDG_CONFIG_HOME" || entries[0].Value != tricky {
		t.Fatalf("plist env round-trip = %v, want [XDG_CONFIG_HOME=%q]", entries, tricky)
	}

	// systemd unit: quoted with backslash, quote and % escaped, round-trips.
	unitPath := filepath.Join(tmp, "systemd", "user", "kei.service")
	if err := installSystemdService(unitPath, "/usr/local/bin/kei", filepath.Join(tmp, "kei.yaml"), io.Discard); err != nil {
		t.Fatalf("installSystemdService: %v", err)
	}
	unitData, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(unitData), tricky) {
		t.Fatalf("unit must escape the value, got raw %q:\n%s", tricky, unitData)
	}
	unitEntries := parseSystemdEnv(unitData)
	if len(unitEntries) != 1 || unitEntries[0].Key != "XDG_CONFIG_HOME" || unitEntries[0].Value != tricky {
		t.Fatalf("systemd env round-trip = %v, want [XDG_CONFIG_HOME=%q]", unitEntries, tricky)
	}
}

func TestParsePlistEnv(t *testing.T) {
	plist := []byte(`<plist version="1.0">
<dict>
	<key>Label</key>
	<string>com.haikeilabs.kei-runtime</string>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key>
		<string>/usr/local/bin:/usr/bin:/bin</string>
		<key>XDG_CONFIG_HOME</key>
		<string>/Users/me &amp; co/xdg &lt;cfg&gt;</string>
		<key>OPENCODE_CONFIG</key>
		<string>/Users/me/opencode.json</string>
	</dict>
</dict>
</plist>`)
	entries := parsePlistEnv(plist)
	want := []serviceEnvEntry{
		{"XDG_CONFIG_HOME", "/Users/me & co/xdg <cfg>"},
		{"OPENCODE_CONFIG", "/Users/me/opencode.json"},
	}
	if len(entries) != len(want) {
		t.Fatalf("parsePlistEnv = %v, want %v", entries, want)
	}
	for i := range want {
		if entries[i] != want[i] {
			t.Fatalf("parsePlistEnv[%d] = %v, want %v", i, entries[i], want[i])
		}
	}
}

func TestParseSystemdEnv(t *testing.T) {
	unit := []byte(`[Service]
Type=simple
ExecStart=/usr/local/bin/kei runtime heartbeat
Environment="XDG_CONFIG_HOME=/home/me/xdg"
Environment="OPENCODE_CONFIG=/home/me/with space.json"
Environment="PATH=/usr/bin:/bin"
Restart=always
`)
	entries := parseSystemdEnv(unit)
	want := []serviceEnvEntry{
		{"XDG_CONFIG_HOME", "/home/me/xdg"},
		{"OPENCODE_CONFIG", "/home/me/with space.json"},
	}
	if len(entries) != len(want) {
		t.Fatalf("parseSystemdEnv = %v, want %v", entries, want)
	}
	for i := range want {
		if entries[i] != want[i] {
			t.Fatalf("parseSystemdEnv[%d] = %v, want %v", i, entries[i], want[i])
		}
	}
}

// TestRestartRuntimeServiceInstalled proves the restart goes through the
// sysCommand seam with the platform's restart command and never execs the real
// service manager.
func TestRestartRuntimeServiceInstalled(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	svcPath := serviceDefinitionPath()
	if svcPath == "" {
		t.Skip("unsupported platform")
	}
	if err := os.MkdirAll(filepath.Dir(svcPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(svcPath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var gotName string
	var gotArgs []string
	oldSysCommand := sysCommand
	sysCommand = func(name string, args ...string) *exec.Cmd {
		gotName, gotArgs = name, args
		return exec.Command("true")
	}
	defer func() { sysCommand = oldSysCommand }()

	restarted, err := restartRuntimeService()
	if err != nil {
		t.Fatalf("restart error: %v", err)
	}
	if !restarted {
		t.Fatalf("expected a restart when the service is installed")
	}
	var wantName string
	var wantArgs []string
	switch runtime.GOOS {
	case "darwin":
		wantName = "launchctl"
		wantArgs = []string{"kickstart", "-k", "gui/" + execUserID() + "/com.haikeilabs.kei-runtime"}
	case "linux":
		wantName = "systemctl"
		wantArgs = []string{"--user", "restart", "kei"}
	default:
		t.Skip("unsupported platform")
	}
	if gotName != wantName || strings.Join(gotArgs, "\x00") != strings.Join(wantArgs, "\x00") {
		t.Fatalf("called %s %v, want %s %v", gotName, gotArgs, wantName, wantArgs)
	}
}
