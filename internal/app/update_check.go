package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/HaikeiLabs/kei-cli/internal/updatecheck"
)

const (
	// updateCheckStateFile caches the daily release lookup next to the other
	// kei state files in the config dir.
	updateCheckStateFile = "kei-update-check.json"
	// updateCheckTimeout bounds the release lookup, and how long a command
	// waits for it after the command itself finished.
	updateCheckTimeout = 1500 * time.Millisecond
)

// The update check's seams, replaced in tests.
var (
	updateCheckGetenv         = os.Getenv
	updateCheckStatePath      = defaultUpdateCheckStatePath
	updateCheckResolve        = resolveLatestRelease
	updateCheckInstalledProxy = installedProxyVersion
	updateCheckConfigDisabled = func() bool {
		path, err := defaultConfigPath()
		return err == nil && configDisablesUpdateCheck(path)
	}
	updateCheckStdoutTTY = writerIsTerminalAny
)

// updateNoticeSkips are the commands that never print the per-command
// notice: they print versions themselves, or must stay minimal.
var updateNoticeSkips = map[string]bool{
	"": true, "help": true, "--help": true, "-h": true,
	"version": true, "--version": true, "-v": true,
	"upgrade": true, "doctor": true, "login": true,
}

func writerIsTerminalAny(w any) bool {
	writer, ok := w.(io.Writer)
	return ok && writerIsTerminal(writer)
}

func defaultUpdateCheckStatePath() (string, error) {
	configPath, err := defaultConfigPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(configPath), updateCheckStateFile), nil
}

// configDisablesUpdateCheck reports whether the kei config file sets
// update_check: false. A missing or unreadable config leaves the check on.
func configDisablesUpdateCheck(path string) bool {
	config, err := loadRuntimeConfig(path)
	return err == nil && config.UpdateCheckDisabled
}

// releaseBaseURL is where kei upgrade reads releases: the published release
// index, or AWS_S3_RELEASES_URL_BASE when set.
func releaseBaseURL(getenv func(string) string) string {
	if base := strings.TrimRight(getenv("AWS_S3_RELEASES_URL_BASE"), "/"); base != "" {
		return base
	}
	return defaultReleaseBase
}

// resolveLatestRelease reads the release index kei upgrade uses: latest.txt
// and the kei-proxy version that release pins.
func resolveLatestRelease(ctx context.Context) (updatecheck.Versions, error) {
	client := &http.Client{Timeout: updateCheckTimeout}
	if deadline, ok := ctx.Deadline(); ok {
		client.Timeout = time.Until(deadline)
	}
	kei, proxy, err := upgradeReleaseInfo(client, releaseBaseURL(os.Getenv))
	if err != nil {
		return updatecheck.Versions{}, err
	}
	return updatecheck.Versions{Kei: kei, Proxy: proxy}, nil
}

// installedProxyVersion is the version of the kei-proxy kei upgrade manages
// (next to kei), falling back to the one on PATH; "" when none is found.
func installedProxyVersion() string {
	candidates := []string{}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "kei-proxy"))
	}
	if path, err := exec.LookPath("kei-proxy"); err == nil {
		candidates = append(candidates, path)
	}
	for _, path := range candidates {
		if v, ok := binaryVersion(path, "kei-proxy"); ok {
			return v
		}
	}
	return ""
}

func updateCheckDebug(stderr io.Writer) func(string, ...any) {
	if updateCheckGetenv("KEI_DEBUG") == "" {
		return nil
	}
	return func(format string, args ...any) {
		_, _ = fmt.Fprintf(stderr, "kei debug: "+format+"\n", args...)
	}
}

func newUpdateChecker(stderr io.Writer) (updatecheck.Checker, bool) {
	path, err := updateCheckStatePath()
	if err != nil {
		return updatecheck.Checker{}, false
	}
	return updatecheck.Checker{StatePath: path, Resolve: updateCheckResolve, Debug: updateCheckDebug(stderr)}, true
}

func cliVersion(version string) string {
	return strings.TrimPrefix(strings.TrimSpace(version), "v")
}

// startUpdateNotice starts the policy and daily release checks alongside the
// command. Afterward, an active notify target takes precedence over the generic
// latest-release notice. Both remain local, best-effort notices and wait only
// until their respective short timeouts.
func skipUpdateNotice(command string, args []string) bool {
	return updateNoticeSkips[command] || (command == "runtime" && len(args) > 0 && args[0] == "update")
}

func startUpdateNotice(command string, args []string, stdout, stderr io.Writer, version string) func() {
	desiredFinish := startDesiredReleaseNotice(command, args, stdout, stderr, version)
	if skipUpdateNotice(command, args) || updatecheck.Suppressed(updatecheck.Options{
		Getenv:         updateCheckGetenv,
		ConfigDisabled: updateCheckConfigDisabled(),
		StdoutTTY:      updateCheckStdoutTTY(stdout),
		Args:           args,
	}) {
		return func() { desiredFinish() }
	}
	var debug strings.Builder
	checker, ok := newUpdateChecker(&debug)
	if !ok {
		return func() { desiredFinish() }
	}
	ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
	latestReady := make(chan struct{}, 1)
	go func() {
		checker.Latest(ctx)
		latestReady <- struct{}{}
	}()
	return func() {
		defer cancel()
		latestLoaded := false
		select {
		case <-latestReady:
			latestLoaded = true
		case <-ctx.Done():
		}
		if desiredFinish() || !latestLoaded {
			return
		}
		line := checker.Notice(ctx, func() updatecheck.Versions {
			return updatecheck.Versions{Kei: cliVersion(version), Proxy: updateCheckInstalledProxy()}
		})
		out := debug.String()
		if line != "" {
			out += line + "\n"
		}
		_, _ = io.WriteString(stderr, out)
	}
}

// writeLoginUpdateSummary prints optional CLI and proxy release information
// after a successful login. It never fails login when the release lookup fails.
func writeLoginUpdateSummary(ctx context.Context, stdout io.Writer, version string) {
	var summary updatecheck.LoginSummary
	if !updatecheck.Disabled(updateCheckGetenv, updateCheckConfigDisabled()) {
		if checker, ok := newUpdateChecker(os.Stderr); ok {
			checkCtx, cancel := context.WithTimeout(ctx, updateCheckTimeout)
			latest, ok := checker.Latest(checkCtx)
			cancel()
			if ok {
				summary.HaveLatest = true
				summary.Status = updatecheck.Status{
					Installed: updatecheck.Versions{Kei: cliVersion(version), Proxy: updateCheckInstalledProxy()},
					Latest:    latest,
				}
			}
		}
	}
	updatecheck.WriteLoginSummary(stdout, summary)
}
