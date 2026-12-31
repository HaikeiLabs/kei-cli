package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/HaikeiLabs/kei-cli/internal/updatecheck"
)

const defaultReleaseBase = "https://kei-cli-releases.s3.us-east-1.amazonaws.com"

// piUpdateCommand is the exact command that updates the kei-lime-pi Pi
// extension. kei upgrade prints it and never runs it: pi update shells out to
// git over SSH and can prompt for signing, which would hang an unattended
// upgrade.
const piUpdateCommand = "pi update git:github.com/HaikeiLabs/kei-lime-pi"

// piExtensionInstalled reports whether the kei-lime-pi Pi extension is
// configured at user scope. Tests override it; the default reads Pi's user
// settings and never executes pi, git, or ssh.
var piExtensionInstalled = probePiExtensionInstalled

// probePiExtensionInstalled looks for the extension's package reference in
// Pi's user settings (~/.pi/agent/settings.json). Package entries are either
// source strings or objects with a source field, so it checks for the
// repository path anywhere in the file. Project-local installs
// (pi install -l) live in the project's .pi/settings.json and are not
// detected.
func probePiExtensionInstalled() bool {
	home, err := userHomeDirFn()
	if err != nil {
		return false
	}
	data, err := os.ReadFile(filepath.Join(home, ".pi", "agent", "settings.json"))
	if err != nil {
		return false
	}
	return strings.Contains(string(data), "github.com/HaikeiLabs/kei-lime-pi")
}

// printPiUpdateHint reminds a Pi user that kei upgrade never runs pi update
// and prints the exact command to update the extension instead.
func printPiUpdateHint(stdout io.Writer) {
	if !piExtensionInstalled() {
		return
	}
	fmt.Fprintf(stdout, "kei upgrade does not run pi update; to update the Pi extension run: %s\n", piUpdateCommand)
}

var releaseVersionPattern = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[A-Za-z0-9._-]+)?$`)

// runUpgradeCommand installs the published platform binary directly from S3.
// The archive checksum is verified before extraction or replacement.
// usageUpgrade is the kei help entry for kei upgrade.
var usageUpgrade = registerUsage(usageAreaLogin, 50, "kei upgrade [--version VERSION]", "upgrade the CLI to a newer release")

func runUpgradeCommand(args []string, stdout, stderr io.Writer, client *http.Client, executable func() (string, error), getenv func(string) string) int {
	return runUpgradeCommandMode(args, stdout, stderr, client, executable, getenv, true)
}

func runUpgradeCommandMode(args []string, stdout, stderr io.Writer, client *http.Client, executable func() (string, error), getenv func(string) string, requireSignedManifest bool) int {
	lc := newCommandFlags("", "upgrade", "Upgrade the CLI to a newer release", stdout, stderr)
	requested := lc.fs.String("version", "latest", "release version to install (default: latest)")
	force := lc.fs.Bool("force", false, "reinstall even when the running version already matches the target")
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "upgrade accepts no positional arguments")
		return 2
	}
	version := strings.TrimSpace(*requested)
	explicit := version != "latest"
	if explicit {
		if !releaseVersionPattern.MatchString(version) || strings.ContainsAny(version, "/\\") {
			fmt.Fprintln(stderr, "upgrade failed: invalid version; expected VERSION or vVERSION")
			return 2
		}
		version = strings.TrimPrefix(version, "v")
	}
	report := runtimeUpdateReport{}
	if requireSignedManifest {
		report.UpdateTargetState = "failed"
		report.UpdateErrorCode = "unknown"
		defer func() { sendRuntimeUpdateReport(report) }()
	}
	setReportFailure := func(code string) {
		if requireSignedManifest {
			report.UpdateTargetState = "failed"
			report.UpdateErrorCode = code
		}
	}
	osName, arch, err := releasePlatform(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		setReportFailure("unsupported_platform")
		fmt.Fprintf(stderr, "upgrade failed: %v\n", err)
		return 1
	}
	base := releaseBaseURL(getenv)
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Minute}
	}

	current, err := executable()
	if err != nil {
		setReportFailure("install_failed")
		fmt.Fprintf(stderr, "upgrade failed: locate current executable: %v\n", err)
		return 1
	}

	pinnedProxyVersion := ""
	if !explicit {
		if requireSignedManifest {
			version, err = resolveReleaseVersion(client, base, "kei-cli")
		} else {
			version, pinnedProxyVersion, err = upgradeReleaseInfo(client, base)
		}
		if err != nil {
			setReportFailure("download_failed")
			fmt.Fprintf(stderr, "upgrade failed: resolve latest kei release: %v\n", err)
			return 1
		}
	}

	var signedArtifact *runtimeReleaseArtifact
	signedProxyVersion := ""
	if requireSignedManifest {
		manifestURL := fmt.Sprintf("%s/kei-cli/runtime-manifests/%s/manifest.json", base, version)
		manifestData, fetchErr := fetchRelease(client, manifestURL, 1<<20)
		if fetchErr != nil {
			setReportFailure("verification_failed")
			fmt.Fprintf(stderr, "upgrade failed: fetch signed release manifest: %v\n", fetchErr)
			return 1
		}
		signature, fetchErr := fetchRelease(client, manifestURL+".asc", 1<<20)
		if fetchErr != nil {
			setReportFailure("verification_failed")
			fmt.Fprintf(stderr, "upgrade failed: fetch signed release manifest signature: %v\n", fetchErr)
			return 1
		}
		manifest, verifyErr := verifyRuntimeReleaseManifest(manifestData, signature, version)
		if verifyErr != nil {
			setReportFailure("verification_failed")
			fmt.Fprintf(stderr, "upgrade failed: %v\n", verifyErr)
			return 1
		}
		artifact, artifactErr := runtimeArtifactFor(manifest, runtime.GOOS, runtime.GOARCH, version)
		if artifactErr != nil {
			setReportFailure("unsupported_platform")
			fmt.Fprintf(stderr, "upgrade failed: %v\n", artifactErr)
			return 1
		}
		signedArtifact = &artifact
		signedProxyVersion = manifest.Components.KeiProxy
	}

	// Read the versions of the binaries we are about to replace, before we
	// touch them, so the operator can see the transition.
	proxyPath := filepath.Join(filepath.Dir(current), "kei-proxy")
	runningKei, keiKnown := binaryVersion(current, "kei")
	runningProxy, proxyKnown := binaryVersion(proxyPath, "kei-proxy")
	if !keiKnown {
		runningKei = "(unknown)"
	}
	if !proxyKnown {
		runningProxy = "(none)"
	}
	if requireSignedManifest {
		pinnedProxyVersion = signedProxyVersion
	}
	pinnedProxyVersion = strings.TrimPrefix(pinnedProxyVersion, "v")
	keiComparison := 1
	if keiKnown {
		keiComparison = compareVersions(version, runningKei)
	}
	proxyNeedsUpgrade := pinnedProxyVersion != "" && (!proxyKnown || compareVersions(pinnedProxyVersion, runningProxy) > 0)
	keiNeedsUpgrade := !keiKnown || keiComparison > 0 || (*force && keiComparison == 0)
	if keiKnown && keiComparison < 0 && (explicit || !proxyNeedsUpgrade) {
		fmt.Fprintf(stderr, "upgrade failed: target release %s is older than the running version %s\n", version, runningKei)
		return 1
	}
	if !keiNeedsUpgrade && !proxyNeedsUpgrade {
		if requireSignedManifest {
			report.UpdateTargetState = "applied"
			report.UpdateErrorCode = ""
		}
		fmt.Fprintf(stdout, "kei %s is already the latest release; kei-proxy %s is not behind its release pin\n", runningKei, runningProxy)
		printPiUpdateHint(stdout)
		return 0
	}

	cliArchiveName := fmt.Sprintf("kei-cli_%s_%s_%s.tar.gz", version, osName, arch)
	cliArchive, err := fetchVerifiedArchive(client, base, "kei-cli", version, cliArchiveName)
	if err != nil {
		failureCode := "download_failed"
		if strings.Contains(strings.ToLower(err.Error()), "checksum") || strings.Contains(strings.ToLower(err.Error()), "sha-256") {
			failureCode = "verification_failed"
		}
		setReportFailure(failureCode)
		fmt.Fprintf(stderr, "upgrade failed: kei release: %v\n", err)
		return 1
	}
	if signedArtifact != nil {
		if err := verifyArtifactDigest(cliArchive, signedArtifact.SHA256); err != nil {
			setReportFailure("verification_failed")
			fmt.Fprintf(stderr, "upgrade failed: %v\n", err)
			return 1
		}
	}
	var cliStage string
	if keiNeedsUpgrade {
		cliStage, err = extractNamedReleaseBinary(cliArchive, "kei", filepath.Dir(current))
		if err != nil {
			setReportFailure("install_failed")
			fmt.Fprintf(stderr, "upgrade failed: extract kei binary: %v\n", err)
			return 1
		}
		defer os.Remove(cliStage)
	}
	// Install the kei-proxy bundled in the target kei-cli archive, as
	// install.sh does. The release pins it per kei-cli version and the
	// archive checksum covers it, so it is never the latest kei-proxy release
	// and never the pin of a different kei-cli release.
	proxyStage, err := extractNamedReleaseBinary(cliArchive, "kei-proxy", filepath.Dir(proxyPath))
	bundledProxy := err == nil
	if err != nil && !errors.Is(err, errBinaryNotInArchive) {
		setReportFailure("install_failed")
		fmt.Fprintf(stderr, "upgrade failed: extract kei-proxy binary: %v\n", err)
		return 1
	}
	newProxyVersion := runningProxy
	proxyTransition := runningProxy + " (unchanged; release bundles no kei-proxy)"
	installProxy := false
	if bundledProxy {
		defer os.Remove(proxyStage)
		proxyVersion, ok := binaryVersion(proxyStage, "kei-proxy")
		if !ok {
			proxyVersion = "(unknown)"
		}
		if pinnedProxyVersion != "" && proxyVersion != pinnedProxyVersion {
			setReportFailure("verification_failed")
			fmt.Fprintf(stderr, "upgrade failed: bundled kei-proxy version %s does not match release pin %s\n", proxyVersion, pinnedProxyVersion)
			return 1
		}
		installProxy = !proxyKnown || compareVersions(proxyVersion, runningProxy) > 0
		if installProxy {
			newProxyVersion = proxyVersion
			proxyTransition = runningProxy + " -> " + proxyVersion
		} else {
			proxyTransition = fmt.Sprintf("%s (kept; bundled %s is not newer)", runningProxy, proxyVersion)
		}
	} else if requireSignedManifest && pinnedProxyVersion != "" {
		setReportFailure("verification_failed")
		fmt.Fprintf(stderr, "upgrade failed: archive is missing kei-proxy %s from the signed manifest\n", pinnedProxyVersion)
		return 1
	}
	if keiNeedsUpgrade {
		if err := os.Rename(cliStage, current); err != nil {
			setReportFailure("install_failed")
			if os.IsPermission(err) {
				setReportFailure("permission_denied")
			}
			fmt.Fprintf(stderr, "upgrade failed: replace %s: %v\n", current, err)
			return 1
		}
	}
	if installProxy {
		if err := os.Rename(proxyStage, proxyPath); err != nil {
			setReportFailure("install_failed")
			if os.IsPermission(err) {
				setReportFailure("permission_denied")
			}
			fmt.Fprintf(stderr, "upgrade failed: replace %s: %v\n", proxyPath, err)
			return 1
		}
	}
	if requireSignedManifest {
		report.UpdateTargetState = "applied"
		report.UpdateErrorCode = ""
	}
	newKeiVersion := runningKei
	if keiNeedsUpgrade {
		newKeiVersion = version
	}
	fmt.Fprintf(stdout, "kei %s -> %s, kei-proxy %s\n", runningKei, newKeiVersion, proxyTransition)
	// The service (if installed) still runs the pre-upgrade binaries until it
	// is restarted; do that now. A no-op upgrade returned earlier, so this only
	// runs after the binaries were actually replaced.
	if restarted, err := restartRuntimeService(); err != nil {
		setReportFailure("restart_failed")
		fmt.Fprintf(stderr, "warning: could not restart the Kei runtime service: %v\n", err)
	} else if restarted {
		fmt.Fprintf(stdout, "Restarted the Kei runtime service; it now runs kei %s / kei-proxy %s.\n", newKeiVersion, newProxyVersion)
	}
	// The kei-proxy serve agent (if installed) also still runs the pre-upgrade
	// binary until it is restarted; do that now, the same way the runtime
	// service is restarted. A failure is a warning: the upgrade itself
	// succeeded.
	serveAgentRestarted := false
	if restarted, err := restartServeAgent(); err != nil {
		setReportFailure("restart_failed")
		fmt.Fprintf(stderr, "warning: could not restart the kei-proxy serve agent: %v\n", err)
	} else if restarted {
		serveAgentRestarted = true
		fmt.Fprintf(stdout, "Restarted the kei-proxy serve agent (%s).\n", serveAgentNameFor(runtime.GOOS))
	}
	// A serve process started by a harness or by hand is not managed by a
	// service, so the restart above never touched it and it still runs the
	// pre-upgrade binary. Report it; kei never kills it.
	reportUnrestartedServeProcesses(stdout, serveAgentRestarted)
	printPiUpdateHint(stdout)
	return 0
}

// serveProcesses lists the pids of the running kei-proxy serve processes.
// Tests override it; the default reads ps.
var serveProcesses = probeServeProcesses

// probeServeProcesses lists the pids of the running "kei-proxy serve"
// processes, or nothing when ps is unavailable.
func probeServeProcesses() []string {
	out, err := exec.Command("ps", "-ww", "-eo", "pid,etime,command").Output()
	if err != nil {
		return nil
	}
	return serveProcessPIDsFromPS(string(out))
}

// serveProcessPIDsFromPS returns the pids of every "kei-proxy serve" line in
// ps output with "pid,etime,command" columns, skipping the header and lines
// whose elapsed time does not parse. doctor.go's serveProcessStartFromPS reads
// the same processes without their pids.
func serveProcessPIDsFromPS(out string) []string {
	var pids []string
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[0] == "PID" {
			continue
		}
		if !strings.Contains(line, "kei-proxy serve") {
			continue
		}
		if _, ok := parsePSElapsed(fields[1]); !ok {
			continue
		}
		pids = append(pids, fields[0])
	}
	return pids
}

// reportUnrestartedServeProcesses warns when kei-proxy serve processes are
// still running the previous binary after an upgrade: the serve agent restart
// did not happen, so every serve process found was started by a harness or by
// hand and is not managed by a service. It never kills anything.
func reportUnrestartedServeProcesses(stdout io.Writer, serveAgentRestarted bool) {
	if serveAgentRestarted {
		return
	}
	pids := serveProcesses()
	if len(pids) == 0 {
		return
	}
	fmt.Fprintf(stdout, "%d kei-proxy serve process(es) are running the previous binary (not managed by a service). Restart the app that started them (your harness) or run: kill %s; they pick up the new binary on next start.\n", len(pids), strings.Join(pids, " "))
}

func releasePlatform(goos, goarch string) (string, string, error) {
	var osName string
	switch goos {
	case "darwin":
		osName = "macOS"
	case "linux":
		osName = "Linux"
	default:
		return "", "", fmt.Errorf("unsupported operating system %s (releases support macOS and Linux)", goos)
	}
	var arch string
	switch goarch {
	case "amd64":
		arch = "x86_64"
	case "arm64":
		arch = "arm64"
	default:
		return "", "", fmt.Errorf("unsupported architecture %s (releases support amd64 and arm64)", goarch)
	}
	return osName, arch, nil
}

func resolveReleaseVersion(client *http.Client, base, project string) (string, error) {
	data, err := fetchRelease(client, base+"/"+project+"/latest.txt", 4096)
	if err != nil {
		return "", err
	}
	version := strings.TrimSpace(string(data))
	if !releaseVersionPattern.MatchString(version) || strings.ContainsAny(version, "/\\") {
		return "", errors.New("release endpoint returned an invalid version")
	}
	return strings.TrimPrefix(version, "v"), nil
}

// probeUpgradeRelease resolves the latest published kei-cli release and the
// kei-proxy version that release pins, with a short timeout so `kei doctor`
// never hangs on a slow or absent network.
func probeUpgradeRelease() (string, string, error) {
	client := &http.Client{Timeout: 3 * time.Second}
	return upgradeReleaseInfo(client, releaseBaseURL(os.Getenv))
}

// upgradeReleaseInfo fetches <base>/kei-cli/latest.txt through
// resolveReleaseVersion and, best effort, the KEI_PROXY_VERSION file pinning
// the kei-proxy version for that release. proxy is empty when the pin cannot
// be read or does not parse.
func upgradeReleaseInfo(client *http.Client, base string) (string, string, error) {
	latest, err := resolveReleaseVersion(client, base, "kei-cli")
	if err != nil {
		return "", "", err
	}
	proxy := ""
	if data, err := fetchRelease(client, base+"/kei-cli/KEI_PROXY_VERSION", 4096); err == nil {
		if v := strings.TrimPrefix(strings.TrimSpace(string(data)), "v"); releaseVersionPattern.MatchString(v) {
			proxy = v
		}
	}
	return latest, proxy, nil
}

// binaryVersion reports the version a built binary prints for --version,
// from a first line such as "<name> 1.2.3" or "<name> version v1.2.3". It
// returns ok=false when the binary is missing or prints no release version,
// so callers can degrade gracefully.
func binaryVersion(path, name string) (string, bool) {
	out, err := exec.Command(path, "--version").Output()
	if err != nil {
		return "", false
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	fields := strings.Fields(line)
	if len(fields) < 2 || fields[0] != name {
		return "", false
	}
	v := fields[len(fields)-1]
	if !releaseVersionPattern.MatchString(v) {
		return "", false
	}
	return strings.TrimPrefix(v, "v"), true
}

// compareVersions orders two release versions by semver. It returns -1 if a
// is older than b, 0 if they are equal, and 1 if a is newer.
func compareVersions(a, b string) int {
	return updatecheck.Compare(a, b)
}

func fetchVerifiedArchive(client *http.Client, base, project, version, archiveName string) ([]byte, error) {
	prefix := base + "/" + project + "/" + version + "/"
	archive, err := fetchRelease(client, prefix+archiveName, 512<<20)
	if err != nil {
		return nil, fmt.Errorf("download archive: %w", err)
	}
	checksumsName := fmt.Sprintf("%s_%s_checksums.txt", project, version)
	checksums, err := fetchRelease(client, prefix+checksumsName, 1<<20)
	if err != nil {
		return nil, fmt.Errorf("download checksums: %w", err)
	}
	if err := verifyReleaseChecksum(archiveName, archive, checksums); err != nil {
		return nil, err
	}
	return archive, nil
}

func fetchRelease(client *http.Client, url string, limit int64) ([]byte, error) {
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s returned HTTP %s", url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s exceeds size limit", url)
	}
	return data, nil
}

func verifyReleaseChecksum(name string, archive, checksums []byte) error {
	var expected string
	for _, line := range strings.Split(string(checksums), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.TrimPrefix(fields[len(fields)-1], "*") == name {
			if expected != "" {
				return fmt.Errorf("checksums contain duplicate entries for %s", name)
			}
			expected = fields[0]
		}
	}
	if len(expected) != sha256.Size*2 {
		return fmt.Errorf("%s is missing a valid SHA-256 checksum", name)
	}
	if _, err := hex.DecodeString(expected); err != nil {
		return fmt.Errorf("%s has an invalid SHA-256 checksum", name)
	}
	sum := sha256.Sum256(archive)
	if !strings.EqualFold(expected, hex.EncodeToString(sum[:])) {
		return fmt.Errorf("checksum mismatch for %s", name)
	}
	return nil
}

var errBinaryNotInArchive = errors.New("binary not found in release archive")

func extractReleaseBinary(archive []byte, destination string) (string, error) {
	return extractNamedReleaseBinary(archive, "kei", destination)
}

func extractNamedReleaseBinary(archive []byte, binaryName, destination string) (string, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return "", err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		if header.Name != binaryName {
			continue
		}
		if !header.FileInfo().Mode().IsRegular() || header.Size <= 0 || header.Size > 256<<20 {
			return "", errors.New(fmt.Sprintf("archive contains an invalid %s binary", binaryName))
		}
		f, err := os.CreateTemp(destination, ".kei-upgrade-*")
		if err != nil {
			return "", err
		}
		if _, err = io.CopyN(f, tr, header.Size); err == nil {
			err = f.Chmod(0o755)
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			os.Remove(f.Name())
			return "", err
		}
		return f.Name(), nil
	}
	return "", fmt.Errorf("%s: %w", binaryName, errBinaryNotInArchive)
}
