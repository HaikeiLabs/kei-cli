package app

import (
	"bytes"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

const workspaceDelegationCeilingPathTest = "/api/v1/organizations/" + testProfileOrgID + "/workspaces/" + testWorkspaceID + "/delegation-authority-ceilings"
const workspaceDelegationCeilingJSON = `{"max_authority_duration_seconds":86400,"is_default":true}`

func TestWorkspaceDelegationCeilingGetUsesWorkspaceScope(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Path == "/api/v1/organizations/"+testProfileOrgID+"/workspaces" {
			_, _ = w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main","is_default":true}]`))
			return
		}
		_, _ = w.Write([]byte(workspaceDelegationCeilingJSON))
	})
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceDelegationCeilingGet([]string{"--workspace", "Main"}, &stdout, &stderr, http.DefaultClient, store); code != 0 {
		t.Fatalf("get exit = %d, stderr=%s", code, stderr.String())
	}
	requests := fake.all()
	if len(requests) != 1 {
		t.Fatalf("requests = %#v", requests)
	}
	assertRequest(t, requests[0], http.MethodGet, workspaceDelegationCeilingPathTest)
	if strings.Contains(requests[0].Query, "update_mask") {
		t.Fatalf("GET query = %q", requests[0].Query)
	}
	if !strings.Contains(stdout.String(), `"is_default": true`) || !strings.Contains(stdout.String(), `"max_authority_duration_seconds": 86400`) {
		t.Fatalf("get output = %q", stdout.String())
	}
}

func TestWorkspaceDelegationCeilingSelectionUsesCLIWorkspacePriority(t *testing.T) {
	for _, tc := range []struct {
		name      string
		flag      string
		env       string
		envID     string
		saved     string
		wantName  string
		wantIDEnv bool
	}{
		{name: "explicit flag overrides environment", flag: "Main", env: "Other", envID: "Other", wantName: "Main"},
		{name: "workspace environment overrides deprecated ID", env: "Main", envID: "Other", wantName: "Main"},
		{name: "environment selected", env: "Other", wantName: "Other"},
		{name: "deprecated workspace ID selected", envID: "44444444-4444-4444-4444-444444444444", wantName: "Other", wantIDEnv: true},
		{name: "deprecated ID overrides saved workspace", envID: "44444444-4444-4444-4444-444444444444", saved: "Main", wantName: "Other", wantIDEnv: true},
		{name: "saved workspace selected", saved: "Other", wantName: "Other"},
		{name: "organization default selected", wantName: "Main"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
				if r.Path == "/api/v1/organizations/"+testProfileOrgID+"/workspaces" {
					_, _ = w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main","is_default":true},{"id":"44444444-4444-4444-4444-444444444444","name":"Other"}]`))
					return
				}
				_, _ = w.Write([]byte(workspaceDelegationCeilingJSON))
			})
			fake.workspacesJSON = `[{"id":"` + testWorkspaceID + `","name":"Main","is_default":true},{"id":"44444444-4444-4444-4444-444444444444","name":"Other"}]`
			// newFakeConsole clears these by design; explicitly set both for each case.
			t.Setenv("KEI_WORKSPACE", tc.env)
			t.Setenv("KEI_WORKSPACE_ID", tc.envID)
			if tc.saved != "" {
				if err := saveCurrentWorkspace(keiWebURL(), tc.saved); err != nil {
					t.Fatal(err)
				}
			}
			args := []string{"--max-authority-duration-seconds", "7200"}
			if tc.flag != "" {
				args = append(args, "--workspace", tc.flag)
			}
			var stdout, stderr bytes.Buffer
			if code := runWorkspaceDelegationCeilingUpdate(args, &stdout, &stderr, http.DefaultClient, store); code != 0 {
				t.Fatalf("update exit = %d, stderr=%s", code, stderr.String())
			}
			requests := fake.all()
			if len(requests) != 1 || requests[0].Method != http.MethodPatch || !strings.Contains(requests[0].Path, "/workspaces/") {
				t.Fatalf("requests = %#v", requests)
			}
			if tc.wantName == "Other" && !strings.Contains(requests[0].Path, "44444444-4444-4444-4444-444444444444") {
				t.Fatalf("selected workspace path = %q", requests[0].Path)
			}
			if tc.wantName == "Main" && !strings.Contains(requests[0].Path, testWorkspaceID) {
				t.Fatalf("selected workspace path = %q", requests[0].Path)
			}
			selection, err := selectWorkspace(tc.flag, keiWebURL())
			if err != nil {
				t.Fatal(err)
			}
			if selection.fromIDEnv != tc.wantIDEnv || strings.Contains(stderr.String(), deprecationNote) != tc.wantIDEnv {
				t.Fatalf("deprecated ID marker = %v, stderr = %q, want warning %v", selection.fromIDEnv, stderr.String(), tc.wantIDEnv)
			}
		})
	}
}

func TestWorkspaceDelegationCeilingMissingSelectionFailsClosed(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("KEI_WORKSPACE", "")
	t.Setenv("KEI_WORKSPACE_ID", "")
	fake, store := newProfileConsole(t, failOnRequest(t))
	fake.workspacesJSON = `[]`
	var stdout, stderr bytes.Buffer
	if code := runWorkspaceDelegationCeilingUpdate([]string{"--max-authority-duration-seconds", "7200"}, &stdout, &stderr, http.DefaultClient, store); code != 1 {
		t.Fatalf("update exit = %d, want 1; stderr=%s", code, stderr.String())
	}
	if fake.count() != 0 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "no workspaces found") {
		t.Fatalf("requests=%d stdout=%q stderr=%q", fake.count(), stdout.String(), stderr.String())
	}
}

func TestWorkspaceDelegationCeilingUpdateUsesExactPatchMask(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Path == "/api/v1/organizations/"+testProfileOrgID+"/workspaces" {
			_, _ = w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main"}]`))
			return
		}
		_, _ = w.Write([]byte(`{"max_authority_duration_seconds":7200,"is_default":false}`))
	})
	var stdout, stderr bytes.Buffer
	args := []string{"--workspace", "Main", "--max-authority-duration-seconds", "7200"}
	if code := runWorkspaceDelegationCeilingUpdate(args, &stdout, &stderr, http.DefaultClient, store); code != 0 {
		t.Fatalf("update exit = %d, stderr=%s", code, stderr.String())
	}
	requests := fake.all()
	patch := requests[len(requests)-1]
	assertRequest(t, patch, http.MethodPatch, workspaceDelegationCeilingPathTest)
	if patch.Query != "" {
		t.Fatalf("PATCH query = %q, want update mask only in the body", patch.Query)
	}
	if patch.Body[workspaceDelegationCeilingField] != float64(7200) {
		t.Fatalf("PATCH body = %#v", patch.Body)
	}
	mask, _ := patch.Body["update_mask"].(map[string]any)
	paths, _ := mask["paths"].([]any)
	if len(paths) != 1 || paths[0] != workspaceDelegationCeilingField {
		t.Fatalf("update_mask = %#v", patch.Body["update_mask"])
	}
	if _, ok := patch.Body["enabled"]; ok {
		t.Fatalf("PATCH must not send enablement fields: %#v", patch.Body)
	}
	if !strings.Contains(stdout.String(), `"is_default": false`) {
		t.Fatalf("update output = %q", stdout.String())
	}
}

func TestWorkspaceDelegationCeilingUpdateValidatesSecondsBeforeRequests(t *testing.T) {
	for _, value := range []string{"0", "-1", "1.5", "1h", "9223372037", "9223372036854775808", ""} {
		t.Run(value, func(t *testing.T) {
			fake, store := newProfileConsole(t, failOnRequest(t))
			var stdout, stderr bytes.Buffer
			args := []string{"--workspace", "Main", "--max-authority-duration-seconds", value}
			if code := runWorkspaceDelegationCeilingUpdate(args, &stdout, &stderr, http.DefaultClient, store); code != 2 {
				t.Fatalf("update exit = %d, want 2; stderr=%s", code, stderr.String())
			}
			if fake.count() != 0 || stdout.Len() != 0 {
				t.Fatalf("invalid seconds made requests=%d stdout=%q", fake.count(), stdout.String())
			}
		})
	}
	if got, err := workspaceDelegationCeilingUpdateValue("9223372036"); err != nil || got != 9223372036 {
		t.Fatalf("largest representable seconds = %d, %v", got, err)
	}
}

func TestWorkspaceDelegationCeilingPatchFailureWarnsOutcomeMayBeUncertain(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
				if r.Path == "/api/v1/organizations/"+testProfileOrgID+"/workspaces" {
					_, _ = w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main"}]`))
					return
				}
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":{"code":` + strconv.Itoa(status) + `,"reason":"ERROR","message":"request failed"}}`))
			})
			var stdout, stderr bytes.Buffer
			code := runWorkspaceDelegationCeilingUpdate([]string{"--workspace", "Main", "--max-authority-duration-seconds", "7200"}, &stdout, &stderr, http.DefaultClient, store)
			if code != 1 || !strings.Contains(stderr.String(), "PATCH may have succeeded") || !strings.Contains(stderr.String(), strconv.Itoa(status)) || !strings.Contains(stderr.String(), `--workspace `+testWorkspaceID) {
				t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
			if fake.count() != 1 || stdout.Len() != 0 {
				t.Fatalf("requests=%d stdout=%q", fake.count(), stdout.String())
			}
		})
	}
}

func TestWorkspaceDelegationCeilingMalformedPatchResponseWarns(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"unexpected":true}`))
	})
	fake.workspacesJSON = `[{"id":"` + testWorkspaceID + `","name":"Main"}]`
	var stdout, stderr bytes.Buffer
	code := runWorkspaceDelegationCeilingUpdate([]string{"--workspace", "Main", "--max-authority-duration-seconds", "7200"}, &stdout, &stderr, http.DefaultClient, store)
	if code != 1 || fake.count() != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "PATCH may have succeeded") || !strings.Contains(stderr.String(), `--workspace `+testWorkspaceID) {
		t.Fatalf("exit=%d requests=%d stdout=%q stderr=%q", code, fake.count(), stdout.String(), stderr.String())
	}
}

func TestCeilingRecoveryHintQuotesWorkspace(t *testing.T) {
	var stderr bytes.Buffer
	warnCeilingUpdateOutcome(&stderr, `$(touch /tmp/unwanted)'`)
	want := `'$(touch /tmp/unwanted)'\'''`
	if !strings.Contains(stderr.String(), "--workspace "+want) {
		t.Fatalf("unsafe recovery hint: %q", stderr.String())
	}
}

func TestWorkspaceDelegationCeilingRejectsUnauthorizedAndServerErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"admin authorization", http.StatusForbidden, `{"error":{"code":403,"reason":"PERMISSION_DENIED","message":"organization owner or admin required"}}`, "403"},
		{"server rejects authentication", http.StatusUnauthorized, `{"error":{"code":401,"reason":"UNAUTHENTICATED","message":"login required"}}`, "401"},
		{"not found", http.StatusNotFound, `{"error":{"code":404,"reason":"NOT_FOUND","message":"workspace not found"}}`, "404"},
		{"internal error", http.StatusInternalServerError, `{"error":{"code":500,"reason":"INTERNAL","message":"internal server error"}}`, "500"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
				if r.Path == "/api/v1/organizations/"+testProfileOrgID+"/workspaces" {
					_, _ = w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main"}]`))
					return
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			var stdout, stderr bytes.Buffer
			code := runWorkspaceDelegationCeilingGet([]string{"--workspace", "Main"}, &stdout, &stderr, http.DefaultClient, store)
			if code != 1 || !strings.Contains(stderr.String(), tc.want) || stdout.Len() != 0 {
				t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
			if fake.count() != 1 {
				t.Fatalf("requests=%d, want one workspace-scoped API call", fake.count())
			}
		})
	}
}

func TestWorkspaceDelegationCeilingRejectsInvalidResponse(t *testing.T) {
	for _, response := range []string{
		`{"max_authority_duration_seconds":0,"is_default":true}`,
		`{"max_authority_duration_seconds":9223372037,"is_default":false}`,
		`{"max_authority_duration_seconds":1.5,"is_default":false}`,
		`{"max_authority_duration_seconds":1,"is_default":false,"enabled":true}`,
		`{"max_authority_duration_seconds":1,"is_default":false}{}`,
		`{"max_authority_duration_seconds":1}`,
		`{"max_authority_duration_seconds":1,"is_default":null}`,
	} {
		if _, err := decodeWorkspaceDelegationCeiling([]byte(response)); err == nil {
			t.Errorf("decodeWorkspaceDelegationCeiling(%s) succeeded", response)
		}
	}
}

func TestWorkspaceDelegationCeilingHelpExplainsUnitsAndScope(t *testing.T) {
	for _, sub := range []string{"get", "update"} {
		var stdout, stderr bytes.Buffer
		_ = runWorkspaceDelegationCeilingCommand([]string{sub, "--help"}, &stdout, &stderr, http.DefaultClient, &memoryCredentialStore{})
		help := stdout.String() + stderr.String()
		if !strings.Contains(help, "workspace name") {
			t.Errorf("%s help omits workspace scope: %s", sub, help)
		}
		if sub == "update" && (!strings.Contains(help, "positive integer seconds") || !strings.Contains(help, "point-in-time authority snapshot")) {
			t.Errorf("update help omits explicit and prospective duration semantics: %s", help)
		}
	}
}
