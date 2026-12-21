package app

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
)

const wsCredStorePath = "/api/v1/organizations/" + testProfileOrgID + "/workspaces/" + testWorkspaceID + "/credential-store"

// TestCredentialStoreGetWorkspace (ADR-036 §10 HAI-489 test 5): --workspace
// reads the workspace's override resource, not the organization default.
func TestCredentialStoreGetWorkspace(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(testCredentialStoreJSON))
	})
	var stdout, stderr bytes.Buffer
	if code := runCredentialStoreGet([]string{"--workspace", "Main"}, &stdout, &stderr, http.DefaultClient, store); code != 0 {
		t.Fatalf("get exit = %d, stderr=%s", code, stderr.String())
	}
	assertRequest(t, fake.only(t), http.MethodGet, wsCredStorePath)
}

func TestCredentialStoreGetWorkspaceNotFound(t *testing.T) {
	_, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`credential store not found`))
	})
	var stdout, stderr bytes.Buffer
	if code := runCredentialStoreGet([]string{"--workspace", "Main"}, &stdout, &stderr, http.DefaultClient, store); code != 1 {
		t.Fatalf("get exit = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "No credential store override") {
		t.Fatalf("get error = %q", stderr.String())
	}
}

// The workspace route replaces the whole store, so update, which changes only
// the fields given, stays on the organization's store.
func TestCredentialStoreUpdateWorkspaceRefused(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {})
	var stdout, stderr bytes.Buffer
	if code := runCredentialStoreUpdate([]string{"--workspace", testWorkspaceID, "--status", "disabled"}, &stdout, &stderr, http.DefaultClient, store); code != 2 {
		t.Fatalf("exit = %d, want 2, stderr=%s", code, stderr.String())
	}
	if len(fake.all()) != 0 || !strings.Contains(stderr.String(), "flag provided but not defined: -workspace") {
		t.Fatalf("requests=%v stderr=%q", fake.all(), stderr.String())
	}
}
