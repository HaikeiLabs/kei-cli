package app

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// HAI-1456 (G7): kei policy update, explain and file.

func policyExplainPath() string {
	return "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/policies:explain"
}

func policyFilePath() string {
	return "/api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/policy-file"
}

// --- update ---

func TestPolicyUpdateAllowSendsTargetAndEffectMask(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","name":"git","target":{"kind":"shell","value":"git"},"action":"permit","enabled":true}`))
	})
	// Flags after the positional POLICY must parse too (HAI-1442).
	code, stdout, stderr := runPolicy(t, server, store, "", "update", testPolicyID, "--allow", "shell:git", "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	if strings.Contains(stderr, "Deprecated") {
		t.Fatalf("kei policy update printed the alias deprecation notice: %q", stderr)
	}
	req := fake.only(t)
	if req.Method != http.MethodPatch || req.Path != typedPoliciesPath()+"/"+testPolicyID {
		t.Fatalf("request = %s %s", req.Method, req.Path)
	}
	q, _ := url.ParseQuery(req.Query)
	if q.Get("update_mask") != "target,effect" {
		t.Fatalf("update_mask = %q, want target,effect", q.Get("update_mask"))
	}
	target, _ := req.Body["target"].(map[string]any)
	if target["kind"] != "shell" || target["value"] != "git" || req.Body["action"] != "permit" {
		t.Fatalf("body = %v", req.Body)
	}
	for _, field := range []string{"enabled", "name", "description", "principal", "src_pattern", "dst_pattern"} {
		if _, present := req.Body[field]; present {
			t.Fatalf("body sends unchanged field %q: %v", field, req.Body)
		}
	}
	if !strings.Contains(stdout, "Updated policy") || !strings.Contains(stdout, testPolicyID) {
		t.Fatalf("stdout = %q", stdout)
	}
}

func TestPolicyUpdateDenySendsDenyEffect(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","name":"env","action":"deny","enabled":true}`))
	})
	code, _, stderr := runPolicy(t, server, store, "", "update", "--workspace", "Main", testPolicyID, "--deny", "path:*.env")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	req := fake.only(t)
	if req.Body["action"] != "deny" {
		t.Fatalf("body = %v", req.Body)
	}
	target, _ := req.Body["target"].(map[string]any)
	if target["kind"] != "path" || target["value"] != "*.env" {
		t.Fatalf("target = %v", req.Body["target"])
	}
}

func TestPolicyUpdateEnabledOnly(t *testing.T) {
	for _, value := range []string{"false", "true"} {
		t.Run(value, func(t *testing.T) {
			fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
				_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","name":"git","action":"permit","enabled":` + value + `}`))
			})
			code, _, stderr := runPolicy(t, server, store, "", "update", testPolicyID, "--enabled", value, "--workspace", "Main")
			if code != 0 {
				t.Fatalf("exit = %d stderr=%s", code, stderr)
			}
			req := fake.only(t)
			q, _ := url.ParseQuery(req.Query)
			if q.Get("update_mask") != "enabled" {
				t.Fatalf("update_mask = %q, want enabled", q.Get("update_mask"))
			}
			if got, ok := req.Body["enabled"].(bool); !ok || (got != (value == "true")) {
				t.Fatalf("body enabled = %v, want %s", req.Body["enabled"], value)
			}
			for _, field := range []string{"target", "action", "effect", "name"} {
				if _, present := req.Body[field]; present {
					t.Fatalf("body sends unchanged field %q: %v", field, req.Body)
				}
			}
		})
	}
}

func TestPolicyUpdateAllowAndEnabled(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","name":"git","action":"permit","enabled":true}`))
	})
	code, _, stderr := runPolicy(t, server, store, "", "update", testPolicyID, "--allow", "shell:git", "--enabled", "true", "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	q, _ := url.ParseQuery(fake.only(t).Query)
	if q.Get("update_mask") != "target,effect,enabled" {
		t.Fatalf("update_mask = %q, want target,effect,enabled", q.Get("update_mask"))
	}
}

func TestPolicyUpdateByName(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Method == http.MethodGet && r.Path == typedPoliciesPath() {
			_, _ = w.Write([]byte(`{"policies":[{"id":"` + testPolicyID + `","name":"allow-git","action":"permit"}],"next_page_token":""}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","name":"allow-git","action":"permit","enabled":false}`))
	})
	code, _, stderr := runPolicy(t, server, store, "", "update", "allow-git", "--enabled", "false", "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	reqs := fake.all()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d, want list + patch", len(reqs))
	}
	if reqs[1].Method != http.MethodPatch || reqs[1].Path != typedPoliciesPath()+"/"+testPolicyID {
		t.Fatalf("patch request = %s %s", reqs[1].Method, reqs[1].Path)
	}
}

func TestPolicyUpdateJSON(t *testing.T) {
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","name":"git","action":"permit","enabled":false}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "update", testPolicyID, "--enabled", "false", "--workspace", "Main", "--json")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(stdout), &got); err != nil || got["id"] != testPolicyID {
		t.Fatalf("stdout is not the policy JSON: %q (%v)", stdout, err)
	}
}

func TestPolicyUpdateRejectsBadInput(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"no fields", []string{"update", testPolicyID, "--workspace", "Main"}, "at least one of --allow, --deny or --enabled"},
		{"allow and deny", []string{"update", testPolicyID, "--allow", "shell:git", "--deny", "shell:rm", "--workspace", "Main"}, "pass at most one of --allow or --deny"},
		{"bad enabled", []string{"update", testPolicyID, "--enabled", "maybe", "--workspace", "Main"}, "--enabled must be true or false"},
		{"no policy", []string{"update", "--allow", "shell:git", "--workspace", "Main"}, "policy update requires one POLICY (ID or name)"},
		{"two policies", []string{"update", "a", "b", "--allow", "shell:git", "--workspace", "Main"}, "policy update requires one POLICY (ID or name)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake, server, store := newFakeConsole(t, failOnRequest(t))
			code, _, stderr := runPolicy(t, server, store, "", tt.args...)
			if code != 2 || fake.count() != 0 || !strings.Contains(stderr, tt.wantErr) {
				t.Fatalf("exit = %d requests = %d stderr = %q, want %q", code, fake.count(), stderr, tt.wantErr)
			}
		})
	}
}

func TestPolicyUpdateMapsAPIErrors(t *testing.T) {
	tests := []struct {
		status int
		body   string
		want   []string
	}{
		{http.StatusNotFound, `{"error":{"code":404,"status":"NOT_FOUND","message":"policy not found"}}`, []string{"policy update:", "policy not found", "HTTP 404"}},
		{http.StatusBadRequest, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"unknown group principal"}}`, []string{"unknown group principal", "HTTP 400"}},
		{http.StatusForbidden, `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"organization administrator role is required"}}`, []string{"administrator role is required", "HTTP 403"}},
		{http.StatusConflict, `{"error":{"code":409,"status":"ALREADY_EXISTS","message":"duplicate policy"}}`, []string{"duplicate policy", "HTTP 409"}},
	}
	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			code, stdout, stderr := runPolicy(t, server, store, "", "update", testPolicyID, "--enabled", "false", "--workspace", "Main")
			if code != 1 || stdout != "" {
				t.Fatalf("exit = %d stdout = %q", code, stdout)
			}
			for _, want := range tt.want {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr = %q, want %q", stderr, want)
				}
			}
		})
	}
}

// The deprecated alias keeps working; its --effect mask names "effect", the
// field the catalog accepts (it rejects "action" in update_mask).
func TestPoliciesAliasUpdateStillWorks(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"id":"` + testPolicyID + `","name":"x","action":"deny","enabled":true}`))
	})
	code, _, stderr := runPolicies(t, server, store, "", "update", testPolicyID, "--workspace", "Main", "--effect", "deny")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	q, _ := url.ParseQuery(fake.only(t).Query)
	if q.Get("update_mask") != "effect" {
		t.Fatalf("update_mask = %q, want effect", q.Get("update_mask"))
	}
}

// --- explain ---

func TestPolicyExplain(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"decision":"deny","decided_by":"deny-env","outranked":["allow-all-paths"],"reason_code":"policy_deny","hint":"remove the deny rule"}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "explain", "path:.env", "--as", "group:Engineering", "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	req := fake.only(t)
	if req.Method != http.MethodPost || req.Path != policyExplainPath() {
		t.Fatalf("request = %s %s", req.Method, req.Path)
	}
	if req.Body["principal"] != "group:Engineering" || req.Body["target"] != "path:.env" || len(req.Body) != 2 {
		t.Fatalf("body = %v, want {principal, target}", req.Body)
	}
	for _, want := range []string{"Decision: deny", "Deciding rule: deny-env", "Outranked:", "allow-all-paths", "Reason code: policy_deny", "remove the deny rule"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
}

func TestPolicyExplainJSON(t *testing.T) {
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"decision":"permit","decided_by":"allow-git","outranked":[]}`))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "explain", "--as", "autogroup:member", "shell:git", "--workspace", "Main", "--json")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(stdout), &got); err != nil || got["decision"] != "permit" || got["decided_by"] != "allow-git" {
		t.Fatalf("stdout = %q (%v)", stdout, err)
	}
}

func TestPolicyExplainRequiresAsAndTarget(t *testing.T) {
	for _, args := range [][]string{
		{"explain", "shell:git", "--workspace", "Main"},
		{"explain", "--as", "autogroup:member", "--workspace", "Main"},
		{"explain", "--as", "autogroup:member", "a", "b", "--workspace", "Main"},
	} {
		fake, server, store := newFakeConsole(t, failOnRequest(t))
		code, _, stderr := runPolicy(t, server, store, "", args...)
		if code != 2 || fake.count() != 0 || !strings.Contains(stderr, "policy explain requires --as") {
			t.Fatalf("%v: exit = %d stderr = %q", args, code, stderr)
		}
	}
}

func TestPolicyExplainMapsAPIError(t *testing.T) {
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"invalid principal \"bob\""}}`))
	})
	code, _, stderr := runPolicy(t, server, store, "", "explain", "--as", "bob", "shell:git", "--workspace", "Main")
	if code != 1 || !strings.Contains(stderr, "policy explain:") || !strings.Contains(stderr, "invalid principal") || !strings.Contains(stderr, "HTTP 400") {
		t.Fatalf("exit = %d stderr = %q", code, stderr)
	}
}

// --- file ---

const testPolicyFile = "// Kei policy file\n{\n  \"policies\": [],\n}\n"

func TestPolicyFileToStdout(t *testing.T) {
	fake, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		w.Header().Set("Content-Type", "application/hujson")
		_, _ = w.Write([]byte(testPolicyFile))
	})
	code, stdout, stderr := runPolicy(t, server, store, "", "file", "--workspace", "Main")
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	req := fake.only(t)
	if req.Method != http.MethodGet || req.Path != policyFilePath() {
		t.Fatalf("request = %s %s", req.Method, req.Path)
	}
	if stdout != testPolicyFile {
		t.Fatalf("stdout = %q, want the file verbatim", stdout)
	}
}

func TestPolicyFileOut(t *testing.T) {
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(testPolicyFile))
	})
	out := filepath.Join(t.TempDir(), "policy.hujson")
	code, stdout, stderr := runPolicy(t, server, store, "", "file", "--workspace", "Main", "--out", out)
	if code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, stderr)
	}
	got, err := os.ReadFile(out)
	if err != nil || string(got) != testPolicyFile {
		t.Fatalf("file = %q (%v)", got, err)
	}
	if strings.Contains(stdout, "policies") || !strings.Contains(stderr+stdout, out) {
		t.Fatalf("stdout = %q stderr = %q; want only a note naming %s", stdout, stderr, out)
	}
}

func TestPolicyFileRejectsArgs(t *testing.T) {
	fake, server, store := newFakeConsole(t, failOnRequest(t))
	code, _, stderr := runPolicy(t, server, store, "", "file", "extra", "--workspace", "Main")
	if code != 2 || fake.count() != 0 || !strings.Contains(stderr, "policy file accepts no positional arguments") {
		t.Fatalf("exit = %d stderr = %q", code, stderr)
	}
}

func TestPolicyFileMapsAPIError(t *testing.T) {
	_, server, store := newFakeConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":403,"status":"PERMISSION_DENIED","message":"organization administrator role is required"}}`))
	})
	out := filepath.Join(t.TempDir(), "policy.hujson")
	code, stdout, stderr := runPolicy(t, server, store, "", "file", "--workspace", "Main", "--out", out)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "policy file:") || !strings.Contains(stderr, "HTTP 403") {
		t.Fatalf("exit = %d stdout = %q stderr = %q", code, stdout, stderr)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("--out file written on error: %v", err)
	}
}

// --- help ---

func TestPolicyGroupListsNewSubcommands(t *testing.T) {
	_, server, store := newFakeConsole(t, failOnRequest(t))
	_, stdout, stderr := runPolicy(t, server, store, "", "--help")
	for _, sub := range []string{"update", "explain", "file"} {
		if !strings.Contains(stdout+stderr, sub) {
			t.Errorf("kei policy help missing %q:\n%s%s", sub, stdout, stderr)
		}
	}
	for _, sub := range []string{"update", "explain", "file"} {
		_, out, errOut := runPolicy(t, server, store, "", sub, "--help")
		if !strings.Contains(out+errOut, "Usage: kei policy "+sub) {
			t.Errorf("kei policy %s --help = %q%q", sub, out, errOut)
		}
	}
}
