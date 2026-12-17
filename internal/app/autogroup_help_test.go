package app

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
)

// TestAutogroupHelpText is the ADR-049 §4.2 (kei-cli PR 2) golden
// help-output test: the help of `kei groups` (and its subcommands) and
// `kei policy test` describes the built-in autogroups as roles and never
// mentions a built-in "members" or "admins" group. ADR-049 removed the
// seeded groups; only autogroup:member and autogroup:admin are built in,
// and they are roles, not groups.
func TestAutogroupHelpText(t *testing.T) {
	// forbiddenRe matches any phrasing that presents "members" or "admins"
	// as a built-in or seeded group (e.g. "members group", "the admins
	// group", "built-in members", "seeded admins").
	forbiddenRe := regexp.MustCompile(`(?i)(members|admins) group|built[- ]in (members|admins)|seeded (members|admins)`)

	// helpForms is every help surface of the two command families under
	// change; each is scanned for forbidden phrasing.
	helpForms := [][]string{
		{"groups"},
		{"groups", "-h"},
		{"groups", "list", "-h"},
		{"groups", "create", "-h"},
		{"groups", "delete", "-h"},
		{"groups", "members"},
		{"groups", "members", "list", "-h"},
		{"groups", "members", "add", "-h"},
		{"groups", "members", "remove", "-h"},
		{"policy", "test", "-h"},
	}

	t.Run("golden groups banner", func(t *testing.T) {
		stdout, stderr := new(bytes.Buffer), new(bytes.Buffer)
		code := Main("test", "groups", []string{}, stdout, stderr, strings.NewReader(""))
		if code != 0 {
			t.Fatalf("exit code = %d, stderr=%s", code, stderr.String())
		}
		want := `Usage: kei groups <command> [flags]

Commands:
  list      List groups
  create    Create a group
  delete    Delete a group
  update    Update a group
  children  Manage child groups
  members   Manage group members

The built-in subjects autogroup:member (everyone in the workspace) and
autogroup:admin (org owners and admins, and workspace admins) are roles,
not groups; they are resolved from membership and are not shown by
groups list.

Run "kei groups <command> -h" for a command's flags.
`
		if got := stdout.String(); got != want {
			t.Errorf("kei groups banner =\n%q\nwant\n%q", got, want)
		}
	})

	t.Run("groups banner describes autogroup:member as a role", func(t *testing.T) {
		stdout, stderr := new(bytes.Buffer), new(bytes.Buffer)
		code := Main("test", "groups", []string{}, stdout, stderr, strings.NewReader(""))
		if code != 0 {
			t.Fatalf("exit code = %d, stderr=%s", code, stderr.String())
		}
		out := stdout.String()
		for _, want := range []string{"autogroup:member", "autogroup:admin", "roles"} {
			if !strings.Contains(out, want) {
				t.Errorf("kei groups help missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("policy test --as help names the autogroup roles", func(t *testing.T) {
		stdout, stderr := new(bytes.Buffer), new(bytes.Buffer)
		code := Main("test", "policy", []string{"test", "-h"}, stdout, stderr, strings.NewReader(""))
		if code != 0 {
			t.Fatalf("exit code = %d, stderr=%s", code, stderr.String())
		}
		out := stdout.String()
		for _, want := range []string{"--as string", "autogroup:member", "autogroup:admin"} {
			if !strings.Contains(out, want) {
				t.Errorf("kei policy test -h missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("policy test error names an autogroup role", func(t *testing.T) {
		stdout, stderr := new(bytes.Buffer), new(bytes.Buffer)
		code := Main("test", "policy", []string{"test"}, stdout, stderr, strings.NewReader(""))
		if code != 2 {
			t.Fatalf("exit code = %d, want 2", code)
		}
		msg := stderr.String()
		if !strings.Contains(msg, `e.g. kei policy test --as autogroup:member "shell:git"`) {
			t.Errorf("policy test error message missing autogroup:member example:\n%s", msg)
		}
	})

	for _, args := range helpForms {
		args := args
		t.Run("no built-in members or admins group in "+strings.Join(args, " "), func(t *testing.T) {
			stdout, stderr := new(bytes.Buffer), new(bytes.Buffer)
			code := Main("test", args[0], args[1:], stdout, stderr, strings.NewReader(""))
			if code != 0 {
				t.Fatalf("exit code = %d, stderr=%s", code, stderr.String())
			}
			out := stdout.String() + stderr.String()
			if m := forbiddenRe.FindString(out); m != "" {
				t.Errorf("help mentions a built-in/seeded members or admins group (%q):\n%s", m, out)
			}
		})
	}
}
