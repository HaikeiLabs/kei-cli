package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// syncLedger records what one sync wrote, so the next sync, an expiry, or a
// removal touches only Kei-managed entries.
type syncLedger struct {
	HarnessID    string                `json:"harness_id"`
	Kind         string                `json:"kind"`
	Bundle       int64                 `json:"bundle_version"`
	Digest       string                `json:"bundle_digest"`
	NotAfter     time.Time             `json:"not_after"`
	Files        map[string]fileLedger `json:"files"`
	ActiveConfig string                `json:"active_config,omitempty"`
	MCP          *mcpLedger            `json:"mcp_servers,omitempty"`
	// Skills are the Kei-managed skill copies, keyed by install path.
	Skills map[string]skillLedger `json:"skills,omitempty"`
}
type fileLedger struct {
	Hash          string         `json:"hash"`
	Content       []byte         `json:"content"`
	AllowEntries  []string       `json:"allow_entries,omitempty"`
	DenyEntries   []string       `json:"deny_entries,omitempty"`
	OpenCodeState *openCodeState `json:"opencode_state,omitempty"`
}

func ledgerPath(env Env, id string) string {
	return filepath.Join(ledgerDir(env), id+".json")
}
func readLedger(path string) syncLedger {
	var ledger syncLedger
	b, _ := os.ReadFile(path)
	_ = json.Unmarshal(b, &ledger)
	return ledger
}
func writeLedger(path string, ledger syncLedger) error {
	b, err := json.MarshalIndent(ledger, "", "  ")
	if err != nil {
		return err
	}
	// A sync that changed nothing leaves the ledger untouched too.
	if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, b) {
		return nil
	}
	return writeFileAtomic(path, b)
}

// RemovalLogPath is the history of old allow rules Kei removed, for runs whose
// output nobody sees. It holds one line per rule: time, tool, rule.
func RemovalLogPath(env Env) string { return filepath.Join(ledgerDir(env), "removed-allows.log") }

const removalLogLines = 200

// logRemovedAllows appends patterns to the removal log and trims it to the
// last removalLogLines lines. Call it before the ledger forgets the rules, so
// a failure still rolls the removal back.
func logRemovedAllows(env Env, kind string, patterns []string, now time.Time) error {
	if len(patterns) == 0 {
		return nil
	}
	var lines strings.Builder
	for _, pattern := range patterns {
		fmt.Fprintf(&lines, "%s\t%s\t%q\n", now.UTC().Format(time.RFC3339), kind, pattern)
	}
	path := RemovalLogPath(env)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(lines.String())
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if all := strings.SplitAfter(strings.TrimSuffix(string(data), "\n"), "\n"); len(all) > removalLogLines {
		return writeFileAtomic(path, []byte(strings.Join(all[len(all)-removalLogLines:], "")+"\n"))
	}
	return nil
}

// legacyLedgerHarness reads ledgers whose kind is not a registered file
// harness: before harnesses were split out, every kind other than codex and
// opencode was cleaned with the Claude Code JSON format.
var legacyLedgerHarness fileHarness = claudeCode{}

// fileHarnessFor returns the file harness that wrote a ledger of the given kind.
func (r *Registry) fileHarnessFor(kind string) fileHarness {
	if h, ok := r.Get(kind); ok {
		if f, ok := h.(fileHarness); ok {
			return f
		}
	}
	return legacyLedgerHarness
}

func (r *Registry) ownsFile(path string) bool {
	for _, h := range r.harnesses {
		if f, ok := h.(fileHarness); ok && f.ownsFile(path) {
			return true
		}
	}
	return false
}

// RemoveLocal removes the Kei-managed local entries recorded in the ledger
// for id, leaving the user's own entries in place.
func (r *Registry) RemoveLocal(env Env, id string) error {
	path := ledgerPath(env, id)
	ledger := readLedger(path)
	if ledger.HarnessID == "" {
		return nil
	}
	w := newSyncWrite(time.Now())
	for target, record := range ledger.Files {
		cfg, err := os.ReadFile(target)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return w.rollback(err)
		}
		original := cfg
		var cleaned []byte
		if r.ownsFile(target) {
			if !bytes.Contains(cfg, []byte("managed by kei harness sync")) {
				continue
			}
			if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
				return w.rollback(err)
			}
			continue
		}
		if ledger.Kind == "opencode" && record.OpenCodeState != nil {
			cleaned, err = restoreOpenCodeState(cfg, record.OpenCodeState)
			if err != nil {
				return w.rollback(err)
			}
			if !bytes.Equal(original, cleaned) {
				if err := w.write(target, cleaned); err != nil {
					return w.rollback(err)
				}
			}
			continue
		}
		if ledger.Kind == "opencode" {
			cfg, _, err = removeLegacyOpenCodeAllows(cfg, record.AllowEntries)
			if err != nil {
				return w.rollback(err)
			}
			record.AllowEntries = nil
		}
		cleaned, err = r.fileHarnessFor(ledger.Kind).removeManaged(cfg, record.AllowEntries, record.DenyEntries)
		if err != nil {
			return w.rollback(err)
		}
		if bytes.Contains(cfg, []byte("--harness "+id)) {
			cleaned, err = removeHookJSONEntries(cleaned, id)
			if err != nil {
				return w.rollback(err)
			}
		}
		if bytes.Equal(original, cleaned) {
			continue
		}
		if err := w.write(target, cleaned); err != nil {
			return w.rollback(err)
		}
	}
	if err := os.Remove(path); err != nil {
		return w.rollback(err)
	}
	return w.pruneEarlier()
}

func removeHookJSONEntries(config []byte, id string) ([]byte, error) {
	var root any
	if err := json.Unmarshal(config, &root); err != nil {
		return nil, err
	}
	needle := "kei-proxy hook "
	idNeedle := "--harness " + id
	var prune func(any) any
	prune = func(value any) any {
		switch node := value.(type) {
		case []any:
			kept := make([]any, 0, len(node))
			for _, child := range node {
				remove := false
				if object, ok := child.(map[string]any); ok {
					if command, ok := object["command"].(string); ok && strings.Contains(command, needle) && strings.Contains(command, idNeedle) {
						remove = true
					}
				}
				if command, ok := child.(string); ok && strings.Contains(command, needle) && strings.Contains(command, idNeedle) {
					remove = true
				}
				if !remove {
					kept = append(kept, prune(child))
				}
			}
			return kept
		case map[string]any:
			for key, child := range node {
				node[key] = prune(child)
			}
			return node
		default:
			return value
		}
	}
	return json.MarshalIndent(prune(root), "", "  ")
}

// ExpireEntries removes the Kei-written allow entries of every ledger whose
// bundle expired at or before now. Deny entries stay in place.
func (r *Registry) ExpireEntries(env Env, now time.Time) error {
	return r.ExpireEntriesWithOutput(env, now, io.Discard)
}

type ExpiryFailure struct {
	Kind string
	Err  error
}
type ExpiryErrors struct{ Failures []ExpiryFailure }

func (e *ExpiryErrors) Error() string { return "harness expiry failed" }

func (r *Registry) ExpireEntriesWithOutput(env Env, now time.Time, out io.Writer) error {
	var notices []string
	var failures []ExpiryFailure
	if _, err := env.home(); err != nil {
		return err
	}
	dir := ledgerDir(env)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		ledger := readLedger(path)
		if ledger.NotAfter.After(now) {
			continue
		}
		var ledgerNotices []string
		expireErr := func() error {
			w := newSyncWrite(now)
			for target, record := range ledger.Files {
				if len(record.AllowEntries) == 0 {
					continue
				}
				cfg, err := os.ReadFile(target)
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if err != nil {
					return w.rollback(err)
				}
				var cleaned []byte
				if ledger.Kind == "opencode" {
					if record.OpenCodeState == nil {
						var removed map[string]string
						cleaned, removed, err = removeLegacyOpenCodeAllows(cfg, record.AllowEntries)
						ledgerNotices = append(ledgerNotices, retiredOpenCodeAllows(cfg, removed, Rendered{})...)
					} else {
						state := *record.OpenCodeState
						state.Written = map[string]string{}
						for key, decision := range record.OpenCodeState.Written {
							if decision == "allow" {
								state.Written[key] = decision
							}
						}
						ledgerNotices = append(ledgerNotices, retiredOpenCodeAllows(cfg, state.Written, Rendered{})...)
						cleaned, err = restoreOpenCodeState(cfg, &state)
					}
				} else {
					cleaned, err = r.fileHarnessFor(ledger.Kind).removeManaged(cfg, record.AllowEntries, nil)
				}
				if err != nil {
					return w.rollback(syncFileError(target, cfg, err))
				}
				if !bytes.Equal(cfg, cleaned) {
					if err := w.write(target, cleaned); err != nil {
						return w.rollback(err)
					}
				}
				// The removed allows are no longer Kei's: if the user adds one
				// again, the next expired sync must leave it.
				record.AllowEntries = nil
				if record.OpenCodeState != nil {
					maps.DeleteFunc(record.OpenCodeState.Written, func(_, decision string) bool { return decision == "allow" })
				}
				ledger.Files[target] = record
			}
			if err := logRemovedAllows(env, ledger.Kind, ledgerNotices, now); err != nil {
				return w.rollback(err)
			}
			ledger.NotAfter = time.Time{}
			if err := writeLedger(path, ledger); err != nil {
				return w.rollback(err)
			}
			return w.pruneEarlier()
		}()
		if expireErr != nil {
			failures = append(failures, ExpiryFailure{Kind: ledger.Kind, Err: expireErr})
			continue
		}
		notices = append(notices, ledgerNotices...)
	}
	for _, pattern := range notices {
		fmt.Fprintf(out, "OpenCode: removed old allow rule %s; add it again yourself if you still want it (recorded in %s)\n", pattern, RemovalLogPath(env))
	}
	if len(failures) > 0 {
		return &ExpiryErrors{Failures: failures}
	}
	return nil
}
