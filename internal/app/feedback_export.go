package app

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/HaikeiLabs/kei-connector-runtime/transcripts"
)

// TranscriptDeps holds the injectable dependencies used by feedback export.
type TranscriptDeps struct {
	HomeDir  string
	Cwd      string
	CacheDir string
	Getenv   func(string) string
	RunCmd   func(ctx context.Context, name string, args ...string) ([]byte, error)
	// ReadFile is used only to read the located transcript for redaction. It
	// never reads Kei config or keychain data.
	ReadFile func(path string) ([]byte, error)
}

type TranscriptLocator = transcripts.Locator

type feedbackTranscriptLocator struct {
	transcripts.Locator
	originalCwd string
	locatorCwd  string
}

func (l feedbackTranscriptLocator) Locate(ctx context.Context, sessionID string) (string, error) {
	path, err := l.Locator.Locate(ctx, sessionID)
	if err != nil && l.locatorCwd != l.originalCwd {
		err = fmt.Errorf("%s", strings.ReplaceAll(err.Error(), l.locatorCwd, l.originalCwd))
	}
	return path, err
}

// newTranscriptLocator delegates all harness-specific discovery to the
// runtime's public transcripts module. Claude Code historically replaces
// underscores and dots as well as separators in encoded project paths; retain
// that CLI behavior by normalizing only the path passed to the shared locator.
func newTranscriptLocator(kind string, deps *TranscriptDeps) (TranscriptLocator, error) {
	sharedDeps := transcripts.LocatorDeps{
		HomeDir:  deps.HomeDir,
		Cwd:      deps.Cwd,
		CacheDir: deps.CacheDir,
		Getenv:   deps.Getenv,
		RunCmd:   deps.RunCmd,
	}
	if kind == "claude" {
		sharedDeps.Cwd = strings.NewReplacer("_", "-", ".", "-").Replace(deps.Cwd)
	}
	locator, err := transcripts.NewLocator(kind, sharedDeps)
	if err != nil {
		return nil, err
	}
	return feedbackTranscriptLocator{Locator: locator, originalCwd: deps.Cwd, locatorCwd: sharedDeps.Cwd}, nil
}

// trimTranscriptTurns trims the transcript file at path in place, keeping the
// newest turns. When last > 0 only the last `last` turns (lines) are kept.
// Independently, when the file is larger than budget bytes, the oldest turns
// are dropped until the newest turns that fit remain. It returns the number of
// turns dropped by the size budget: the --last selection is intentional, not
// an over-limit trim, so it is not counted. Every transcript the export
// produces is line-oriented (one turn per line), whatever the harness kind.
func trimTranscriptTurns(path string, last int, budget int64) (int, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("read transcript: %w", err)
	}
	trimmed, removed := trimTranscriptContent(content, last, budget)
	if removed == 0 && bytes.Equal(trimmed, content) {
		return 0, nil
	}
	if err := os.WriteFile(path, trimmed, 0o600); err != nil {
		return 0, fmt.Errorf("write trimmed transcript: %w", err)
	}
	return removed, nil
}

// trimTranscriptContent keeps the newest turns of a line-oriented transcript.
// A turn is one line, including its newline. When last > 0, only the last
// `last` lines are kept. Independently, when the kept content exceeds budget
// bytes, the oldest lines are dropped until it fits; the newest line is always
// kept, even when it alone exceeds the budget (the request-size check then
// reports the file as over the limit rather than uploading an empty file). It
// returns the trimmed content and how many lines the budget dropped.
func trimTranscriptContent(content []byte, last int, budget int64) ([]byte, int) {
	lines := splitTranscriptLines(content)
	if last > 0 && len(lines) > last {
		lines = lines[len(lines)-last:]
	}
	kept := 0
	total := int64(0)
	for kept < len(lines) {
		size := int64(len(lines[len(lines)-1-kept]))
		if total+size > budget && kept > 0 {
			break
		}
		total += size
		kept++
	}
	removed := len(lines) - kept
	return []byte(strings.Join(lines[len(lines)-kept:], "")), removed
}

// splitTranscriptLines splits content into turn lines, each keeping its
// trailing newline (the last line may be without one). Joining the result
// reproduces the original content byte for byte.
func splitTranscriptLines(content []byte) []string {
	var lines []string
	for len(content) > 0 {
		index := bytes.IndexByte(content, '\n')
		if index < 0 {
			lines = append(lines, string(content))
			break
		}
		lines = append(lines, string(content[:index+1]))
		content = content[index+1:]
	}
	return lines
}

// redactSessionFile reads the transcript at path, redacts it, and writes the
// redacted content to a temporary file in the user cache. counter disambiguates
// files that share a basename. It returns the path to the redacted file, the
// redaction counts, whether a Kei runtime token leak was detected, and a
// cleanup function that removes the redacted file. The original file is never
// modified. The transcript is read through deps.ReadFile, the only read path in
// the export; it never reads the Kei config or the keychain.
func redactSessionFile(path string, counter int, deps *TranscriptDeps) (string, map[string]int, bool, func(), error) {
	readFile := deps.ReadFile
	if readFile == nil {
		readFile = os.ReadFile
	}
	content, err := readFile(path)
	if err != nil {
		return "", nil, false, nil, fmt.Errorf("read transcript: %w", err)
	}
	result := RedactTranscript(content)
	if err := os.MkdirAll(deps.CacheDir, 0o700); err != nil {
		return "", nil, false, nil, fmt.Errorf("create export directory: %w", err)
	}
	outPath := filepath.Join(deps.CacheDir, fmt.Sprintf("redacted-%d-%s", counter, filepath.Base(path)))
	if err := os.WriteFile(outPath, result.Content, 0o600); err != nil {
		return "", nil, false, nil, fmt.Errorf("write redacted transcript: %w", err)
	}
	cleanup := func() { _ = os.Remove(outPath) }
	return outPath, result.Counts, result.RuntimeTokenLeak, cleanup, nil
}

// exportTranscript locates the harness transcript, redacts it, and writes the
// redacted content to a temporary file in the user cache. It returns the path
// to the redacted file, the redaction counts, the located transcript's base
// name (for the upload filename), whether a Kei runtime token leak was
// detected, and a cleanup function that removes any temporary files the export
// created.
func exportTranscript(ctx context.Context, kind, sessionID string, deps *TranscriptDeps) (string, map[string]int, string, bool, func(), error) {
	locator, err := newTranscriptLocator(kind, deps)
	if err != nil {
		return "", nil, "", false, nil, err
	}
	path, err := locator.Locate(ctx, sessionID)
	if err != nil {
		return "", nil, "", false, nil, err
	}
	outPath, counts, leak, cleanup, err := redactSessionFile(path, 0, deps)
	if err != nil {
		return "", nil, "", false, nil, err
	}
	fullCleanup := func() {
		cleanup()
		if path != outPath && strings.HasPrefix(path, deps.CacheDir+string(filepath.Separator)) {
			_ = os.Remove(path)
		}
	}
	return outPath, counts, filepath.Base(path), leak, fullCleanup, nil
}

// RedactionResult is the outcome of redacting a transcript. Counts holds the
// number of redactions per routine pattern. RuntimeTokenLeak reports whether a
// Kei runtime token (KEI_RUNTIME_TOKEN or kh_live_*) was found; such a value is
// a leak, not a routine redaction, so it is reported separately and never
// folded into Counts.
type RedactionResult struct {
	Content          []byte
	Counts           map[string]int
	RuntimeTokenLeak bool
}

// RedactTranscript redacts known secret patterns from content and returns the
// redacted content, a count of redactions per routine pattern, and whether a
// Kei runtime token leak was detected.
func RedactTranscript(content []byte) RedactionResult {
	counts := map[string]int{}
	leak := false
	for _, rule := range redactionRules {
		var n int
		content, n = rule.Apply(content)
		if n > 0 {
			if rule.Leak {
				leak = true
			} else {
				counts[rule.Name] = n
			}
		}
	}
	return RedactionResult{Content: content, Counts: counts, RuntimeTokenLeak: leak}
}

// redactionRule redacts one class of secret from transcript content. When Leak
// is set, a match marks the result as a runtime-token leak instead of being
// counted as a routine redaction.
type redactionRule struct {
	Name  string
	Leak  bool
	Apply func(content []byte) (newContent []byte, count int)
}

// redactPattern builds a rule that replaces every match of pattern with
// replacement, counting each match.
func redactPattern(pattern, replacement string) func(content []byte) (newContent []byte, count int) {
	re := regexp.MustCompile(pattern)
	return func(content []byte) ([]byte, int) {
		s := string(content)
		matches := re.FindAllString(s, -1)
		if len(matches) == 0 {
			return content, 0
		}
		return []byte(re.ReplaceAllString(s, replacement)), len(matches)
	}
}

var (
	privateKeyBlockRe = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.+?-----END [A-Z ]*PRIVATE KEY-----`)
	privateKeyLineRe  = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)
)

func redactPrivateKeyBlocks(content []byte) ([]byte, int) {
	s := string(content)
	count := len(privateKeyBlockRe.FindAllString(s, -1))
	s = privateKeyBlockRe.ReplaceAllString(s, "[REDACTED:private_key]")
	count += len(privateKeyLineRe.FindAllString(s, -1))
	s = privateKeyLineRe.ReplaceAllString(s, "[REDACTED:private_key]")
	if count == 0 {
		return content, 0
	}
	return []byte(s), count
}

// redactionRules are applied in order; more specific patterns run first so a
// value is counted against the most specific rule that matches it.
var redactionRules = []redactionRule{
	{Name: "private_key", Apply: redactPrivateKeyBlocks},
	{Name: "jwt", Apply: redactPattern(`eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`, `[REDACTED:jwt]`)},
	// A Kei runtime token in a transcript is a leak, not a routine redaction:
	// it is still redacted (defense in depth) but reported separately.
	{Name: "kei_runtime_token", Leak: true, Apply: redactPattern(`(?i)(KEI_RUNTIME_TOKEN["']?\s*[:=]\s*["']?)([A-Za-z0-9._\-/]+)`, `$1[REDACTED:kei_runtime_token]`)},
	{Name: "aws_secret", Apply: redactPattern(`(?i)((?:aws_)?secret_?access_?key["']?\s*[:=]\s*["']?)([A-Za-z0-9/+=]{40})(["']?)`, `$1[REDACTED:aws_secret]$3`)},
	{Name: "aws_access_key", Apply: redactPattern(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`, `[REDACTED:aws_access_key]`)},
	{Name: "anthropic_key", Apply: redactPattern(`\bsk-ant-[A-Za-z0-9_-]+`, `[REDACTED:anthropic_key]`)},
	{Name: "openai_key", Apply: redactPattern(`\bsk-(?:proj-)?[A-Za-z0-9_-]{20,}`, `[REDACTED:openai_key]`)},
	{Name: "github_token", Apply: redactPattern(`\b(?:ghp_|gho_|github_pat_)[A-Za-z0-9_]+`, `[REDACTED:github_token]`)},
	{Name: "slack_token", Apply: redactPattern(`\bxox[bp]-[A-Za-z0-9\-]+`, `[REDACTED:slack_token]`)},
	{Name: "generic_secret", Apply: redactPattern(`(?i)\b(password|passwd|pwd|api_?key|secret|token|access_?token|auth_?token|client_?secret)\b(["']?\s*[:=]\s*["']?)([A-Za-z0-9/+=._\-]{8,})(["']?)`, `$1$2[REDACTED:generic_secret]$4`)},
	// kh_live_* is a Haikei live credential; finding one in a transcript is a
	// runtime-token leak, reported separately from routine redactions.
	{Name: "kh_live", Leak: true, Apply: redactPattern(`kh_live_[A-Za-z0-9]+`, `[REDACTED:kh_live]`)},
	{Name: "bearer", Apply: redactPattern(`Bearer\s+[A-Za-z0-9._\-]+`, `Bearer [REDACTED:token]`)},
}

// formatRedactionCounts renders a redaction count map as "name=count, ..." in
// a stable order.
func formatRedactionCounts(counts map[string]int) string {
	if len(counts) == 0 {
		return "none"
	}
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s=%d", name, counts[name]))
	}
	return strings.Join(parts, ", ")
}

// feedbackTranscriptDeps builds the transcript locator dependencies for the
// real environment. It is a variable so tests can substitute fixtures without
// touching the real home directory or running a real harness binary.
var feedbackTranscriptDeps = func() *TranscriptDeps {
	home, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	cache, _ := os.UserCacheDir()
	return &TranscriptDeps{
		HomeDir:  home,
		Cwd:      cwd,
		CacheDir: filepath.Join(cache, "kei", "feedback"),
		Getenv:   os.Getenv,
		RunCmd:   execFeedbackCommand,
		ReadFile: os.ReadFile,
	}
}

func execFeedbackCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}
