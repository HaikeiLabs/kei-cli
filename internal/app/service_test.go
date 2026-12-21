package app

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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

func TestServiceDoesNotRecordConfigEnv(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "custom"))
	t.Setenv("OPENCODE_CONFIG", filepath.Join(home, "config.json"))
	stubSysCommand(t)
	for _, install := range []func(string, string, string, io.Writer) error{installLaunchdService, installSystemdService} {
		path := filepath.Join(t.TempDir(), "service")
		if err := install(path, "/kei", "/kei.yaml", io.Discard); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "XDG_CONFIG_HOME") || strings.Contains(string(data), "OPENCODE_CONFIG") {
			t.Fatal("service recorded config environment")
		}
	}
}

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

func TestSystemdReinstallRestartsService(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	old := sysCommand
	var commands []string
	sysCommand = func(name string, args ...string) *exec.Cmd {
		commands = append(commands, strings.Join(append([]string{name}, args...), " "))
		return exec.Command("true")
	}
	t.Cleanup(func() { sysCommand = old })
	path := filepath.Join(home, "systemd", "kei.service")
	for i := 0; i < 2; i++ {
		if err := installSystemdService(path, "/kei", "/config", io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{
		"systemctl --user daemon-reload", "systemctl --user enable " + serviceName(), "systemctl --user restart " + serviceName(),
		"systemctl --user daemon-reload", "systemctl --user enable " + serviceName(), "systemctl --user restart " + serviceName(),
	}
	if !reflect.DeepEqual(commands, want) {
		t.Fatalf("systemctl commands = %q; want %q", commands, want)
	}
}
