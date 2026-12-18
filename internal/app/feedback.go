package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const maxFeedbackRequestBytes = 4 << 20

// maxTranscriptBytes is the trim budget for one exported transcript: the 4 MiB
// request limit minus headroom for the multipart form fields and the encoding
// overhead around the evidence parts, so a transcript trimmed to it always
// leaves room for the rest of the request.
const maxTranscriptBytes = maxFeedbackRequestBytes - 64<<10

// feedbackStdinIsTerminal reports whether stdin is an interactive terminal.
// Package-level like feedbackTranscriptDeps so tests can fake a TTY; the
// production value reuses the shared isTerminalReader check.
var feedbackStdinIsTerminal = isTerminalReader

type feedbackFiles []string

func (f *feedbackFiles) String() string { return strings.Join(*f, ",") }

func (f *feedbackFiles) Set(value string) error {
	if strings.TrimSpace(value) == "" {
		return errors.New("file path must not be empty")
	}
	*f = append(*f, value)
	return nil
}

type feedbackSubmissionResponse struct {
	ReportID   string `json:"report_id"`
	ReceivedAt string `json:"received_at"`
}

// usageFeedback is the kei help entry for kei feedback.
var usageFeedback = registerUsage(usageAreaOther, 130, "kei feedback --description TEXT [--file PATH] [--screenshot PATH] [--session PATH] [--export claude|claude-desktop|codex|opencode] [--yes]", "send product feedback (--session: repeatable file paths, or one session ID with --export; --export claude-desktop takes --file ZIP_OR_CONVERSATIONS_JSON and --session UUID_OR_NAME; transcripts are redacted before upload)")

func runFeedbackCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore, version string) int {
	lc := newCommandFlags("", "feedback", "Submit a bug report with evidence", stdout, stderr)
	description := lc.fs.String("description", "", "describe what happened and what you expected")
	yes := lc.fs.Bool("yes", false, "submit without asking for confirmation")
	var files feedbackFiles
	lc.fs.Var(&files, "file", "attach an evidence file (repeatable); with --export claude-desktop, the claude.ai export .zip or its conversations.json")
	lc.fs.Var(&files, "screenshot", "attach a screenshot (repeatable)")
	var sessions feedbackFiles
	lc.fs.Var(&sessions, "session", "attach a session transcript file (repeatable), or a single session ID (uuid or exact name) when --export is set")
	export := lc.fs.String("export", "", "locate and attach a redacted harness transcript: claude, claude-desktop, codex, or opencode")
	last := lc.fs.Int("last", 0, "with --export, attach only the last N turns of the transcript")
	noExport := lc.fs.Bool("no-export", false, "do not offer to attach the recent Claude Code chat transcript")
	if rc, ok := parseLeaf(lc, args); !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintf(stderr, "feedback accepts no positional arguments: %q\n", lc.fs.Arg(0))
		return 2
	}
	if !requireFlags(lc.fs, stderr, "description") {
		return 2
	}
	descriptionText := strings.TrimSpace(*description)
	if descriptionText == "" || utf8.RuneCountInString(descriptionText) > 4000 {
		fmt.Fprintln(stderr, "feedback requires --description with 1 to 4000 characters")
		return 2
	}

	if *export != "" && *export != "claude" && *export != "claude-desktop" && *export != "codex" && *export != "opencode" {
		fmt.Fprintln(stderr, "feedback: --export must be claude, claude-desktop, codex, or opencode")
		return 2
	}
	if *last < 0 {
		fmt.Fprintln(stderr, "feedback: --last must be a positive number of turns")
		return 2
	}
	if *last > 0 && *export == "" {
		fmt.Fprintln(stderr, "feedback: --last requires --export")
		return 2
	}

	// One shared reader so an answer typed for the chat offer is not swallowed
	// by a second bufio.Reader at the Send? prompt.
	answers := bufio.NewReader(stdin)

	// Interactively offer to attach the recent Claude Code chat when the user
	// did not ask for an export explicitly. The offer is never made without a
	// terminal (piped stdin, Claude Code's `!` prefix), is skipped with
	// --no-export, and is skipped when --session files are attached explicitly
	// (there --session means file paths, not export session IDs).
	promptedChat := false
	exportKind := *export
	if *export == "" && !*noExport && len(sessions) == 0 && feedbackStdinIsTerminal(stdin) {
		fmt.Fprint(stdout, "Attach your recent Claude Code chat to this report? [y/N] ")
		answer, err := answers.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			fmt.Fprintf(stderr, "feedback: read confirmation: %v\n", err)
			return 1
		}
		if answer = strings.TrimSpace(answer); strings.EqualFold(answer, "y") || strings.EqualFold(answer, "yes") {
			promptedChat = true
			exportKind = "claude"
		}
	}

	// Build the evidence list. --file and --screenshot are attached as-is,
	// except that with --export claude-desktop the single --file is the
	// claude.ai export to parse, never an attachment. Session transcripts are
	// never sent unredacted: with --export the transcript is located, rendered
	// and redacted; without it each --session file path is redacted into a
	// temporary copy before upload.
	allFiles := []string(nil)
	if *export != "claude-desktop" {
		allFiles = append(allFiles, files...)
	}
	deps := feedbackTranscriptDeps()
	redactionCountsByPath := map[string]map[string]int{}
	displayNameByPath := map[string]string{}
	// runtimeTokenLeak is true when any redacted transcript contained a Kei
	// runtime token; leakLabels holds a human label per leaked transcript so a
	// separate warning can be printed. The token value itself is never kept.
	runtimeTokenLeak := false
	var leakLabels []string
	var cleanups []func()
	defer func() {
		for _, cleanup := range cleanups {
			cleanup()
		}
	}()
	addRedacted := func(sourcePath string, counter int) (string, error) {
		outPath, counts, leak, cleanup, err := redactSessionFile(sourcePath, counter, deps)
		if err != nil {
			return "", err
		}
		cleanups = append(cleanups, cleanup)
		redactionCountsByPath[outPath] = counts
		displayNameByPath[outPath] = filepath.Base(sourcePath)
		if leak {
			runtimeTokenLeak = true
			leakLabels = append(leakLabels, filepath.Base(sourcePath))
		}
		return outPath, nil
	}

	if exportKind != "" {
		if len(sessions) > 1 {
			fmt.Fprintln(stderr, "feedback: --export accepts at most one --session (a session ID)")
			return 2
		}
		sessionID := ""
		if len(sessions) == 1 {
			sessionID = sessions[0]
		}
		var (
			path       string
			counts     map[string]int
			sourceName string
			leak       bool
			cleanup    func()
			err        error
		)
		if exportKind == "claude-desktop" {
			if len(files) != 1 {
				fmt.Fprintln(stderr, "feedback: --export claude-desktop requires exactly one --file (the export .zip or its conversations.json)")
				return 2
			}
			path, counts, sourceName, leak, cleanup, err = exportClaudeDesktopTranscript(context.Background(), files[0], sessionID, deps, stdout)
			if errors.Is(err, errClaudeDesktopNeedsSelection) {
				fmt.Fprintln(stderr, "feedback: pick one conversation with --session <UUID or NAME> and re-run")
				return 2
			}
		} else {
			path, counts, sourceName, leak, cleanup, err = exportTranscript(context.Background(), exportKind, sessionID, deps)
		}
		if err != nil {
			if promptedChat {
				// The chat attachment was offered and accepted, but the
				// transcript could not be located: warn and keep submitting the
				// report instead of failing it.
				fmt.Fprintf(stderr, "feedback: could not attach the Claude Code chat: %v\n", err)
			} else {
				fmt.Fprintf(stderr, "feedback: %v\n", err)
				return 1
			}
		} else {
			cleanups = append(cleanups, cleanup)
			// Trim the transcript to the requested number of turns and to the
			// request size budget before the upload is built. Oversized
			// transcripts keep their newest turns; the dropped count is reported.
			budgetRemoved, trimErr := trimTranscriptTurns(path, *last, maxTranscriptBytes)
			if trimErr != nil {
				fmt.Fprintf(stderr, "feedback: %v\n", trimErr)
				return 1
			}
			if budgetRemoved > 0 {
				fmt.Fprintf(stdout, "Trimmed %d oldest turns to fit 4 MiB\n", budgetRemoved)
			}
			redactionCountsByPath[path] = counts
			displayNameByPath[path] = sourceName
			if leak {
				runtimeTokenLeak = true
				leakLabels = append(leakLabels, exportKind)
			}
			allFiles = append(allFiles, path)
		}
	} else {
		for index, path := range sessions {
			outPath, err := addRedacted(path, index)
			if err != nil {
				fmt.Fprintf(stderr, "feedback: %v\n", err)
				return 1
			}
			allFiles = append(allFiles, outPath)
		}
	}

	if len(allFiles) > 8 {
		fmt.Fprintln(stderr, "feedback accepts at most 8 evidence files")
		return 2
	}

	totalSize := int64(0)
	fileSizes := make([]int64, 0, len(allFiles))
	for _, path := range allFiles {
		info, err := os.Stat(path)
		if err != nil {
			fmt.Fprintf(stderr, "feedback: inspect %q: %v\n", path, err)
			return 2
		}
		if !info.Mode().IsRegular() {
			fmt.Fprintf(stderr, "feedback: evidence file %q is not a regular file\n", path)
			return 2
		}
		fileSizes = append(fileSizes, info.Size())
		totalSize += info.Size()
		if totalSize > maxFeedbackRequestBytes {
			fmt.Fprintln(stderr, "feedback evidence exceeds the 4 MiB request limit")
			return 2
		}
	}

	baseURL, token, ok := loadCLIWebTokenAndBaseURL(store, stderr)
	if !ok {
		return 1
	}
	consoleURL, err := consoleWebHost(baseURL)
	if err != nil {
		fmt.Fprintf(stderr, "feedback: determine Console host: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Feedback to submit:\n  Description: %q\n", descriptionText)
	if len(allFiles) == 0 {
		fmt.Fprintln(stdout, "  Evidence: none")
	} else {
		fmt.Fprintf(stdout, "  Evidence (%d file(s), %s):\n", len(allFiles), formatFeedbackSize(totalSize))
		for index, path := range allFiles {
			name := displayNameByPath[path]
			if name == "" {
				name = filepath.Base(path)
			}
			fmt.Fprintf(stdout, "    %q (%s)\n", name, formatFeedbackSize(fileSizes[index]))
			if counts, redacted := redactionCountsByPath[path]; redacted {
				fmt.Fprintf(stdout, "      Redactions: %s\n", formatRedactionCounts(counts))
			}
		}
	}
	// A runtime token in a transcript is a leak, not a routine redaction. Warn
	// on stderr (separate from the per-pattern counts) and never print the value.
	for _, label := range leakLabels {
		fmt.Fprintf(stderr, "WARNING: Kei runtime token found in the %s transcript. This is a leak: rotate the credential (kei bot credential --rotate) and report where it came from.\n", label)
	}
	if !*yes {
		// Reading a y/N answer from a pipe (for example Claude Code's `!`
		// prefix) gets EOF or a canned line and silently drops the report.
		// Same non-TTY contract as confirmWrite (api_session.go): without a
		// terminal and without --yes, fail loudly instead.
		if !feedbackStdinIsTerminal(stdin) {
			fmt.Fprintln(stderr, "stdin is not a terminal, so kei can't ask for confirmation; re-run with --yes to send this feedback")
			return 1
		}
		fmt.Fprint(stdout, "Send? [y/N] ")
		answer, err := answers.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			fmt.Fprintf(stderr, "feedback: read confirmation: %v\n", err)
			return 1
		}
		if answer = strings.TrimSpace(answer); !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes") {
			fmt.Fprintln(stdout, "Feedback not submitted.")
			return 0
		}
	}

	var body bytes.Buffer
	multipartWriter := multipart.NewWriter(&body)
	for key, value := range map[string]string{
		"description":      descriptionText,
		"page":             "/cli",
		"client_timestamp": time.Now().UTC().Format(time.RFC3339Nano),
		"user_agent":       fmt.Sprintf("kei-cli/%s (%s/%s)", version, runtime.GOOS, runtime.GOARCH),
		"source":           "cli",
		// Boolean only; the token value is never sent.
		"runtime_token_leak_detected": strconv.FormatBool(runtimeTokenLeak),
	} {
		if err := multipartWriter.WriteField(key, value); err != nil {
			fmt.Fprintf(stderr, "feedback: encode request: %v\n", err)
			return 1
		}
	}
	for _, path := range allFiles {
		file, err := os.Open(path)
		if err != nil {
			fmt.Fprintf(stderr, "feedback: open %q: %v\n", path, err)
			return 1
		}
		filename := filepath.Base(path)
		if name, ok := displayNameByPath[path]; ok {
			filename = name
		}
		part, err := multipartWriter.CreateFormFile("evidence", filename)
		if err != nil {
			_ = file.Close()
			fmt.Fprintf(stderr, "feedback: encode evidence %q: %v\n", path, err)
			return 1
		}
		remaining := int64(maxFeedbackRequestBytes - body.Len())
		_, err = io.Copy(part, io.LimitReader(file, remaining+1))
		_ = file.Close()
		if err != nil {
			fmt.Fprintf(stderr, "feedback: encode evidence %q: %v\n", path, err)
			return 1
		}
		if body.Len() > maxFeedbackRequestBytes {
			fmt.Fprintln(stderr, "feedback evidence exceeds the 4 MiB request limit")
			return 2
		}
	}
	if err := multipartWriter.Close(); err != nil {
		fmt.Fprintf(stderr, "feedback: finish request: %v\n", err)
		return 1
	}
	if body.Len() > maxFeedbackRequestBytes {
		fmt.Fprintln(stderr, "feedback evidence exceeds the 4 MiB request limit")
		return 2
	}

	request, err := http.NewRequest(http.MethodPost, consoleURL+"/api/bug-reports", &body)
	if err != nil {
		fmt.Fprintf(stderr, "feedback: build request: %v\n", err)
		return 1
	}
	request.Header.Set("Content-Type", multipartWriter.FormDataContentType())
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := client.Do(request)
	if err != nil {
		fmt.Fprintf(stderr, "feedback: submit report: %v\n", err)
		return 1
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		fmt.Fprintf(stderr, "feedback: submission returned %d: %s", response.StatusCode, strings.TrimSpace(string(message)))
		return 1
	}
	var submitted feedbackSubmissionResponse
	if err := json.NewDecoder(response.Body).Decode(&submitted); err != nil {
		fmt.Fprintf(stderr, "feedback: decode response: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Feedback submitted: %s\n", submitted.ReportID)
	return 0
}

func formatFeedbackSize(size int64) string {
	if size < 1024 {
		return fmt.Sprintf("%d B", size)
	}
	return fmt.Sprintf("%.1f KiB", float64(size)/1024)
}
