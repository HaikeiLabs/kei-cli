package app

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const releaseSignerFingerprint = "BA6DF1D58BA30A692EABFA6F12604CCEDB8C42AF"

//go:embed keys/kei-cli-release-public.asc
var releaseKeyFS embed.FS

var releaseManifestPublicKey = func() []byte {
	key, _ := releaseKeyFS.ReadFile("keys/kei-cli-release-public.asc")
	return key
}()
var verifyRuntimeReleaseManifest = verifySignedReleaseManifest

var checksumPattern = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

type runtimeReleaseManifest struct {
	Schema     string `json:"schema"`
	ReleaseID  string `json:"release_id"`
	Components struct {
		Kei      string `json:"kei"`
		KeiProxy string `json:"kei-proxy"`
	} `json:"components"`
	Artifacts []runtimeReleaseArtifact `json:"artifacts"`
}

type runtimeReleaseArtifact struct {
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	Path         string `json:"path"`
	SHA256       string `json:"sha256"`
}

func parseRuntimeReleaseManifest(data []byte, version string) (runtimeReleaseManifest, error) {
	var m runtimeReleaseManifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, fmt.Errorf("decode runtime release manifest: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return m, errors.New("runtime release manifest contains trailing data")
	}
	if m.Schema != "kei.runtime-release-manifest/v1" {
		return m, fmt.Errorf("unsupported runtime release manifest schema %q", m.Schema)
	}
	if m.ReleaseID != "v"+version || m.Components.Kei != version || !releaseVersionPattern.MatchString(m.Components.KeiProxy) {
		return m, errors.New("runtime release manifest does not match requested version")
	}
	if len(m.Artifacts) != 4 {
		return m, errors.New("runtime release manifest must contain all four platform artifacts")
	}
	seen := map[string]bool{}
	for _, a := range m.Artifacts {
		key := a.OS + "/" + a.Architecture
		if seen[key] {
			return m, fmt.Errorf("duplicate runtime release artifact for %s", key)
		}
		seen[key] = true
		if !checksumPattern.MatchString(a.SHA256) || !strings.HasPrefix(a.Path, "kei-cli/"+version+"/") || strings.Contains(a.Path, "..") || strings.ContainsAny(a.Path, "\\\\:") || filepath.IsAbs(a.Path) {
			return m, fmt.Errorf("invalid artifact metadata for %s", key)
		}
	}
	return m, nil
}

func runtimeArtifactFor(m runtimeReleaseManifest, goos, goarch, version string) (runtimeReleaseArtifact, error) {
	osName, arch, err := releasePlatform(goos, goarch)
	if err != nil {
		return runtimeReleaseArtifact{}, err
	}
	want := fmt.Sprintf("kei-cli_%s_%s_%s.tar.gz", version, osName, arch)
	for _, artifact := range m.Artifacts {
		if artifact.OS == goos && artifact.Architecture == goarch {
			if artifact.Path != "kei-cli/"+version+"/"+want {
				return runtimeReleaseArtifact{}, errors.New("runtime release manifest artifact path does not match platform and version")
			}
			return artifact, nil
		}
	}
	return runtimeReleaseArtifact{}, fmt.Errorf("runtime release manifest has no artifact for %s/%s", goos, goarch)
}

func verifyManifestSignature(data, signature, publicKey []byte, expectedFingerprint string) error {
	gpg, err := exec.LookPath("gpg")
	if err != nil {
		return errors.New("gpg is required to verify the signed runtime release manifest")
	}
	home, err := os.MkdirTemp("", "kei-release-verify-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	if err := os.Chmod(home, 0o700); err != nil {
		return err
	}
	keyPath := filepath.Join(home, "release-public.asc")
	manifestPath := filepath.Join(home, "manifest.json")
	signaturePath := filepath.Join(home, "manifest.json.asc")
	for path, content := range map[string][]byte{keyPath: publicKey, manifestPath: data, signaturePath: signature} {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			return err
		}
	}
	cmd := exec.Command(gpg, "--batch", "--no-options", "--no-tty", "--homedir", home, "--import", keyPath)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("import release verification key: %w: %s", err, strings.TrimSpace(string(output)))
	}
	cmd = exec.Command(gpg, "--batch", "--no-options", "--no-tty", "--homedir", home, "--status-fd=1", "--verify", signaturePath, manifestPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("runtime release manifest signature verification failed: %w", err)
	}
	for _, line := range strings.Split(string(output), "\n") {
		if !strings.HasPrefix(line, "[GNUPG:] VALIDSIG ") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "[GNUPG:] "))
		if len(fields) < 2 {
			break
		}
		signer := strings.ToUpper(fields[1])
		primary := ""
		if len(fields) >= 12 {
			primary = strings.ToUpper(fields[len(fields)-1])
		}
		if signer != expectedFingerprint && primary != expectedFingerprint {
			return fmt.Errorf("manifest signature signer fingerprint %s does not match pinned release signer", signer)
		}
		return nil
	}
	return errors.New("gpg did not report a valid manifest signature")
}

func verifySignedReleaseManifest(data, signature []byte, version string) (runtimeReleaseManifest, error) {
	if len(releaseManifestPublicKey) == 0 {
		return runtimeReleaseManifest{}, errors.New("pinned release verification key is unavailable")
	}
	if err := verifyManifestSignature(data, signature, releaseManifestPublicKey, releaseSignerFingerprint); err != nil {
		return runtimeReleaseManifest{}, err
	}
	return parseRuntimeReleaseManifest(data, version)
}

func verifyArtifactDigest(archive []byte, expected string) error {
	if !checksumPattern.MatchString(expected) {
		return errors.New("signed manifest contains an invalid SHA-256 checksum")
	}
	sum := sha256.Sum256(archive)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), expected) {
		return errors.New("artifact SHA-256 does not match signed runtime release manifest")
	}
	return nil
}
