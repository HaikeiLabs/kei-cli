package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
)

// writeAIPError writes the AIP error envelope the console returns
// (google.rpc.ErrorInfo carries the machine-readable reason).
func writeAIPError(w http.ResponseWriter, status int, reason, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"code":    status,
			"message": message,
			"details": []map[string]string{{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": reason}},
		},
	})
}

// The console only lets the CLI bearer reach the kebab-case AIP collection
// (organizations/{org}/audit-encryption-keys). Any other spelling falls through
// to the browser handler and answers 401 for want of a session cookie.
func TestAuditKeysListUsesKebabCaseCollection(t *testing.T) {
	var gotPath string
	code, _, stderr := runAuditKeysListTest(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewEncoder(w).Encode(auditKeyListResponse{})
	})
	if code != 0 {
		t.Fatalf("list exit = %d, stderr = %s", code, stderr)
	}
	if want := "/api/v1/organizations/org-1/audit-encryption-keys"; gotPath != want {
		t.Fatalf("path = %q, want %q", gotPath, want)
	}
}

func TestAuditKeysCreateUsesKebabCaseCollection(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(auditKeyListResponse{})
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(auditEncryptionKey{KeyID: "k1", PublicKey: "age1x", State: "active", Kind: "customer"})
	}))
	t.Cleanup(server.Close)
	t.Setenv("KEI_WEB_URL", server.URL)
	store := &memoryCredentialStore{server: server.URL, token: testToken("org-1")}
	var stdout, stderr bytes.Buffer
	identity := filepath.Join(t.TempDir(), "id.txt")
	code := runAuditKeysCreateCommand([]string{"--identity-out", identity}, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	if code != 0 {
		t.Fatalf("create exit = %d, stderr = %s", code, stderr.String())
	}
	want := []string{
		"GET /api/v1/organizations/org-1/audit-encryption-keys",
		"POST /api/v1/organizations/org-1/audit-encryption-keys",
	}
	if strings.Join(paths, "\n") != strings.Join(want, "\n") {
		t.Fatalf("requests = %q, want %q", paths, want)
	}
}

func TestAuditKeysDisableUsesKebabCaseCustomMethod(t *testing.T) {
	var gotPath string
	code, _, stderr := runAuditKeysDisableTest(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewEncoder(w).Encode(auditEncryptionKey{KeyID: "k1", State: "disabled"})
	}, []string{"--yes", "k1"}, strings.NewReader(""))
	if code != 0 {
		t.Fatalf("disable exit = %d, stderr = %s", code, stderr)
	}
	if want := "/api/v1/organizations/org-1/audit-encryption-keys/k1:disable"; gotPath != want {
		t.Fatalf("path = %q, want %q", gotPath, want)
	}
}

// A 401 that is not about the CLI token must not be reported as "not logged
// in": that sent the operator to kei login while the session was valid.
func TestAuditKeysListNamesServerReasonOnSessionRequired401(t *testing.T) {
	code, _, stderr := runAuditKeysListTest(t, func(w http.ResponseWriter, r *http.Request) {
		writeAIPError(w, http.StatusUnauthorized, "AN_AUTHENTICATED_USER_IS_REQUIRED", "an authenticated user is required")
	})
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if strings.Contains(stderr, "not logged in") {
		t.Fatalf("stderr claims not logged in for a non-token 401: %s", stderr)
	}
	for _, want := range []string{"AN_AUTHENTICATED_USER_IS_REQUIRED", "401"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr missing %q: %s", want, stderr)
		}
	}
}

func TestAuditKeysListInvalidCLITokenAsksForLogin(t *testing.T) {
	_, _, stderr := runAuditKeysListTest(t, func(w http.ResponseWriter, r *http.Request) {
		writeAIPError(w, http.StatusUnauthorized, "INVALID_CLI_TOKEN", "invalid CLI token")
	})
	if !strings.Contains(stderr, "kei login") || !strings.Contains(stderr, "expired or invalid") {
		t.Fatalf("stderr should say the login expired or is invalid and point to kei login: %s", stderr)
	}
}

func TestAuditKeysListForbiddenNamesAdminRole(t *testing.T) {
	_, _, stderr := runAuditKeysListTest(t, func(w http.ResponseWriter, r *http.Request) {
		writeAIPError(w, http.StatusForbidden, "ORGANIZATION_ADMINISTRATOR_ROLE_IS_REQUIRED", "organization administrator role is required")
	})
	if !strings.Contains(stderr, "owner or admin") || !strings.Contains(stderr, "403") {
		t.Fatalf("stderr should name the owner or admin role and the status: %s", stderr)
	}
}

// The rotation check must not treat a refused list as "no active keys": that
// skipped the rotation warning and went on to a create the server refuses too.
func TestAuditKeysCreateStopsWhenRotationCheckIsRefused(t *testing.T) {
	posted := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posted = true
		}
		writeAIPError(w, http.StatusForbidden, "ORGANIZATION_ADMINISTRATOR_ROLE_IS_REQUIRED", "organization administrator role is required")
	}))
	t.Cleanup(server.Close)
	t.Setenv("KEI_WEB_URL", server.URL)
	store := &memoryCredentialStore{server: server.URL, token: testToken("org-1")}
	var stdout, stderr bytes.Buffer
	identity := filepath.Join(t.TempDir(), "id.txt")
	code := runAuditKeysCreateCommand([]string{"--identity-out", identity}, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	if code != 1 {
		t.Fatalf("exit = %d, want 1; stderr = %s", code, stderr.String())
	}
	if posted {
		t.Fatal("create posted a key after the rotation check was refused")
	}
	if !strings.Contains(stderr.String(), "owner or admin") {
		t.Fatalf("stderr should name the owner or admin role: %s", stderr.String())
	}
}

func TestAuditDecryptNamesServerReasonOnSessionRequired401(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeAIPError(w, http.StatusUnauthorized, "AN_AUTHENTICATED_USER_IS_REQUIRED", "an authenticated user is required")
	}))
	t.Cleanup(server.Close)
	t.Setenv("KEI_WEB_URL", server.URL)
	store := &memoryCredentialStore{server: server.URL, token: testToken("org-1")}
	identity := writeTestIdentity(t)
	var stdout, stderr bytes.Buffer
	code := runAuditDecryptCommand([]string{"--record", "r1", "--identity", identity, "--stdout"}, &stdout, &stderr, server.Client(), store)
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if strings.Contains(stderr.String(), "not logged in") {
		t.Fatalf("stderr claims not logged in for a non-token 401: %s", stderr.String())
	}
	if !strings.Contains(stderr.String(), "AN_AUTHENTICATED_USER_IS_REQUIRED") {
		t.Fatalf("stderr missing server reason: %s", stderr.String())
	}
}

func writeTestIdentity(t *testing.T) string {
	t.Helper()
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "identity.txt")
	if err := os.WriteFile(path, []byte(identity.String()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
