package harness

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// targetBundle is a bundle with one policy per "<effect> <target>" line.
func targetBundle(t *testing.T, lines ...string) Bundle {
	t.Helper()
	policies := make([]string, 0, len(lines))
	for i, line := range lines {
		effect, target, _ := strings.Cut(line, " ")
		data, err := json.Marshal(map[string]any{
			"id": "p" + string(rune('a'+i)), "src_pattern": "*", "dst_pattern": target, "effect": effect, "enabled": true,
		})
		if err != nil {
			t.Fatal(err)
		}
		policies = append(policies, string(data))
	}
	return driftBundle(3, strings.Join(policies, ","))
}

// TestClaudePathDeny pins the Claude Code file rules of every path: target
// form: a deny is written for reading and for changing the file, or it is
// reported, never neither.
func TestClaudePathDeny(t *testing.T) {
	both := func(patterns ...string) []string {
		var out []string
		for _, tool := range []string{"Edit", "Read"} {
			for _, p := range patterns {
				out = append(out, tool+"("+p+")")
			}
		}
		return out
	}
	everything := []string{"Edit", "Edit(//**)", "Read", "Read(//**)"}
	cases := []struct {
		target string
		want   []string // nil: reported as not enforceable
	}{
		// Absolute. A rule on a directory also covers what is below it.
		{"/srv/secrets", both("//srv/secrets")},
		{"/srv/secrets/", both("//srv/secrets")},
		{"/srv/*", both("//srv/*")},
		{"/srv/*.pem", both("//srv/*.pem")},
		{"/srv/*/secrets", both("//srv/*/secrets")},
		// Kei's /** includes the directory itself.
		{"/srv/**", both("//srv", "//srv/**")},
		{"/srv/**/**", both("//srv", "//srv/**")},
		{"/srv/**/key", both("//srv/**/key")},
		// ** inside a segment is a plain * in Kei.
		{"/srv/a**b", both("//srv/a*b")},
		// Home.
		{"~/.ssh/config", both("~/.ssh/config")},
		{"~/.ssh/**", both("~/.ssh", "~/.ssh/**")},
		{"~/*", both("~/*")},
		{"~/**", both("~/**")},
		// Any depth on the whole file system.
		{"**/.env", both("//**/.env")},
		{"/**/.env", both("//**/.env")},
		{"**/*.env", both("//**/*.env")},
		{"*", everything},
		{"**", everything},
		{"/**", everything},
		// Literal in both dialects.
		{"/srv/a b", both("//srv/a b")},
		{"/srv/a (1)/x", both("//srv/a (1)/x")},
		{"/srv/a{b,c}", both("//srv/a{b,c}")},
		{"/srv/a#b!c", both("//srv/a#b!c")},

		// Relative targets name no fixed file.
		{"secrets/env", nil},
		{"./secrets", nil},
		{"*.env", nil},
		{"*/secrets", nil},
		{"~", nil},
		{"~/", nil},
		{"~other/x", nil},
		{"", nil},
		// No single normalized path.
		{"/", nil},
		{"/srv//x", nil},
		{"/srv/./x", nil},
		{"/srv/../x", nil},
		{"~/../x", nil},
		// Literal in Kei, special in a Claude Code file rule.
		{"/srv/a[b]c", nil},
		{"/srv/a]c", nil},
		{"/srv/a?c", nil},
		{`/srv/a\c`, nil},
		{"/srv/a ", nil},
		{"/srv/a /**", nil},
		{"/srv/a\t", nil},
		{"/srv/a\nb", nil},
		{"/srv/a(b", nil},
		{"/srv/a)b", nil},
		{"/srv/a)(b", nil},
		{"/srv/a:*", nil},
		{"/#x", nil},
		{"/!x", nil},
		{"~/#x", nil},
		{"~/!x", nil},
	}
	for _, tc := range cases {
		t.Run(tc.target, func(t *testing.T) {
			r, err := claudeCode{}.Render(targetBundle(t, "deny path:"+tc.target))
			if err != nil {
				t.Fatal(err)
			}
			var wantReport []string
			if tc.want == nil {
				wantReport = []string{"pa (path:" + tc.target + ")"}
			}
			if !reflect.DeepEqual(r.Denies, tc.want) {
				t.Errorf("denies = %q, want %q", r.Denies, tc.want)
			}
			if !reflect.DeepEqual(r.NotEnforceable, wantReport) {
				t.Errorf("not enforceable = %q, want %q", r.NotEnforceable, wantReport)
			}
			if len(r.Allows) != 0 {
				t.Errorf("allows = %q, want none", r.Allows)
			}
		})
	}
}

// TestClaudePathPermitIsReportedNotWritten: a Claude Code allow for a path
// also covers everything below it, which a Kei permit does not, so no path
// permit becomes an allow entry.
func TestClaudePathPermitIsReportedNotWritten(t *testing.T) {
	for _, target := range []string{"/srv/x", "/srv/*", "/srv/**", "~/x", "~/**", "*", "**", "**/x", "x"} {
		t.Run(target, func(t *testing.T) {
			r, err := claudeCode{}.Render(targetBundle(t, "permit path:"+target))
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Allows)+len(r.Denies) != 0 {
				t.Errorf("entries = %q / %q, want none", r.Allows, r.Denies)
			}
			if want := []string{"pa (path:" + target + ")"}; !reflect.DeepEqual(r.NotEnforceable, want) {
				t.Errorf("not enforceable = %q, want %q", r.NotEnforceable, want)
			}
		})
	}
}

// TestClaudeReportsDeniesWithoutNativeForm: every deny is either written or
// reported. Only a tool of another known harness kind is neither, because it
// cannot be called from Claude Code.
func TestClaudeReportsDeniesWithoutNativeForm(t *testing.T) {
	cases := []struct {
		policy string
		report bool
	}{
		{"deny tool:github.delete_repo", true},
		{"deny tool:kei.x", true},
		{"deny tool:webfetch", true},
		{"deny tool:*", true},
		{"deny tool:claude_code.webfetch", true},
		{"deny mcp:linear", true},
		{"deny mcp:linear.create_issue", true},
		{"deny tool:pi.read", false},
		{"deny tool:codex.shell", false},
		{"permit tool:github.delete_repo", false},
		{"permit mcp:linear", false},
	}
	for _, tc := range cases {
		t.Run(tc.policy, func(t *testing.T) {
			r, err := claudeCode{}.Render(targetBundle(t, tc.policy))
			if err != nil {
				t.Fatal(err)
			}
			var want []string
			if tc.report {
				_, target, _ := strings.Cut(tc.policy, " ")
				want = []string{"pa (" + target + ")"}
			}
			if !reflect.DeepEqual(r.NotEnforceable, want) {
				t.Errorf("not enforceable = %q, want %q", r.NotEnforceable, want)
			}
			if len(r.Allows)+len(r.Denies) != 0 {
				t.Errorf("entries = %q / %q, want none", r.Allows, r.Denies)
			}
		})
	}
}

// TestOtherHarnessesKeepTheirRendering pins that the Claude Code file rules
// leave the other native stores as they are.
func TestOtherHarnessesKeepTheirRendering(t *testing.T) {
	bundle := targetBundle(t,
		"deny path:/srv/x", "permit path:/srv/y/**", "deny path:*.env",
		"deny tool:github.delete_repo", "deny tool:pi.read", "permit tool:cursor.read", "deny mcp:linear.create_issue")
	cases := []struct {
		harness                Harness
		allows, denies, report []string
	}{
		{codex{}, nil, nil, []string{"pa", "pb", "pc", "pd", "pe", "pf", "pg"}},
		{openCode{}, []string{"path:/srv/y/**"}, []string{"path:*.env", "path:/srv/x"}, nil},
		{cursor{}, []string{"Read(**)"}, []string{"Mcp(linear:create_issue)"}, []string{
			"pa (path:/srv/x)", "pb (path:/srv/y/**)", "pc (path:*.env)", "pd (tool:github.delete_repo)", "pe (tool:pi.read)"}},
	}
	for _, tc := range cases {
		t.Run(tc.harness.Kind(), func(t *testing.T) {
			r, err := tc.harness.Render(bundle)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(r.Allows, tc.allows) || !reflect.DeepEqual(r.Denies, tc.denies) || !reflect.DeepEqual(r.NotEnforceable, tc.report) {
				t.Errorf("allows = %q\ndenies = %q\nnot enforceable = %q", r.Allows, r.Denies, r.NotEnforceable)
			}
		})
	}
}

// TestClaudePathDenySyncLifecycle: the sync writes the file rules and reports
// what it left out, a second sync changes nothing, and dropping the policies
// removes exactly the entries Kei added.
func TestClaudePathDenySyncLifecycle(t *testing.T) {
	home := t.TempDir()
	env := hermeticEnv(home, nil)
	env.RunCmd = func(context.Context, string, ...string) (string, error) { return "2.1.200 (Claude Code)", nil }
	settings := claudeSettingsPath(env)
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	user := []string{"Bash(rm:*)", "Read(//srv/own)"}
	data, err := json.Marshal(map[string]any{"permissions": map[string]any{"deny": user}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, data, 0o600); err != nil {
		t.Fatal(err)
	}
	sync := func(b Bundle) (string, []string, []byte) {
		t.Helper()
		r, err := claudeCode{}.Render(b)
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		if _, err := (claudeCode{}).Apply(context.Background(), r, ApplyOpts{Env: env, Out: &out, Now: time.Now()}); err != nil {
			t.Fatal(err)
		}
		written, err := os.ReadFile(settings)
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Permissions struct {
				Deny []string `json:"deny"`
			} `json:"permissions"`
		}
		if err := json.Unmarshal(written, &got); err != nil {
			t.Fatal(err)
		}
		return out.String(), got.Permissions.Deny, written
	}

	// The targets overlap each other and an entry of the user.
	policies := targetBundle(t, "deny path:/srv/x", "deny path:/srv/x/**", "deny path:/srv/own", "deny path:*.env")
	out, got, first := sync(policies)
	want := []string{"Bash(rm:*)", "Read(//srv/own)",
		"Edit(//srv/own)", "Edit(//srv/x)", "Edit(//srv/x/**)", "Read(//srv/x)", "Read(//srv/x/**)"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("deny after sync = %q\nwant %q", got, want)
	}
	if line := "not enforceable in Claude Code: pd (path:*.env)"; !strings.Contains(out, line) {
		t.Errorf("sync output lacks %q:\n%s", line, out)
	}
	if _, _, second := sync(policies); string(second) != string(first) {
		t.Errorf("second sync changed the settings:\n%s\nwas\n%s", second, first)
	}
	if _, got, _ := sync(driftBundle(4, "")); !reflect.DeepEqual(got, user) {
		t.Errorf("deny after removal = %q, want %q", got, user)
	}
}

// TestClaudeImportSkipsFileRules: a Kei path: policy governs reading and
// changing alike, so importing a Read-only or Edit-only rule would widen it.
func TestClaudeImportSkipsFileRules(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	data := `{"permissions":{"allow":["Read(//srv/pub)","Bash(git:*)"],"deny":["Edit(~/.ssh/**)","Read(./x)","Read","Edit"]}}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	rules, err := claudeCode{}.ImportRules(hermeticEnv(t.TempDir(), nil), path)
	if err != nil {
		t.Fatal(err)
	}
	const reason = "file rules are not imported"
	want := []Rule{
		{Native: "Read(//srv/pub)", SkipReason: reason},
		{Name: "claude-git", Dst: "shell:git", Effect: "permit"},
		{Native: "Edit(~/.ssh/**)", SkipReason: reason},
		{Native: "Read(./x)", SkipReason: reason},
		{Native: "Read", SkipReason: reason},
		{Native: "Edit", SkipReason: reason},
	}
	if !reflect.DeepEqual(rules, want) {
		t.Errorf("rules = %+v\nwant %+v", rules, want)
	}
}
