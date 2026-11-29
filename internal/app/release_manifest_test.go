package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func syntheticSigningKey(t *testing.T) (publicKey []byte, fingerprint string, sign func([]byte) []byte) {
	t.Helper()
	gpg, err := exec.LookPath("gpg")
	if err != nil {
		t.Skip("gpg is required for detached-signature tests")
	}
	home, err := os.MkdirTemp("/tmp", "kg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) []byte {
		t.Helper()
		cmd := exec.Command(gpg, append([]string{"--batch", "--no-options", "--no-tty", "--homedir", home}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("gpg %v: %v\n%s", args, err, out)
		}
		return out
	}
	run("--passphrase", "", "--quick-generate-key", "Synthetic Kei Release Test <synthetic@example.invalid>", "ed25519", "sign", "0")
	listing := string(run("--with-colons", "--list-keys"))
	for _, line := range strings.Split(listing, "\n") {
		fields := strings.Split(line, ":")
		if len(fields) > 9 && fields[0] == "fpr" {
			fingerprint = strings.ToUpper(fields[9])
			break
		}
	}
	if fingerprint == "" {
		t.Fatalf("could not read synthetic key fingerprint from %q", listing)
	}
	publicKey = run("--armor", "--export", fingerprint)
	sign = func(data []byte) []byte {
		t.Helper()
		manifestPath := filepath.Join(home, "to-sign.json")
		sigPath := filepath.Join(home, "to-sign.json.asc")
		if err := os.WriteFile(manifestPath, data, 0o600); err != nil {
			t.Fatal(err)
		}
		run("--armor", "--detach-sign", "--output", sigPath, manifestPath)
		sig, err := os.ReadFile(sigPath)
		if err != nil {
			t.Fatal(err)
		}
		return sig
	}
	return publicKey, fingerprint, sign
}

func TestVerifyManifestSignatureSyntheticKey(t *testing.T) {
	publicKey, fingerprint, sign := syntheticSigningKey(t)
	manifest := []byte(`{"schema":"kei.runtime-release-manifest/v1"}`)
	signature := sign(manifest)
	if err := verifyManifestSignature(manifest, signature, publicKey, fingerprint); err != nil {
		t.Fatalf("valid synthetic signature rejected: %v", err)
	}
	if err := verifyManifestSignature(append(append([]byte(nil), manifest...), ' '), signature, publicKey, fingerprint); err == nil {
		t.Fatal("modified manifest passed signature verification")
	}
	if err := verifyManifestSignature(manifest, signature, publicKey, strings.Repeat("0", 40)); err == nil {
		t.Fatal("signature from an unpinned signer was accepted")
	}
}

func TestCommittedReleasePublicKeyFingerprint(t *testing.T) {
	gpg, err := exec.LookPath("gpg")
	if err != nil {
		t.Skip("gpg is required to inspect the committed public key")
	}
	path := filepath.Join(t.TempDir(), "release-public.asc")
	if err := os.WriteFile(path, releaseManifestPublicKey, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(gpg, "--batch", "--show-keys", "--with-colons", path).CombinedOutput()
	if err != nil {
		t.Fatalf("inspect committed public key: %v\n%s", err, out)
	}
	if !bytes.Contains(out, []byte("fpr:::::::::"+releaseSignerFingerprint+":")) {
		t.Fatalf("committed release key does not contain pinned fingerprint %s:\n%s", releaseSignerFingerprint, out)
	}
}

func TestParseRuntimeReleaseManifestAndVerifyArtifactDigest(t *testing.T) {
	manifest := runtimeReleaseManifest{Schema: "kei.runtime-release-manifest/v1", ReleaseID: "v1.2.3"}
	manifest.Components.Kei = "1.2.3"
	manifest.Components.KeiProxy = "0.9.1"
	platforms := []struct{ os, arch, file string }{
		{"darwin", "arm64", "macOS_arm64"}, {"darwin", "amd64", "macOS_x86_64"},
		{"linux", "arm64", "Linux_arm64"}, {"linux", "amd64", "Linux_x86_64"},
	}
	for _, p := range platforms {
		manifest.Artifacts = append(manifest.Artifacts, runtimeReleaseArtifact{
			OS: p.os, Architecture: p.arch,
			Path: fmt.Sprintf("kei-cli/1.2.3/kei-cli_1.2.3_%s.tar.gz", p.file), SHA256: strings.Repeat("a", 64),
		})
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parseRuntimeReleaseManifest(data, "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := runtimeArtifactFor(parsed, "linux", "amd64", "1.2.3")
	if err != nil || artifact.SHA256 != strings.Repeat("a", 64) {
		t.Fatalf("runtimeArtifactFor = %+v, %v", artifact, err)
	}
	archive := []byte("synthetic archive bytes")
	digest := sha256sum(archive)
	if err := verifyArtifactDigest(archive, digest); err != nil {
		t.Fatalf("matching checksum rejected: %v", err)
	}
	if err := verifyArtifactDigest(append(archive, '!'), digest); err == nil {
		t.Fatal("tampered artifact passed signed checksum verification")
	}
	if _, err := parseRuntimeReleaseManifest(data, "9.9.9"); err == nil {
		t.Fatal("manifest for a different target version accepted")
	}
}

func sha256sum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestUpgradeApplyRequiresExplicitSignedManifest(t *testing.T) {
	current, _ := installedPair(t, "0.1.0", "0.1.0")
	var stdout, stderr bytes.Buffer
	code := runUpgradeCommandMode(nil, &stdout, &stderr, nil, func() (string, error) { return current, nil }, func(string) string { return "https://release.test" }, true, true)
	if code != 2 || !strings.Contains(stderr.String(), "requires an explicit --version") {
		t.Fatalf("apply without version = %d, stdout %q stderr %q", code, stdout.String(), stderr.String())
	}
}

func TestLatestUpgradeVerifiesSyntheticSignedManifestAndArtifact(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	reports := 0
	reportServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic-runtime-token" {
			t.Errorf("report request auth = %q", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/api/v1/runtime/update-instructions":
			if r.Method != http.MethodGet {
				t.Errorf("instructions method = %s", r.Method)
			}
			_, _ = w.Write([]byte(`{"desired_runtime_release":null,"runtime_update_mode":"report","version_reporter_id":"primary-runtime"}`))
		case "/api/v1/runtime:heartbeat":
			reports++
			if r.Method != http.MethodPost {
				t.Errorf("report method = %s", r.Method)
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body["version_reporter_id"] != "primary-runtime" || body["update_target_state"] != "applied" || body["runtime_version"] != nil || body["kei_version"] != nil || body["kei_proxy_version"] != nil {
				t.Errorf("success report must contain update state only, got %#v", body)
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer reportServer.Close()
	writeRuntimeUpdateConfig(t, reportServer.URL)
	oldSysCommand := sysCommand
	t.Cleanup(func() { sysCommand = oldSysCommand })
	sysCommand = func(string, ...string) *exec.Cmd { return exec.Command("true") }
	publicKey, fingerprint, sign := syntheticSigningKey(t)
	oldVerifier := verifyRuntimeReleaseManifest
	t.Cleanup(func() { verifyRuntimeReleaseManifest = oldVerifier })
	verifyRuntimeReleaseManifest = func(data, signature []byte, version string) (runtimeReleaseManifest, error) {
		if err := verifyManifestSignature(data, signature, publicKey, fingerprint); err != nil {
			return runtimeReleaseManifest{}, err
		}
		return parseRuntimeReleaseManifest(data, version)
	}
	archive, digest := releaseTestBundle(t, "kei", versionScriptBody("kei", "0.2.0"), "kei-proxy", versionScriptBody("kei-proxy", "0.2.0"))
	version := "0.2.0"
	osName, arch, _ := releasePlatform(runtime.GOOS, runtime.GOARCH)
	manifest := runtimeReleaseManifest{Schema: "kei.runtime-release-manifest/v1", ReleaseID: "v" + version}
	manifest.Components.Kei = version
	manifest.Components.KeiProxy = version
	for _, p := range []struct{ goos, goarch, suffix string }{
		{"darwin", "arm64", "macOS_arm64"}, {"darwin", "amd64", "macOS_x86_64"},
		{"linux", "arm64", "Linux_arm64"}, {"linux", "amd64", "Linux_x86_64"},
	} {
		sha := strings.Repeat("0", 64)
		if p.goos == runtime.GOOS && p.goarch == runtime.GOARCH {
			sha = digest
		}
		manifest.Artifacts = append(manifest.Artifacts, runtimeReleaseArtifact{OS: p.goos, Architecture: p.goarch, Path: fmt.Sprintf("kei-cli/%s/kei-cli_%s_%s.tar.gz", version, version, p.suffix), SHA256: sha})
	}
	manifestData, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	signature := sign(manifestData)
	var requested []string
	client := releaseTestClient(func(url string) (int, []byte) {
		requested = append(requested, url)
		switch {
		case strings.HasSuffix(url, "/kei-cli/latest.txt"):
			return http.StatusOK, []byte(version)
		case strings.HasSuffix(url, "/runtime-manifests/0.2.0/manifest.json"):
			return http.StatusOK, manifestData
		case strings.HasSuffix(url, "/runtime-manifests/0.2.0/manifest.json.asc"):
			return http.StatusOK, signature
		case strings.HasSuffix(url, "/kei-cli/0.2.0/kei-cli_0.2.0_"+osName+"_"+arch+".tar.gz"):
			return http.StatusOK, archive
		case strings.HasSuffix(url, "/kei-cli/0.2.0/kei-cli_0.2.0_checksums.txt"):
			name := fmt.Sprintf("kei-cli_%s_%s_%s.tar.gz", version, osName, arch)
			return http.StatusOK, []byte(fmt.Sprintf("%s  %s\n", digest, name))
		default:
			return http.StatusNotFound, nil
		}
	})
	current, _ := installedPair(t, "0.1.0", "0.1.0")
	var stdout, stderr bytes.Buffer
	code := runUpgradeCommand(nil, &stdout, &stderr, client, func() (string, error) { return current, nil }, func(string) string { return "https://release.test" })
	if code != 0 {
		t.Fatalf("signed apply exit %d, stdout %q stderr %q", code, stdout.String(), stderr.String())
	}
	if got, ok := binaryVersion(current, "kei"); !ok || got != version {
		t.Fatalf("installed kei version = %q, %v; want %s", got, ok, version)
	}
	if !strings.Contains(strings.Join(requested, "\n"), "runtime-manifests/0.2.0/manifest.json.asc") {
		t.Fatal("signed apply did not fetch detached manifest signature")
	}
	if reports != 1 {
		t.Fatalf("configured authoritative reporter received %d reports, want 1", reports)
	}
}

func TestLatestUpgradeFailsClosedWhenManifestMissing(t *testing.T) {
	current, _ := installedPair(t, "0.1.0", "0.1.0")
	client := releaseTestClient(func(url string) (int, []byte) {
		if strings.HasSuffix(url, "/kei-cli/latest.txt") {
			return http.StatusOK, []byte("0.2.0")
		}
		return http.StatusNotFound, nil
	})
	var stdout, stderr bytes.Buffer
	code := runUpgradeCommand(nil, &stdout, &stderr, client, func() (string, error) { return current, nil }, func(string) string { return "https://release.test" })
	if code == 0 || !strings.Contains(stderr.String(), "fetch signed release manifest") {
		t.Fatalf("latest without manifest exit %d, stdout %q stderr %q", code, stdout.String(), stderr.String())
	}
	if got, ok := binaryVersion(current, "kei"); !ok || got != "0.1.0" {
		t.Fatalf("missing manifest changed installed kei to %q, %v", got, ok)
	}
}

func TestNormalVersionedUpgradeFailsClosedWhenManifestMissing(t *testing.T) {
	current, _ := installedPair(t, "0.1.0", "0.1.0")
	client := releaseTestClient(func(string) (int, []byte) { return http.StatusNotFound, nil })
	var stdout, stderr bytes.Buffer
	code := runUpgradeCommand([]string{"--version", "0.2.0"}, &stdout, &stderr, client, func() (string, error) { return current, nil }, func(string) string { return "https://release.test" })
	if code == 0 || !strings.Contains(stderr.String(), "fetch signed release manifest") {
		t.Fatalf("explicit version without manifest exit %d, stdout %q stderr %q", code, stdout.String(), stderr.String())
	}
	if got, ok := binaryVersion(current, "kei"); !ok || got != "0.1.0" {
		t.Fatalf("missing manifest changed installed kei to %q, %v", got, ok)
	}
}

func TestUpgradeApplyRejectsBadSignatureBeforeReplacingBinary(t *testing.T) {
	current, _ := installedPair(t, "0.1.0", "0.1.0")
	client := releaseTestClient(func(url string) (int, []byte) {
		if strings.HasSuffix(url, "/runtime-manifests/0.2.0/manifest.json") {
			return http.StatusOK, []byte(`{}`)
		}
		if strings.HasSuffix(url, "/runtime-manifests/0.2.0/manifest.json.asc") {
			return http.StatusOK, []byte("not a signature")
		}
		return http.StatusNotFound, nil
	})
	var stdout, stderr bytes.Buffer
	code := runUpgradeCommand([]string{"--version", "0.2.0"}, &stdout, &stderr, client, func() (string, error) { return current, nil }, func(string) string { return "https://release.test" })
	if code == 0 || !strings.Contains(stderr.String(), "signature verification failed") {
		t.Fatalf("bad signature apply exit %d, stdout %q stderr %q", code, stdout.String(), stderr.String())
	}
	if got, ok := binaryVersion(current, "kei"); !ok || got != "0.1.0" {
		t.Fatalf("bad signature changed installed kei to %q, %v", got, ok)
	}
}
