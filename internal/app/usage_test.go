package app

import (
	"bytes"
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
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

// updateHelpGolden rewrites the kei help golden under internal/app/testdata.
var updateHelpGolden = flag.Bool("update-help-golden", false, "rewrite the kei help golden under testdata")

// TestHelpGolden pins the whole kei help output byte for byte: which entries
// sit under which area, in which order, with which wording. Regenerate with
// go test ./internal/app -run TestHelpGolden -update after a deliberate help
// change.
func TestHelpGolden(t *testing.T) {
	var buf bytes.Buffer
	PrintUsage(&buf)
	assertHelpGolden(t, filepath.Join("testdata", "help.golden.txt"), buf.Bytes())
}

// assertHelpGolden compares got against the golden file, rewriting it first
// when -update-help-golden is set.
func assertHelpGolden(t *testing.T, path string, got []byte) {
	t.Helper()
	if *updateHelpGolden {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s mismatch\ngot:\n%s\nwant:\n%s", path, got, want)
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
