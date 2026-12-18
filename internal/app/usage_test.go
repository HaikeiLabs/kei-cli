package app

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strings"
	"testing"
)

// dispatchAliases folds literal command aliases in the dispatch switch onto
// the canonical command name that kei help lists.
var dispatchAliases = map[string]string{
	"--version": "version",
	"-v":        "version",
	"--help":    "help",
	"-h":        "help",
}

// hiddenDispatched are dispatched commands deliberately absent from kei help.
// "service" is a hidden alias for "kei runtime service"; see dispatch.
var hiddenDispatched = map[string]bool{"service": true}

// dispatchedCommands parses the switch on command inside dispatch
// (internal/app/app.go) and returns its string case literals. Reading the
// real dispatch table keeps these tests honest: a command that forgets its
// help entry fails without this test being hand-updated.
func dispatchedCommands(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "app.go", nil, 0)
	if err != nil {
		t.Fatalf("parse app.go: %v", err)
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "dispatch" || fn.Body == nil {
			continue
		}
		for _, stmt := range fn.Body.List {
			sw, ok := stmt.(*ast.SwitchStmt)
			if !ok {
				continue
			}
			ident, ok := sw.Tag.(*ast.Ident)
			if !ok || ident.Name != "command" {
				continue
			}
			var commands []string
			for _, clause := range sw.Body.List {
				cc, ok := clause.(*ast.CaseClause)
				if !ok {
					continue // default clause
				}
				for _, expr := range cc.List {
					lit, ok := expr.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						t.Fatalf("dispatch case is not a string literal: %v", expr)
					}
					commands = append(commands, strings.Trim(lit.Value, `"`))
				}
			}
			return commands
		}
		t.Fatal("dispatch has no switch on command")
	}
	t.Fatal("no dispatch function with a switch on command found in app.go")
	return nil
}

// canonicalDispatchedCommands returns the dispatched commands with aliases
// folded onto their canonical names and the empty command dropped.
func canonicalDispatchedCommands(t *testing.T) map[string]bool {
	t.Helper()
	commands := map[string]bool{}
	for _, c := range dispatchedCommands(t) {
		if c == "" {
			continue
		}
		if alias, ok := dispatchAliases[c]; ok {
			c = alias
		}
		commands[c] = true
	}
	return commands
}

// usageEntryLine matches a kei help entry line: two-space indent, then the
// usage, which starts with "kei <command>".
var usageEntryLine = regexp.MustCompile(`^  kei (\S+)`)

// helpEntryTokens returns the command token of every entry line PrintUsage
// writes, in output order.
func helpEntryTokens(t *testing.T) []string {
	t.Helper()
	var buf bytes.Buffer
	PrintUsage(&buf)
	var tokens []string
	for _, line := range strings.Split(buf.String(), "\n") {
		if m := usageEntryLine.FindStringSubmatch(line); m != nil {
			tokens = append(tokens, m[1])
		}
	}
	return tokens
}

// canonicalEntry folds an entry's command token onto the dispatched name it
// stands for ("--version" dispatches as "version").
func canonicalEntry(token string) string {
	if alias, ok := dispatchAliases[token]; ok {
		return alias
	}
	return token
}

// TestEveryDispatchedCommandHasHelpEntry fails when dispatch grows a command
// without a kei help entry next to its code.
func TestEveryDispatchedCommandHasHelpEntry(t *testing.T) {
	dispatched := canonicalDispatchedCommands(t)
	entries := map[string]bool{}
	for _, token := range helpEntryTokens(t) {
		entries[canonicalEntry(token)] = true
	}
	for command := range dispatched {
		if hiddenDispatched[command] {
			continue
		}
		if !entries[command] {
			t.Errorf("dispatched command %q has no kei help entry", command)
		}
	}
}

// TestEveryHelpEntryHasDispatchedCommand fails when kei help lists a command
// that dispatch no longer handles.
func TestEveryHelpEntryHasDispatchedCommand(t *testing.T) {
	dispatched := canonicalDispatchedCommands(t)
	for _, token := range helpEntryTokens(t) {
		command := canonicalEntry(token)
		if !dispatched[command] {
			t.Errorf("kei help lists %q but dispatch handles no such command", token)
		}
	}
}

// helpAreaOrder is the fixed area order of kei help.
var helpAreaOrder = []string{
	"Login and setup",
	"Runtimes",
	"Workspaces and groups",
	"Policies",
	"Connectors",
	"Audit",
	"Other",
}

// TestHelpGroupsEntriesByArea checks kei help prints its entries grouped
// under the seven area headings, in order.
func TestHelpGroupsEntriesByArea(t *testing.T) {
	var buf bytes.Buffer
	PrintUsage(&buf)
	out := buf.String()
	last := -1
	for _, area := range helpAreaOrder {
		idx := strings.Index(out, area+":")
		if idx == -1 {
			t.Fatalf("kei help is missing the %q area:\n%s", area, out)
		}
		if idx < last {
			t.Errorf("kei help area %q is out of order", area)
		}
		last = idx
	}
}
