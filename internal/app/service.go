package app

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// sysCommand is the entry point for all launchctl/systemctl invocations.
// Tests override it to avoid touching the real system. The default
// implementation panics under test when KEI_SERVICE_TEST_GUARD is set,
// ensuring no test accidentally execs a real service manager.
var sysCommand = func(name string, args ...string) *exec.Cmd {
	if os.Getenv("KEI_SERVICE_TEST_GUARD") != "" {
		panic(fmt.Sprintf("service: exec %q %v prohibited without sysCommand override", name, args))
	}
	return exec.Command(name, args...)
}

// userHomeDirFn is injectable for tests. Its default is os.UserHomeDir.
var userHomeDirFn = os.UserHomeDir

var serviceGroup = commandGroup{
	name: "service",
	commands: []groupCommand{
		{name: "install", summary: "Install the runtime service"},
		{name: "uninstall", summary: "Uninstall the runtime service"},
		{name: "status", summary: "Show the runtime service status"},
	},
}

// usageRuntimeService holds the kei help entries for the kei runtime service
// subcommands in this file.
var usageRuntimeService = []usageEntry{
	registerUsage(usageAreaRuntimes, 40, "kei runtime service install [--config PATH]", "install the runtime service (launchd or systemd)"),
	registerUsage(usageAreaRuntimes, 50, "kei runtime service uninstall", "uninstall the runtime service"),
	registerUsage(usageAreaRuntimes, 60, "kei runtime service status", "show the runtime service status"),
}

func runServiceCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := serviceGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "install":
		return runServiceInstallCommand(rest, stdout, stderr, client, store)
	case "uninstall":
		return runServiceUninstallCommand(rest, stdout, stderr)
	case "status":
		return runServiceStatusCommand(rest, stdout, stderr)
	default:
		panic("unexpected subcommand: " + sub)
	}
}

// serviceDefinitionPath returns the canonical service definition file path
// for the current platform.
func serviceDefinitionPath() string { return serviceDefinitionPathFor(runtime.GOOS) }

// serviceDefinitionPathFor returns the service definition file path for goos,
// or "" when goos has no supported service manager.
func serviceDefinitionPathFor(goos string) string {
	home, err := userHomeDirFn()
	if err != nil {
		return ""
	}
	switch goos {
	case "darwin":
		return filepath.Join(home, "Library", "LaunchAgents", "com.haikeilabs.kei-runtime.plist")
	case "linux":
		return filepath.Join(home, ".config", "systemd", "user", "kei.service")
	default:
		return ""
	}
}

// serviceName returns the canonical service name for the current platform.
func serviceName() string { return serviceNameFor(runtime.GOOS) }

// serviceNameFor returns the service name for goos.
func serviceNameFor(goos string) string {
	switch goos {
	case "darwin":
		return "com.haikeilabs.kei-runtime"
	case "linux":
		return "kei"
	default:
		return "kei"
	}
}

func runServiceInstallCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	defaultPath, err := defaultConfigPath()
	if err != nil {
		fmt.Fprintf(stderr, "service install failed: %v\n", err)
		return 1
	}
	lc := newCommandFlags("runtime", "service install", "Install the runtime service", stdout, stderr)
	configPath := lc.fs.String("config", defaultPath, "configuration file path")
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "service install accepts no positional arguments")
		return 2
	}

	svcPath := serviceDefinitionPath()
	if svcPath == "" {
		fmt.Fprintln(stderr, "service install: unsupported platform")
		return 1
	}

	config, err := loadRuntimeConfig(*configPath)
	if err != nil {
		fmt.Fprintf(stderr, "service install: read config: %v\n", err)
		return 1
	}
	if err := config.validate(); err != nil {
		fmt.Fprintf(stderr, "service install: %v\n", err)
		return 1
	}

	keiBinary, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "service install: determine kei binary path: %v\n", err)
		return 1
	}

	// Resolve symlinks so launchd/systemd gets the real path
	resolved, err := filepath.EvalSymlinks(keiBinary)
	if err == nil {
		keiBinary = resolved
	}

	switch runtime.GOOS {
	case "darwin":
		if err := installLaunchdService(svcPath, keiBinary, *configPath, stdout); err != nil {
			fmt.Fprintf(stderr, "service install failed: %v\n", err)
			return 1
		}
	case "linux":
		if err := installSystemdService(svcPath, keiBinary, *configPath, stdout); err != nil {
			fmt.Fprintf(stderr, "service install failed: %v\n", err)
			return 1
		}
	default:
		fmt.Fprintln(stderr, "service install: unsupported platform")
		return 1
	}
	return 0
}

func execUserID() string {
	return strconv.Itoa(os.Geteuid())
}

// restartRuntimeService restarts the Kei runtime service if it is installed,
// so it picks up freshly installed binaries. It reports whether it restarted
// (the service was installed) and leaves an uninstalled service alone: an
// upgrade or install never installs the service on the user's behalf.
func restartRuntimeService() (bool, error) {
	svcPath := serviceDefinitionPath()
	if svcPath == "" {
		return false, nil
	}
	if _, err := os.Stat(svcPath); err != nil {
		return false, nil
	}
	name := serviceName()
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = sysCommand("launchctl", "kickstart", "-k", "gui/"+execUserID()+"/"+name)
	case "linux":
		cmd = sysCommand("systemctl", "--user", "restart", name)
	default:
		return false, nil
	}
	if err := cmd.Run(); err != nil {
		return false, fmt.Errorf("restart %s: %w", name, err)
	}
	return true, nil
}

func isLaunchdServiceLoaded(name string) bool {
	cmd := sysCommand("launchctl", "print", "gui/"+execUserID()+"/"+name)
	return cmd.Run() == nil
}

// serveAgentDefinitionPathFor returns the kei-proxy serve agent definition
// file path for goos, or "" when goos has no supported service manager. The
// agent is installed by the kei-proxy standalone setup, not by kei: the
// launchd label is com.haikeilabs.kei-proxy-serve and the systemd user unit
// is kei-proxy-serve.service.
func serveAgentDefinitionPathFor(goos string) string {
	home, err := userHomeDirFn()
	if err != nil {
		return ""
	}
	switch goos {
	case "darwin":
		return filepath.Join(home, "Library", "LaunchAgents", "com.haikeilabs.kei-proxy-serve.plist")
	case "linux":
		return filepath.Join(home, ".config", "systemd", "user", "kei-proxy-serve.service")
	default:
		return ""
	}
}

// serveAgentNameFor returns the kei-proxy serve agent name for goos: the
// launchd label on darwin, the systemd user unit name on linux.
func serveAgentNameFor(goos string) string {
	switch goos {
	case "darwin":
		return "com.haikeilabs.kei-proxy-serve"
	case "linux":
		return "kei-proxy-serve"
	default:
		return "kei-proxy-serve"
	}
}

// serveAgentRestartCommand returns the user-facing command that restarts the
// kei-proxy serve agent on goos, for doctor fix lines.
func serveAgentRestartCommand(goos string) string {
	switch goos {
	case "darwin":
		return "launchctl kickstart -k gui/$(id -u)/" + serveAgentNameFor(goos)
	case "linux":
		return "systemctl --user restart " + serveAgentNameFor(goos)
	default:
		return ""
	}
}

// restartServeAgent restarts the kei-proxy serve agent if it is installed, so
// it picks up a freshly replaced kei-proxy binary. It reports whether it
// restarted (the agent was installed) and leaves an uninstalled agent alone:
// an upgrade never installs the agent on the user's behalf.
func restartServeAgent() (bool, error) {
	agentPath := serveAgentDefinitionPathFor(runtime.GOOS)
	if agentPath == "" {
		return false, nil
	}
	if _, err := os.Stat(agentPath); err != nil {
		return false, nil
	}
	name := serveAgentNameFor(runtime.GOOS)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = sysCommand("launchctl", "kickstart", "-k", "gui/"+execUserID()+"/"+name)
	case "linux":
		cmd = sysCommand("systemctl", "--user", "restart", name)
	default:
		return false, nil
	}
	if err := cmd.Run(); err != nil {
		return false, fmt.Errorf("restart %s: %w", name, err)
	}
	return true, nil
}

// launchdLogPath is where the LaunchAgent writes the runtime's stdout and
// stderr.
func launchdLogPath(home string) string {
	return filepath.Join(home, "Library", "Logs", "kei-runtime.log")
}

// serviceConfigEnvVars are the environment variables that tell the background
// service where the user's OpenCode config lives. The service starts without
// the user's shell environment, so without them the policy sync resolves the
// default ~/.config/opencode path and updates the wrong config file when the
// shell sets XDG_CONFIG_HOME or OPENCODE_CONFIG (HAI-1522). No other variable
// is ever copied, and never a token.
var serviceConfigEnvVars = []string{"XDG_CONFIG_HOME", "OPENCODE_CONFIG"}

// serviceEnvEntry is one environment variable recorded in a service
// definition.
type serviceEnvEntry struct {
	Key   string
	Value string
}

// serviceConfigEnvFor returns the environment entries to write into a service
// definition at path, where parse extracts the entries recorded in an
// existing definition. The invoking shell's current values win; a value only
// present in the existing definition is carried over, so a run from a shell
// without these variables (a cron job, a bare sh) never drops them. Values
// must be absolute paths; unset or relative values are skipped.
func serviceConfigEnvFor(path string, parse func([]byte) []serviceEnvEntry) []serviceEnvEntry {
	var existing []serviceEnvEntry
	if data, err := os.ReadFile(path); err == nil {
		existing = parse(data)
	}
	prior := make(map[string]string, len(existing))
	for _, e := range existing {
		prior[e.Key] = e.Value
	}
	var entries []serviceEnvEntry
	for _, key := range serviceConfigEnvVars {
		if v := os.Getenv(key); v != "" && filepath.IsAbs(v) {
			entries = append(entries, serviceEnvEntry{Key: key, Value: v})
			continue
		}
		if v, ok := prior[key]; ok {
			entries = append(entries, serviceEnvEntry{Key: key, Value: v})
		}
	}
	return entries
}

var (
	// plistEnvDictRe isolates the EnvironmentVariables dict of a launchd
	// plist as written by installLaunchdService.
	plistEnvDictRe = regexp.MustCompile(`(?s)<key>EnvironmentVariables</key>\s*<dict>(.*?)</dict>`)
	// plistEnvPairRe matches one key/string pair inside that dict. Keys and
	// values are XML-escaped, so '<' never appears literally.
	plistEnvPairRe = regexp.MustCompile(`<key>([^<]*)</key>\s*<string>(.*?)</string>`)
)

// parsePlistEnv extracts the XDG_CONFIG_HOME/OPENCODE_CONFIG entries recorded
// in a launchd plist. Unparsable or absent input yields nil.
func parsePlistEnv(data []byte) []serviceEnvEntry {
	dict := plistEnvDictRe.FindSubmatch(data)
	if dict == nil {
		return nil
	}
	var entries []serviceEnvEntry
	for _, m := range plistEnvPairRe.FindAllStringSubmatch(string(dict[1]), -1) {
		key := xmlUnescape(m[1])
		if !isServiceConfigEnvVar(key) {
			continue
		}
		entries = append(entries, serviceEnvEntry{Key: key, Value: xmlUnescape(m[2])})
	}
	return entries
}

// plistEnvXML renders entries as plist key/string pairs with XML-escaped
// values, indented for the EnvironmentVariables dict.
func plistEnvXML(entries []serviceEnvEntry) string {
	var b strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&b, "\t\t<key>%s</key>\n\t\t<string>%s</string>\n", xmlEscape(e.Key), xmlEscape(e.Value))
	}
	return b.String()
}

// xmlEscape escapes the characters that must not appear literally in a plist
// string element.
func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// xmlUnescape reverses xmlEscape (and the standard quote entities a
// hand-edited plist may contain).
func xmlUnescape(s string) string {
	r := strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", "\"", "&apos;", "'", "&amp;", "&")
	return r.Replace(s)
}

var systemdEnvLineRe = regexp.MustCompile(`(?m)^[ \t]*Environment=(?:"((?:[^"\\]|\\.)*)"|([^\n]*))[ \t]*$`)

// parseSystemdEnv extracts the XDG_CONFIG_HOME/OPENCODE_CONFIG entries
// recorded in a systemd user unit, in both the quoted and the bare
// Environment=KEY=value form. Unparsable or absent input yields nil.
func parseSystemdEnv(data []byte) []serviceEnvEntry {
	var entries []serviceEnvEntry
	for _, m := range systemdEnvLineRe.FindAllStringSubmatch(string(data), -1) {
		raw := m[1]
		if m[1] == "" && m[2] != "" {
			raw = strings.TrimSpace(m[2])
		}
		key, value, ok := strings.Cut(raw, "=")
		if !ok || !isServiceConfigEnvVar(key) {
			continue
		}
		entries = append(entries, serviceEnvEntry{Key: key, Value: systemdEnvUnquote(value)})
	}
	return entries
}

// systemdEnvLines renders entries as quoted Environment= lines for a systemd
// user unit.
func systemdEnvLines(entries []serviceEnvEntry) string {
	var b strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&b, "Environment=\"%s=%s\"\n", e.Key, systemdEnvQuote(e.Value))
	}
	return b.String()
}

// systemdEnvQuote escapes a value for use inside a double-quoted systemd
// Environment= assignment: backslash, double quote, and the % specifier.
func systemdEnvQuote(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`).Replace(s)
}

// systemdEnvUnquote reverses systemdEnvQuote for a quoted value.
func systemdEnvUnquote(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return strings.ReplaceAll(b.String(), "%%", "%")
}

func isServiceConfigEnvVar(key string) bool {
	for _, k := range serviceConfigEnvVars {
		if k == key {
			return true
		}
	}
	return false
}

func installLaunchdService(path, keiBinary, configPath string, stdout io.Writer) error {
	name := serviceName()
	home, err := userHomeDirFn()
	if err != nil {
		return fmt.Errorf("determine home directory: %w", err)
	}
	logFile := launchdLogPath(home)
	logDir := filepath.Dir(logFile)
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return fmt.Errorf("create Logs directory: %w", err)
	}

	// If already loaded, bootout first so the new plist takes effect
	if isLaunchdServiceLoaded(name) {
		fmt.Fprintf(stdout, "Service %s is already loaded; reloading.\n", name)
		bootout := sysCommand("launchctl", "bootout", "gui/"+execUserID()+"/"+name)
		bootout.Stdout = stdout
		bootout.Stderr = io.Discard
		if err := bootout.Run(); err != nil {
			return fmt.Errorf("bootout existing service: %w", err)
		}
	}

	// Record the user's OpenCode config location from the invoking shell;
	// carry over values already recorded in an existing definition so a run
	// without these variables never drops them (HAI-1522).
	envEntries := serviceConfigEnvFor(path, parsePlistEnv)

	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>runtime</string>
		<string>heartbeat</string>
		<string>--config</string>
		<string>%s</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>StandardOutPath</key>
	<string>%s</string>
	<key>StandardErrorPath</key>
	<string>%s</string>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key>
		<string>/usr/local/bin:/usr/bin:/bin</string>
%s	</dict>
</dict>
</plist>
`, name, keiBinary, configPath, logFile, logFile, plistEnvXML(envEntries))

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create LaunchAgents directory: %w", err)
	}
	if err := os.WriteFile(path, []byte(plist), 0o644); err != nil {
		return fmt.Errorf("write plist: %w", err)
	}

	// Load the service with launchctl
	cmd := sysCommand("launchctl", "load", path)
	cmd.Stdout = stdout
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		// If load fails, try bootstrap (macOS newer versions)
		cmd2 := sysCommand("launchctl", "bootstrap", "gui/"+execUserID(), path)
		cmd2.Stdout = stdout
		cmd2.Stderr = io.Discard
		if err2 := cmd2.Run(); err2 != nil {
			return fmt.Errorf("load service (tried launchctl load and bootstrap): %v / %v", err, err2)
		}
	}

	fmt.Fprintf(stdout, "Installed and loaded Kei runtime service (%s).\n", name)
	return nil
}

func installSystemdService(path, keiBinary, configPath string, stdout io.Writer) error {
	// Record the user's OpenCode config location from the invoking shell;
	// carry over values already recorded in an existing definition so a run
	// without these variables never drops them (HAI-1522).
	envEntries := serviceConfigEnvFor(path, parseSystemdEnv)
	unit := fmt.Sprintf(`[Unit]
Description=Kei Runtime Service
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=%s runtime heartbeat --config %s
%sRestart=always
RestartSec=5

[Install]
WantedBy=default.target
`, keiBinary, configPath, systemdEnvLines(envEntries))

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create systemd user directory: %w", err)
	}
	if err := os.WriteFile(path, []byte(unit), 0o644); err != nil {
		return fmt.Errorf("write systemd unit: %w", err)
	}

	cmd := sysCommand("systemctl", "--user", "daemon-reload")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("systemctl daemon-reload: %w", err)
	}
	cmd2 := sysCommand("systemctl", "--user", "enable", serviceName())
	if err := cmd2.Run(); err != nil {
		return fmt.Errorf("systemctl enable: %w", err)
	}
	cmd3 := sysCommand("systemctl", "--user", "start", serviceName())
	if err := cmd3.Run(); err != nil {
		return fmt.Errorf("systemctl start: %w", err)
	}

	fmt.Fprintf(stdout, "Installed and started Kei runtime service (%s).\n", serviceName())
	return nil
}

func runServiceUninstallCommand(args []string, stdout, stderr io.Writer) int {
	lc := newCommandFlags("runtime", "service uninstall", "Uninstall the runtime service", stdout, stderr)
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "service uninstall accepts no positional arguments")
		return 2
	}

	svcPath := serviceDefinitionPath()
	if svcPath == "" {
		fmt.Fprintln(stderr, "service uninstall: unsupported platform")
		return 1
	}

	switch runtime.GOOS {
	case "darwin":
		if err := uninstallLaunchdService(svcPath, stdout); err != nil {
			fmt.Fprintf(stderr, "service uninstall failed: %v\n", err)
			return 1
		}
	case "linux":
		if err := uninstallSystemdService(stdout); err != nil {
			fmt.Fprintf(stderr, "service uninstall failed: %v\n", err)
			return 1
		}
	default:
		fmt.Fprintln(stderr, "service uninstall: unsupported platform")
		return 1
	}

	// Remove the service definition file
	if err := os.Remove(svcPath); err != nil && !os.IsNotExist(err) {
		fmt.Fprintf(stderr, "service uninstall: remove definition: %v\n", err)
		return 1
	}

	fmt.Fprintf(stdout, "Uninstalled Kei runtime service (%s).\n", serviceName())
	return 0
}

func uninstallLaunchdService(path string, stdout io.Writer) error {
	name := serviceName()
	// Unload with launchctl
	cmd := sysCommand("launchctl", "unload", path)
	cmd.Stdout = stdout
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		// Try bootout on newer macOS
		cmd2 := sysCommand("launchctl", "bootout", "gui/"+execUserID()+"/"+name)
		cmd2.Stdout = stdout
		cmd2.Stderr = io.Discard
		if err2 := cmd2.Run(); err2 != nil {
			return fmt.Errorf("unload service (tried launchctl unload and bootout): %v / %v", err, err2)
		}
	}
	return nil
}

func uninstallSystemdService(stdout io.Writer) error {
	cmd := sysCommand("systemctl", "--user", "stop", serviceName())
	cmd.Stdout = stdout
	cmd.Stderr = io.Discard
	_ = cmd.Run() // Best effort stop

	cmd2 := sysCommand("systemctl", "--user", "disable", serviceName())
	cmd2.Stdout = stdout
	cmd2.Stderr = io.Discard
	_ = cmd2.Run() // Best effort disable

	return nil
}

func runServiceStatusCommand(args []string, stdout, stderr io.Writer) int {
	lc := newCommandFlags("runtime", "service status", "Show the runtime service status", stdout, stderr)
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "service status accepts no positional arguments")
		return 2
	}

	svcPath := serviceDefinitionPath()
	if svcPath == "" {
		fmt.Fprintln(stderr, "service status: unsupported platform")
		return 1
	}

	if _, err := os.Stat(svcPath); os.IsNotExist(err) {
		fmt.Fprintln(stdout, "Kei runtime service is not installed.")
		return 0
	}

	switch runtime.GOOS {
	case "darwin":
		return statusLaunchdService(stdout, stderr)
	case "linux":
		return statusSystemdService(stdout, stderr)
	default:
		fmt.Fprintln(stderr, "service status: unsupported platform")
		return 1
	}
}

func statusLaunchdService(stdout, stderr io.Writer) int {
	name := serviceName()
	cmd := sysCommand("launchctl", "print", "gui/"+execUserID()+"/"+name)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		// Fallback to older launchctl
		out, _ := sysCommand("launchctl", "list", name).Output()
		if strings.Contains(string(out), name) {
			fmt.Fprintf(stdout, "Service %s is loaded.\n", name)
			return 0
		}
		fmt.Fprintf(stdout, "Service %s is installed but not running.\n", name)
		return 0
	}
	return 0
}

func statusSystemdService(stdout, stderr io.Writer) int {
	cmd := sysCommand("systemctl", "--user", "status", serviceName())
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		// systemctl status returns non-zero when inactive; that's expected
		fmt.Fprintf(stdout, "Service %s is installed but not running.\n", serviceName())
		return 0
	}
	return 0
}
