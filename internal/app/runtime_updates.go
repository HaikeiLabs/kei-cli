package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/HaikeiLabs/kei-cli/internal/updatecheck"
)

const desiredNoticeInterval = 24 * time.Hour

var runtimeReporterIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

type runtimeUpdateInstructions struct {
	DesiredRelease    *string `json:"desired_runtime_release"`
	UpdateMode        string  `json:"runtime_update_mode"`
	VersionReporterID string  `json:"version_reporter_id,omitempty"`
}

type desiredNoticeState struct {
	Target     string    `json:"target"`
	NotifiedAt time.Time `json:"notified_at"`
}

var resolveLatestRuntimeRelease = latestRuntimeReleaseInfo
var localProxyRuntimeVersion = installedProxyRuntimeVersion

// latestRuntimeReleaseInfo resolves the newest published CLI bundle, then
// verifies its signed manifest to learn the kei-proxy version it contains.
// The bundle ID is an installer detail; compliance always uses the proxy
// component version from the signed manifest.
func latestRuntimeReleaseInfo(client *http.Client) (bundleID, proxyVersion string, err error) {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	base := releaseBaseURL(os.Getenv)
	bundleID, err = resolveReleaseVersion(client, base, "kei-cli")
	if err != nil {
		return "", "", err
	}
	manifestURL := fmt.Sprintf("%s/kei-cli/runtime-manifests/%s/manifest.json", base, bundleID)
	manifestData, err := fetchRelease(client, manifestURL, 1<<20)
	if err != nil {
		return "", "", fmt.Errorf("fetch signed runtime release manifest: %w", err)
	}
	signature, err := fetchRelease(client, manifestURL+".asc", 1<<20)
	if err != nil {
		return "", "", fmt.Errorf("fetch signed runtime release manifest signature: %w", err)
	}
	manifest, err := verifyRuntimeReleaseManifest(manifestData, signature, bundleID)
	if err != nil {
		return "", "", err
	}
	return bundleID, strings.TrimPrefix(manifest.Components.KeiProxy, "v"), nil
}

func installedProxyRuntimeVersion() string {
	current, err := os.Executable()
	if err != nil {
		return ""
	}
	version, ok := binaryVersion(filepath.Join(filepath.Dir(current), "kei-proxy"), "kei-proxy")
	if !ok {
		return ""
	}
	return version
}

func readRuntimeUpdateInstructions(ctx context.Context, client *http.Client, config runtimeConfig) (runtimeUpdateInstructions, error) {
	if err := config.validate(); err != nil {
		return runtimeUpdateInstructions{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(config.ControlPlaneURL, "/")+"/api/v1/runtime/update-instructions", nil)
	if err != nil {
		return runtimeUpdateInstructions{}, err
	}
	req.Header.Set("Authorization", "Bearer "+config.RuntimeToken)
	resp, err := client.Do(req)
	if err != nil {
		return runtimeUpdateInstructions{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return runtimeUpdateInstructions{}, fmt.Errorf("update instructions returned HTTP %s", resp.Status)
	}
	var instructions runtimeUpdateInstructions
	payload, err := readResponse(resp.Body, 64<<10)
	if err != nil {
		return runtimeUpdateInstructions{}, err
	}
	if err := json.Unmarshal(payload, &instructions); err != nil {
		return runtimeUpdateInstructions{}, fmt.Errorf("decode update instructions: %w", err)
	}
	if instructions.UpdateMode != "report" && instructions.UpdateMode != "notify" {
		return runtimeUpdateInstructions{}, fmt.Errorf("unknown runtime update mode %q", instructions.UpdateMode)
	}
	return instructions, nil
}

// usageRuntimeUpdate is the kei help entry for kei runtime update.
var usageRuntimeUpdate = registerUsage(usageAreaRuntimes, 30, "kei runtime update [inspect] [--json]", "inspect desired, current and latest proxy versions")

func runRuntimeUpdateCommand(args []string, stdout, stderr io.Writer, client *http.Client) int {
	defaultPath, err := defaultConfigPath()
	if err != nil {
		fmt.Fprintf(stderr, "runtime update: %v\n", err)
		return 1
	}
	lc := newCommandFlags("runtime", "update", "Inspect desired kei-proxy runtime version policy", stdout, stderr)
	configPath := lc.fs.String("config", defaultPath, "configuration file path")
	asJSON := lc.fs.Bool("json", false, "print update information as JSON")
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() > 1 || (lc.fs.NArg() == 1 && lc.fs.Arg(0) != "inspect") {
		fmt.Fprintln(stderr, "runtime update accepts only the optional 'inspect' subcommand")
		return 2
	}
	config, err := loadRuntimeConfig(*configPath)
	if err != nil {
		fmt.Fprintf(stderr, "runtime update: read config: %v\n", err)
		return 1
	}
	instructions, err := readRuntimeUpdateInstructions(context.Background(), client, config)
	if err != nil {
		fmt.Fprintf(stderr, "runtime update: %v\n", err)
		return 1
	}
	_, latestRuntime, _ := resolveLatestRuntimeRelease(client)
	currentRuntime := localProxyRuntimeVersion()
	desired := "(not set)"
	if instructions.DesiredRelease != nil && strings.TrimSpace(*instructions.DesiredRelease) != "" {
		desired = strings.TrimSpace(*instructions.DesiredRelease)
	}
	result := struct {
		Desired string `json:"desired_runtime_version"`
		Current string `json:"current_runtime_version"`
		Latest  string `json:"latest_runtime_version"`
		Mode    string `json:"runtime_update_mode"`
	}{Desired: desired, Current: valueOrUnknown(currentRuntime), Latest: valueOrUnknown(latestRuntime), Mode: instructions.UpdateMode}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(result)
		return 0
	}
	fmt.Fprintf(stdout, "Minimum desired kei-proxy version: %s\nCurrent kei-proxy version: %s\nLatest bundled kei-proxy version: %s\nUpdate mode: %s\n", desired, result.Current, result.Latest, result.Mode)
	return 0
}

type runtimeUpdateReport struct {
	VersionReporterID string `json:"version_reporter_id"`
	UpdateTargetState string `json:"update_target_state"`
	UpdateErrorCode   string `json:"update_error_code,omitempty"`
}

// sendRuntimeUpdateReport fetches the reporter identity assigned by the
// authenticated control plane for this installation, then sends bounded state.
// Older servers or installations without a designation simply skip reporting.
func sendRuntimeUpdateReport(report runtimeUpdateReport) {
	path, err := defaultConfigPath()
	if err != nil {
		return
	}
	config, err := loadRuntimeConfig(path)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 4 * time.Second}
	_ = reportRuntimeUpdateFromControlPlane(ctx, client, config, report)
}

func reportRuntimeUpdateFromControlPlane(ctx context.Context, client *http.Client, config runtimeConfig, report runtimeUpdateReport) error {
	instructions, err := readRuntimeUpdateInstructions(ctx, client, config)
	if err != nil {
		return err
	}
	if instructions.VersionReporterID == "" {
		return nil
	}
	return reportRuntimeUpdate(ctx, client, config, instructions.VersionReporterID, report)
}

func reportRuntimeUpdate(ctx context.Context, client *http.Client, config runtimeConfig, reporterID string, report runtimeUpdateReport) error {
	if reporterID == "" {
		return nil
	}
	if !runtimeReporterIDPattern.MatchString(reporterID) {
		return fmt.Errorf("invalid server-designated version reporter ID")
	}
	if err := config.validate(); err != nil {
		return err
	}
	report.VersionReporterID = reporterID
	body, err := json.Marshal(report)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(config.ControlPlaneURL, "/")+"/api/v1/runtime:heartbeat", strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+config.RuntimeToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("runtime update report returned HTTP %s", resp.Status)
	}
	return nil
}

func valueOrUnknown(value string) string {
	if value == "" {
		return "(unknown)"
	}
	return value
}

func desiredNoticeStatePath() (string, error) {
	path, err := defaultConfigPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(path), "kei-desired-release-notice.json"), nil
}

func desiredNoticeAllowed(path, target string, now time.Time) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return true
	}
	var state desiredNoticeState
	if json.Unmarshal(data, &state) != nil || state.Target != target || state.NotifiedAt.IsZero() || state.NotifiedAt.After(now) {
		return true
	}
	return now.Sub(state.NotifiedAt) >= desiredNoticeInterval
}

func recordDesiredNotice(path, target string, now time.Time) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(desiredNoticeState{Target: target, NotifiedAt: now})
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

type desiredNoticeResult struct {
	message        string
	suppressLatest bool
}

// startDesiredReleaseNotice performs a best-effort authenticated policy read.
// It only advises; it never starts an upgrade. The notice is rate limited per
// target and contains the explicit command an operator can choose to run.
// An active notify target also takes precedence over the generic latest notice.
func startDesiredReleaseNotice(command string, args []string, stdout, stderr io.Writer, _ string) func() bool {
	noop := func() bool { return false }
	if skipUpdateNotice(command, args) || updatecheck.Suppressed(updatecheck.Options{
		Getenv: updateCheckGetenv, ConfigDisabled: updateCheckConfigDisabled(),
		StdoutTTY: updateCheckStdoutTTY(stdout), Args: args,
	}) {
		return noop
	}
	configPath, err := defaultConfigPath()
	if err != nil {
		return noop
	}
	config, err := loadRuntimeConfig(configPath)
	if err != nil || config.UpdateCheckDisabled {
		return noop
	}
	ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
	result := make(chan desiredNoticeResult, 1)
	go func() {
		instructions, err := readRuntimeUpdateInstructions(ctx, &http.Client{Timeout: updateCheckTimeout}, config)
		if err != nil || instructions.UpdateMode != "notify" || instructions.DesiredRelease == nil || strings.TrimSpace(*instructions.DesiredRelease) == "" {
			result <- desiredNoticeResult{}
			return
		}
		outcome := desiredNoticeResult{suppressLatest: true}
		target := strings.TrimPrefix(strings.TrimSpace(*instructions.DesiredRelease), "v")
		current := localProxyRuntimeVersion()
		if !releaseVersionPattern.MatchString(target) || !releaseVersionPattern.MatchString(current) || compareVersions(current, target) >= 0 {
			result <- outcome
			return
		}
		bundleID, latestProxy, err := resolveLatestRuntimeRelease(&http.Client{Timeout: updateCheckTimeout})
		if err != nil || !releaseVersionPattern.MatchString(latestProxy) || bundleID == "" {
			result <- outcome
			return
		}
		statePath, err := desiredNoticeStatePath()
		if err != nil || !desiredNoticeAllowed(statePath, target, time.Now()) {
			result <- outcome
			return
		}
		if err := recordDesiredNotice(statePath, target, time.Now()); err != nil {
			result <- outcome
			return
		}
		if compareVersions(latestProxy, target) < 0 {
			outcome.message = fmt.Sprintf("Desired kei-proxy version %s is newer than the latest signed bundle (%s); no compatible runtime update is available yet.", target, latestProxy)
			result <- outcome
			return
		}
		outcome.message = fmt.Sprintf("Desired kei-proxy version %s — upgrade explicitly with: kei upgrade --version %s", target, bundleID)
		result <- outcome
	}()
	return func() bool {
		defer cancel()
		select {
		case outcome := <-result:
			if outcome.message != "" {
				fmt.Fprintln(stderr, outcome.message)
			}
			return outcome.suppressLatest
		case <-ctx.Done():
			return false
		}
	}
}
