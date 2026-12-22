package app

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/HaikeiLabs/kei-cli/internal/updatecheck"
)

// piMinToolCallVersion is the first kei-lime-pi release that sends the Pi
// session as caller metadata on each policy check (kei-lime-pi#33). Older
// copies still pass policy checks, but the console counts none of their tool
// calls (HAI-1389).
const piMinToolCallVersion = "0.1.5"

const (
	piExtensionRepo        = "github.com/HaikeiLabs/kei-lime-pi"
	piExtensionPackageName = "@haikeilabs/kei-lime-pi"
	piInstallCommand       = "pi install git:" + piExtensionRepo
)

// piAgentDir is Pi's user config directory, resolved the way Pi does:
// PI_CODING_AGENT_DIR when set, otherwise ~/.pi/agent.
func piAgentDir(p doctorProbes) (string, bool) {
	if p.getenv != nil {
		if dir := p.getenv("PI_CODING_AGENT_DIR"); dir != "" {
			if strings.HasPrefix(dir, "~/") {
				if home, err := p.home(); err == nil {
					dir = filepath.Join(home, dir[2:])
				}
			}
			return dir, true
		}
	}
	home, err := p.home()
	if err != nil {
		return "", false
	}
	return filepath.Join(home, ".pi", "agent"), true
}

// piPackageSources returns the source of every package in Pi's user
// settings. An entry is a source string or an object with a source field.
func piPackageSources(data []byte) ([]string, bool) {
	var settings struct {
		Packages []json.RawMessage `json:"packages"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, false
	}
	var sources []string
	for _, raw := range settings.Packages {
		var source string
		if json.Unmarshal(raw, &source) == nil {
			sources = append(sources, source)
			continue
		}
		var entry struct {
			Source string `json:"source"`
		}
		if json.Unmarshal(raw, &entry) == nil && entry.Source != "" {
			sources = append(sources, entry.Source)
		}
	}
	return sources, true
}

// isLocalPiSource reports whether a Pi package source is a local path rather
// than an npm, git or URL source.
func isLocalPiSource(source string) bool {
	for _, prefix := range []string{"npm:", "git:", "http://", "https://", "ssh://", "git@"} {
		if strings.HasPrefix(source, prefix) {
			return false
		}
	}
	return source != ""
}

// readPiPackage reads the name and version from a package directory's
// package.json; ok is false when it cannot be read or parsed.
func readPiPackage(p doctorProbes, dir string) (name, version string, ok bool) {
	data, err := p.readFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return "", "", false
	}
	var pkg struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &pkg) != nil {
		return "", "", false
	}
	return pkg.Name, pkg.Version, true
}

// checkPiExtension warns when the installed kei-lime-pi Pi extension is too
// old to report Pi tool calls to the console. It reads Pi's user settings and
// the installed package.json only; it never runs pi, git or ssh. ok is false,
// and the check prints nothing, when Pi or the extension is not installed at
// user scope.
func checkPiExtension(p doctorProbes) (doctorResult, bool) {
	agentDir, ok := piAgentDir(p)
	if !ok {
		return doctorResult{}, false
	}
	data, err := p.readFile(filepath.Join(agentDir, "settings.json"))
	if err != nil {
		return doctorResult{}, false
	}
	sources, ok := piPackageSources(data)
	if !ok {
		return doctorResult{}, false
	}
	updateFix := piUpdateCommand + ", then restart open Pi sessions"
	for _, source := range sources {
		if strings.Contains(source, piExtensionRepo) {
			// Pi clones git packages to <agentDir>/git/<host>/<path>.
			_, version, _ := readPiPackage(p, filepath.Join(agentDir, "git", filepath.FromSlash(piExtensionRepo)))
			return piExtensionResult(version, updateFix), true
		}
	}
	for _, source := range sources {
		if !isLocalPiSource(source) {
			continue
		}
		dir := source
		if strings.HasPrefix(dir, "~/") {
			if home, err := p.home(); err == nil {
				dir = filepath.Join(home, dir[2:])
			}
		} else if !filepath.IsAbs(dir) {
			dir = filepath.Join(agentDir, dir)
		}
		name, version, ok := readPiPackage(p, dir)
		if !ok || name != piExtensionPackageName {
			continue
		}
		fix := fmt.Sprintf("pi remove %s && %s, then restart open Pi sessions", source, piInstallCommand)
		return piExtensionResult(version, fix), true
	}
	return doctorResult{}, false
}

func piExtensionResult(version, fix string) doctorResult {
	r := doctorResult{Name: "pi extension", Fix: fix}
	switch {
	case !releaseVersionPattern.MatchString(version):
		r.Status = doctorWarn
		r.Detail = fmt.Sprintf("kei-lime-pi installed version unknown; %s or newer is needed to report Pi tool calls to the console", piMinToolCallVersion)
	case updatecheck.Compare(version, piMinToolCallVersion) < 0:
		r.Status = doctorWarn
		r.Detail = fmt.Sprintf("kei-lime-pi %s installed; %s or newer is needed to report Pi tool calls to the console", version, piMinToolCallVersion)
	default:
		r.Status = doctorPass
		r.Detail = fmt.Sprintf("kei-lime-pi %s installed (reports Pi tool calls)", version)
	}
	return r
}
