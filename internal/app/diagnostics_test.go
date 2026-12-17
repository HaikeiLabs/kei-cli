package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const (
	diagnosticsOrgPath     = "/api/v1/organizations/" + testProfileOrgID + "/diagnostics-settings"
	diagnosticsAgentPath   = "/api/v1/organizations/" + testProfileOrgID + "/workspaces/" + testWorkspaceID + "/agents/" + testAgentID + "/diagnostics-settings"
	diagnosticsInstallID   = "55555555-5555-5555-5555-555555555555"
	diagnosticsInstallPath = "/api/v1/organizations/" + testProfileOrgID + "/runtime-installations/" + diagnosticsInstallID + "/diagnostics-settings"
)

func TestOrganizationDiagnosticsGet(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"organization_id":"` + testProfileOrgID + `","diagnostics_mode":"opt_in"}`))
	})
	var stdout, stderr bytes.Buffer
	if code := runDiagnosticsCommand([]string{"organization", "get"}, &stdout, &stderr, nil, http.DefaultClient, store); code != 0 {
		t.Fatalf("get exit = %d, stderr=%s", code, stderr.String())
	}
	got := fake.only(t)
	assertRequest(t, got, http.MethodGet, diagnosticsOrgPath)
	if !strings.Contains(stdout.String(), "Only explicitly opted-in agents and runtime installations are eligible.") {
		t.Fatalf("get output = %q", stdout.String())
	}
}

func TestOrganizationDiagnosticsSetRequiresConfirmationAndUsesFieldMask(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"organization_id":"` + testProfileOrgID + `","diagnostics_mode":"enabled"}`))
	})
	var stdout, stderr bytes.Buffer
	if code := runDiagnosticsCommand([]string{"organization", "set", "--mode", "enabled", "--yes"}, &stdout, &stderr, nil, http.DefaultClient, store); code != 0 {
		t.Fatalf("set exit = %d, stderr=%s", code, stderr.String())
	}
	got := fake.only(t)
	assertRequest(t, got, http.MethodPatch, diagnosticsOrgPath)
	if got.Query != "" || got.Body["diagnostics_mode"] != "enabled" {
		t.Fatalf("request query=%q body=%#v", got.Query, got.Body)
	}
	if paths := strings.Join(maskPaths(t, got.Body), ","); paths != "diagnostics_mode" {
		t.Fatalf("update_mask = %s", paths)
	}
	if !strings.Contains(stdout.String(), "Organization diagnostics mode set to enabled.") {
		t.Fatalf("set output = %q", stdout.String())
	}
}

func TestOrganizationDiagnosticsSetRequiresMode(t *testing.T) {
	_, store := newProfileConsole(t, func(http.ResponseWriter, consoleRequest) { t.Fatal("unexpected request") })
	var stdout, stderr bytes.Buffer
	if code := runDiagnosticsCommand([]string{"organization", "set", "--mode", "all", "--yes"}, &stdout, &stderr, nil, http.DefaultClient, store); code != 2 {
		t.Fatalf("set exit = %d, want 2; stderr=%s", code, stderr.String())
	}
}

func TestAgentDiagnosticsSetSendsOptInAndWorkspaceScope(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Path == "/api/v1/organizations/"+testProfileOrgID+"/workspaces" {
			_, _ = w.Write([]byte(`[{"id":"` + testWorkspaceID + `","name":"Main"}]`))
			return
		}
		_, _ = w.Write([]byte(`{"diagnostics_opt_in":false}`))
	})
	var stdout, stderr bytes.Buffer
	args := []string{"agent", "--workspace", "Main", "--agent", testAgentID, "--opt-in=false", "--yes"}
	if code := runDiagnosticsCommand(args, &stdout, &stderr, nil, http.DefaultClient, store); code != 0 {
		t.Fatalf("set exit = %d, stderr=%s", code, stderr.String())
	}
	requests := fake.all()
	if len(requests) != 1 {
		t.Fatalf("requests = %#v, want settings update", requests)
	}
	got := requests[0]
	assertRequest(t, got, http.MethodPatch, diagnosticsAgentPath)
	if got.Query != "update_mask=diagnostics_opt_in" || got.Body["diagnostics_opt_in"] != false {
		t.Fatalf("request query=%q body=%#v", got.Query, got.Body)
	}
	if !strings.Contains(stdout.String(), "agent "+testAgentID+" diagnostics opt-in disabled.") {
		t.Fatalf("output = %q", stdout.String())
	}
}

func TestInstallationDiagnosticsSetSendsOptIn(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"diagnostics_opt_in":true}`))
	})
	var stdout, stderr bytes.Buffer
	args := []string{"installation", "--installation", diagnosticsInstallID, "--opt-in=true", "--yes"}
	if code := runDiagnosticsCommand(args, &stdout, &stderr, nil, http.DefaultClient, store); code != 0 {
		t.Fatalf("set exit = %d, stderr=%s", code, stderr.String())
	}
	got := fake.only(t)
	assertRequest(t, got, http.MethodPatch, diagnosticsInstallPath)
	if got.Query != "update_mask=diagnostics_opt_in" || got.Body["diagnostics_opt_in"] != true {
		t.Fatalf("request query=%q body=%#v", got.Query, got.Body)
	}
	if !strings.Contains(stdout.String(), "diagnostics opt-in enabled.") {
		t.Fatalf("output = %q", stdout.String())
	}
}

func TestDiagnosticsSetRejectsMissingExplicitOptInFlag(t *testing.T) {
	_, store := newProfileConsole(t, func(http.ResponseWriter, consoleRequest) { t.Fatal("unexpected request") })
	var stdout, stderr bytes.Buffer
	args := []string{"agent", "--workspace", "Main", "--agent", testAgentID, "--yes"}
	if code := runDiagnosticsCommand(args, &stdout, &stderr, nil, http.DefaultClient, store); code != 2 {
		t.Fatalf("set exit = %d, want 2; stderr=%s", code, stderr.String())
	}
}

func TestOrganizationDiagnosticsGetJSON(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"organization_id":"` + testProfileOrgID + `","diagnostics_mode":"enabled"}`))
	})
	var stdout, stderr bytes.Buffer
	if code := runDiagnosticsCommand([]string{"organization", "get", "--json"}, &stdout, &stderr, nil, http.DefaultClient, store); code != 0 {
		t.Fatalf("get exit = %d, stderr=%s", code, stderr.String())
	}
	got := fake.only(t)
	assertRequest(t, got, http.MethodGet, diagnosticsOrgPath)
	var payload map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil || payload["diagnostics_mode"] != "enabled" {
		t.Fatalf("JSON output = %q, err=%v", stdout.String(), err)
	}
}

func TestInstallationDiagnosticsSetJSON(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"diagnostics_opt_in":false}`))
	})
	var stdout, stderr bytes.Buffer
	args := []string{"installation", "--installation", diagnosticsInstallID, "--opt-in=false", "--json", "--yes"}
	if code := runDiagnosticsCommand(args, &stdout, &stderr, nil, http.DefaultClient, store); code != 0 {
		t.Fatalf("set exit = %d, stderr=%s", code, stderr.String())
	}
	got := fake.only(t)
	assertRequest(t, got, http.MethodPatch, diagnosticsInstallPath)
	if stdout.String() != `{"diagnostics_opt_in":false}` {
		t.Fatalf("JSON output = %q", stdout.String())
	}
}
