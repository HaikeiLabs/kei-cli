package app

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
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

// renderedHelp renders kei help the way the binary prints it.
func renderedHelp(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	PrintUsage(&buf)
	return buf.String()
}

// helpSection is one area heading plus its entry lines, in print order.
type helpSection struct {
	title string
	lines []string
}

// parseHelpSections splits rendered help into its area sections: a header
// line is exactly "<area title>:" and an entry line starts with two spaces
// and "kei ".
func parseHelpSections(t *testing.T, text string) []helpSection {
	t.Helper()
	var sections []helpSection
	idx := -1
	for _, line := range strings.Split(text, "\n") {
		matched := false
		for _, title := range usageAreaTitles {
			if line == title+":" {
				sections = append(sections, helpSection{title: title})
				idx = len(sections) - 1
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		if idx >= 0 && strings.HasPrefix(line, "  kei ") {
			sections[idx].lines = append(sections[idx].lines, line)
		}
	}
	return sections
}

// entriesInArea returns the registered entries of one area, sorted by order
// then usage text with the test's own comparator: the expected order must
// not go through the production sort, or breaking that sort would be
// invisible to the test.
func entriesInArea(area string) []usageEntry {
	var entries []usageEntry
	for _, e := range usageRegistry {
		if e.area == area {
			entries = append(entries, e)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].order != entries[j].order {
			return entries[i].order < entries[j].order
		}
		return entries[i].usage < entries[j].usage
	})
	return entries
}

// TestHelpPrintsEveryRegisteredEntryOnceUnderItsArea fails when the print
// path drops, duplicates, re-areas or re-orders a registered entry: every
// entry's line must appear exactly once in kei help, under its own area's
// heading, with the area's entries sorted by order then usage text. The
// expectation is derived from the registry, so the test needs no shared
// golden file and two branches adding entries still merge cleanly.
func TestHelpPrintsEveryRegisteredEntryOnceUnderItsArea(t *testing.T) {
	text := renderedHelp(t)
	byTitle := map[string]helpSection{}
	for _, sec := range parseHelpSections(t, text) {
		byTitle[sec.title] = sec
	}
	for _, e := range usageRegistry {
		line := strings.TrimSuffix(usageEntryText(e), "\n")
		if n := strings.Count(text, line+"\n"); n != 1 {
			t.Errorf("kei help prints %q %d times, want exactly once", e.usage, n)
			continue
		}
		sec, ok := byTitle[e.area]
		if !ok {
			t.Errorf("kei help has no %q section for entry %q", e.area, e.usage)
			continue
		}
		found := false
		for _, l := range sec.lines {
			if l == line {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("entry %q prints outside its %q area", e.usage, e.area)
		}
	}
	for _, sec := range parseHelpSections(t, text) {
		var want []string
		for _, e := range entriesInArea(sec.title) {
			want = append(want, strings.TrimSuffix(usageEntryText(e), "\n"))
		}
		if !reflect.DeepEqual(sec.lines, want) {
			t.Errorf("kei help section %q does not print its entries sorted by order then usage text\ngot:  %q\nwant: %q", sec.title, sec.lines, want)
		}
	}
}

// TestHelpAreasPrintInFixedOrder fails when kei help prints its area
// headings out of order, twice or not at all: the heading sequence in the
// output must equal the fixed area order, filtered to areas that have
// entries.
func TestHelpAreasPrintInFixedOrder(t *testing.T) {
	var got []string
	for _, sec := range parseHelpSections(t, renderedHelp(t)) {
		got = append(got, sec.title)
	}
	var want []string
	for _, title := range usageAreaTitles {
		if len(entriesInArea(title)) > 0 {
			want = append(want, title)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("kei help area headings mismatch\ngot:  %q\nwant: %q", got, want)
	}
}

// TestEveryEntryHasKnownAreaAndDescription fails when an entry names an area
// kei help never prints (it would silently drop from the output) or has no
// description.
func TestEveryEntryHasKnownAreaAndDescription(t *testing.T) {
	known := map[string]bool{}
	for _, title := range usageAreaTitles {
		known[title] = true
	}
	for _, e := range usageRegistry {
		if !known[e.area] {
			t.Errorf("entry %q registered with unknown area %q; kei help would never print it", e.usage, e.area)
		}
		if strings.TrimSpace(e.summary) == "" {
			t.Errorf("entry %q has an empty description", e.usage)
		}
	}
}

// TestNoUnregisteredUsageEntries fails when a command file defines a help
// entry that never reaches the registry: an unregistered var compiles, is
// invisible in kei help and would pass every other test (a var of an existing
// command's token even passes the dispatch checks). Every package-level var
// of type usageEntry or []usageEntry, explicit or inferred from a composite
// literal, must be built from registerUsage calls, so the entry is both
// defined and printed.
func TestNoUnregisteredUsageEntries(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, fileName := range files {
		if strings.HasSuffix(fileName, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, fileName, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", fileName, err)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			for _, spec := range gen.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || len(vs.Values) == 0 {
					continue
				}
				typed := isUsageEntryType(vs.Type)
				for _, value := range vs.Values {
					if !typed && !holdsUsageEntryLiteral(value) {
						continue
					}
					if valueHasUnregisteredEntry(value, fset) {
						t.Errorf("%s: var %s holds kei help entries but is not built from registerUsage calls; it would never print in kei help", fileName, vs.Names[0].Name)
					}
				}
			}
		}
	}
}

// isUsageEntryType reports whether t is usageEntry or []usageEntry.
func isUsageEntryType(t ast.Expr) bool {
	switch typ := t.(type) {
	case *ast.Ident:
		return typ.Name == "usageEntry"
	case *ast.ArrayType:
		id, ok := typ.Elt.(*ast.Ident)
		return ok && id.Name == "usageEntry"
	}
	return false
}

// holdsUsageEntryLiteral reports whether v contains a usageEntry-typed
// composite literal, which gives a var an inferred usage-entry type.
func holdsUsageEntryLiteral(v ast.Expr) bool {
	found := false
	ast.Inspect(v, func(n ast.Node) bool {
		if lit, ok := n.(*ast.CompositeLit); ok && isUsageEntryType(lit.Type) {
			found = true
			return false
		}
		return true
	})
	return found
}

// valueHasUnregisteredEntry reports whether v builds usage entries without
// registerUsage. A []usageEntry literal is registered when every element is
// a registerUsage call; any other value must not contain a usageEntry
// composite literal outside registerUsage calls. Positions decide
// containment, so literals nested inside a registerUsage call are registered
// by construction.
func valueHasUnregisteredEntry(v ast.Expr, fset *token.FileSet) bool {
	if lit, ok := v.(*ast.CompositeLit); ok {
		if arr, ok := lit.Type.(*ast.ArrayType); ok && isUsageEntryIdent(arr.Elt) {
			if len(lit.Elts) == 0 {
				return true
			}
			for _, elt := range lit.Elts {
				call, ok := elt.(*ast.CallExpr)
				if !ok || !isRegisterUsageCall(call) {
					return true
				}
			}
			return false
		}
	}
	var guarded []*ast.CallExpr
	ast.Inspect(v, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok && isRegisterUsageCall(call) {
			guarded = append(guarded, call)
		}
		return true
	})
	guardedAt := func(pos token.Pos) bool {
		for _, call := range guarded {
			if call.Pos() <= pos && pos < call.End() {
				return true
			}
		}
		return false
	}
	found := false
	ast.Inspect(v, func(n ast.Node) bool {
		if lit, ok := n.(*ast.CompositeLit); ok && isUsageEntryIdent(lit.Type) && !guardedAt(lit.Pos()) {
			found = true
			return false
		}
		return true
	})
	return found
}

// isUsageEntryIdent reports whether t is the usageEntry type itself.
func isUsageEntryIdent(t ast.Expr) bool {
	id, ok := t.(*ast.Ident)
	return ok && id.Name == "usageEntry"
}

func isRegisterUsageCall(call *ast.CallExpr) bool {
	id, ok := call.Fun.(*ast.Ident)
	return ok && id.Name == "registerUsage"
}
