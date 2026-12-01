package app

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testProfileOrgID = "99999999-9999-9999-9999-999999999999"
	testProfileID    = "11111111-1111-1111-1111-111111111111"
	testAgentID      = "33333333-3333-3333-3333-333333333333"
	testAPIKey       = "sk-test-not-a-real-key-0123456789"
)

const (
	orgProfilesPath = "/api/v1/organizations/" + testProfileOrgID + "/model-profiles"
	wsProfilesPath  = "/api/v1/organizations/" + testProfileOrgID + "/workspaces/" + testWorkspaceID + "/model-profiles"
	agentAssignPath = "/api/v1/organizations/" + testProfileOrgID + "/workspaces/" + testWorkspaceID + "/agents/" + testAgentID + "/model-profile-assignments"
	recipientsPath  = "/api/v1/organizations/" + testProfileOrgID + "/credential-store/recipients"
	credStorePath   = "/api/v1/organizations/" + testProfileOrgID + "/credential-store"
)

const testProfileJSON = `{"profile_id":"` + testProfileID + `","org_id":"` + testProfileOrgID + `","display_name":"primary","endpoint":"https://api.example.com/v1","default_model":"gpt-x","auth_type":"none","status":"active","version":1}`

// newProfileConsole is a fake console whose CLI token carries the org claim.
func newProfileConsole(t *testing.T, respond func(w http.ResponseWriter, r consoleRequest)) (*fakeConsole, *memoryCredentialStore) {
	t.Helper()
	fake, _, store := newFakeConsole(t, respond)
	store.token = testToken(testProfileOrgID)
	return fake, store
}

func (f *fakeConsole) all() []consoleRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]consoleRequest(nil), f.requests...)
}

func (f *fakeConsole) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = nil
}

func assertRequest(t *testing.T, got consoleRequest, method, path string) {
	t.Helper()
	if got.Method != method || got.Path != path {
		t.Fatalf("request = %s %s, want %s %s", got.Method, got.Path, method, path)
	}
	if got.Auth != "Bearer "+testToken(testProfileOrgID) {
		t.Fatalf("Authorization = %q", got.Auth)
	}
}

func TestModelProfilesListOrg(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`[` + testProfileJSON + `,{"profile_id":"44444444-4444-4444-4444-444444444444","display_name":"old","endpoint":"https://old.example/v1","default_model":"gpt-old","auth_type":"api_key","credential_source":"reference","status":"revoked"}]`))
	})
	var stdout, stderr bytes.Buffer
	if code := runModelProfilesList(nil, &stdout, &stderr, http.DefaultClient, store); code != 0 {
		t.Fatalf("list exit = %d, stderr=%s", code, stderr.String())
	}
	assertRequest(t, fake.only(t), http.MethodGet, orgProfilesPath)
	want := "NAME     ID                                    MODEL    AUTH     CREDENTIAL  STATUS   DEFAULT  ENDPOINT                    SECRET\nprimary  " + testProfileID + "  gpt-x    none     -           active   no       https://api.example.com/v1  -\nold      44444444-4444-4444-4444-444444444444  gpt-old  api_key  reference   revoked  no       https://old.example/v1      -\n"
	if stdout.String() != want {
		t.Fatalf("list output = %q, want %q", stdout.String(), want)
	}
}

func TestModelProfilesListJSONPassthrough(t *testing.T) {
	const response = `[{"profile_id":"` + testProfileID + `","display_name":"primary"}]`
	_, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) { _, _ = w.Write([]byte(response)) })
	var stdout, stderr bytes.Buffer
	if code := runModelProfilesList([]string{"--json"}, &stdout, &stderr, http.DefaultClient, store); code != 0 {
		t.Fatalf("list exit = %d, stderr=%s", code, stderr.String())
	}
	if stdout.String() != response {
		t.Fatalf("JSON output = %q, want exact response %q", stdout.String(), response)
	}
}

func TestModelProfilesListEmpty(t *testing.T) {
	_, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) { _, _ = w.Write([]byte(`[]`)) })
	var stdout, stderr bytes.Buffer
	if code := runModelProfilesList(nil, &stdout, &stderr, http.DefaultClient, store); code != 0 || stdout.String() != "No model profiles found.\n" {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestModelProfilesInvalidWriteEndpointMakesNoRequest(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   []string
		prefix string
	}{
		{"create", []string{"create", "--display-name", "p", "--endpoint", "http://bad.example/v1", "--auth-type", "none", "--default-model", "m"}, "model-profiles create: "},
		{"update", []string{"update", testProfileID, "--endpoint", "https://u:p@bad.example/v1"}, "model-profiles update: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, store := newProfileConsole(t, failOnRequest(t))
			var stdout, stderr bytes.Buffer
			if code := runModelProfilesCommand(tc.args, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, store); code != 1 {
				t.Fatalf("exit = %d, want 1 (stderr=%s)", code, stderr.String())
			}
			if fake.count() != 0 || stdout.Len() != 0 {
				t.Fatalf("requests=%d stdout=%q", fake.count(), stdout.String())
			}
			if !strings.HasPrefix(stderr.String(), tc.prefix) || !strings.Contains(stderr.String(), modelProfileEndpointRule) {
				t.Fatalf("stderr = %q", stderr.String())
			}
		})
	}
}

func TestModelProfilesListWorkspaceByName(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`[]`))
	})
	var stdout, stderr bytes.Buffer
	if code := runModelProfilesList([]string{"--workspace", "Main"}, &stdout, &stderr, http.DefaultClient, store); code != 0 {
		t.Fatalf("list exit = %d, stderr=%s", code, stderr.String())
	}
	requests := fake.all()
	if len(requests) != 1 {
		t.Fatalf("requests = %#v", requests)
	}
	assertRequest(t, requests[0], http.MethodGet, wsProfilesPath)
}

func TestModelProfilesGetByIDAndName(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Path == wsProfilesPath {
			_, _ = w.Write([]byte(`[` + testProfileJSON + `,{"profile_id":"44444444-4444-4444-4444-444444444444","display_name":"primary","status":"revoked"}]`))
			return
		}
		_, _ = w.Write([]byte(testProfileJSON))
	})
	var stdout, stderr bytes.Buffer
	if code := runModelProfilesGet([]string{testProfileID}, &stdout, &stderr, http.DefaultClient, store); code != 0 {
		t.Fatalf("get exit = %d, stderr=%s", code, stderr.String())
	}
	assertRequest(t, fake.only(t), http.MethodGet, orgProfilesPath+"/"+testProfileID)

	fake.reset()
	if code := runModelProfilesGet([]string{"primary", "--workspace", "Main"}, &stdout, &stderr, http.DefaultClient, store); code != 0 {
		t.Fatalf("get by name exit = %d, stderr=%s", code, stderr.String())
	}
	requests := fake.all()
	if len(requests) != 2 {
		t.Fatalf("requests = %#v", requests)
	}
	assertRequest(t, requests[0], http.MethodGet, wsProfilesPath)
	assertRequest(t, requests[1], http.MethodGet, wsProfilesPath+"/"+testProfileID)
}

func TestModelProfilesCreateNoAuthWithoutCredentialStore(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(testProfileJSON))
	})
	var stdout, stderr bytes.Buffer
	args := []string{"--display-name", "primary", "--endpoint", "https://api.example.com/v1", "--auth-type", "none", "--default-model", "gpt-x"}
	if code := runModelProfilesCreate(args, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, store); code != 0 {
		t.Fatalf("create exit = %d, stderr=%s", code, stderr.String())
	}
	requests := fake.all()
	if len(requests) != 1 {
		t.Fatalf("requests = %#v", requests)
	}
	assertRequest(t, requests[0], http.MethodPost, orgProfilesPath)
	body := requests[0].Body
	if _, hasStore := body["credential_store_installation_id"]; hasStore || body["auth_type"] != "none" || body["default_model"] != "gpt-x" || body["display_name"] != "primary" {
		t.Fatalf("create body = %#v", body)
	}
	if _, ok := body["recipients"]; ok {
		t.Fatalf("auth_type none must not send recipients: %#v", body)
	}
}

// TestModelProfilesCreateAPIKeyFromStdinIsSealed proves the key is read from
// stdin, sent only as KMP1 envelopes that the runtime key opens, and never
// printed.
func TestModelProfilesCreateAPIKeyFromStdinIsSealed(t *testing.T) {
	private, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		switch r.Path {
		case recipientsPath:
			_, _ = w.Write([]byte(`{"credential_store_installation_id":"` + testStoreID + `","recipients":[{"runtime_installation_id":"` + testRuntimeID + `","key_id":"k1","public_key":"` + base64.RawStdEncoding.EncodeToString(private.PublicKey().Bytes()) + `"}]}`))
		default:
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(testProfileJSON))
		}
	})
	var stdout, stderr bytes.Buffer
	args := []string{"--workspace", "Main", "--agent", testAgentID, "--display-name", "primary", "--endpoint", "https://api.example.com/v1", "--auth-type", "api_key", "--default-model", "gpt-x"}
	if code := runModelProfilesCreate(args, &stdout, &stderr, strings.NewReader(testAPIKey+"\n"), http.DefaultClient, store); code != 0 {
		t.Fatalf("create exit = %d, stderr=%s", code, stderr.String())
	}
	requests := fake.all()
	if len(requests) != 2 {
		t.Fatalf("requests = %#v", requests)
	}
	assertRequest(t, requests[0], http.MethodGet, recipientsPath)
	if requests[0].Query != "agent_id="+testAgentID+"&workspace_id="+testWorkspaceID {
		t.Fatalf("recipients query = %q", requests[0].Query)
	}
	create := requests[1]
	assertRequest(t, create, http.MethodPost, wsProfilesPath)
	for _, r := range requests {
		if strings.Contains(r.Raw, testAPIKey) || strings.Contains(r.Query, testAPIKey) {
			t.Fatalf("plaintext API key sent to %s %s", r.Method, r.Path)
		}
	}
	if strings.Contains(stdout.String(), testAPIKey) || strings.Contains(stderr.String(), testAPIKey) {
		t.Fatal("API key was printed")
	}
	if create.Body["agent_id"] != testAgentID || create.Body["credential_store_installation_id"] != testStoreID {
		t.Fatalf("create body = %#v", create.Body)
	}
	recipients, _ := create.Body["recipients"].([]any)
	if len(recipients) != 1 {
		t.Fatalf("recipients = %#v", create.Body["recipients"])
	}
	recipient := recipients[0].(map[string]any)
	opened, err := openKMP1ForTest(recipient["sealed_payload"].(string), recipient["runtime_installation_id"].(string), recipient["key_id"].(string), private)
	if err != nil || opened != testAPIKey {
		t.Fatalf("runtime key opened %q, %v", opened, err)
	}
}

func TestModelProfilesAPIKeyIsNeverAFlag(t *testing.T) {
	for _, command := range []string{"create", "update"} {
		var stdout, stderr bytes.Buffer
		args := []string{command, "--api-key", testAPIKey}
		if code := runModelProfilesCommand(args, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, &memoryCredentialStore{}); code != 2 {
			t.Fatalf("%s --api-key exit = %d, want 2", command, code)
		}
		if strings.Contains(stdout.String(), testAPIKey) || strings.Contains(stderr.String(), testAPIKey) {
			t.Fatalf("%s echoed the key: %s", command, stderr.String())
		}
	}
}

func TestModelProfilesCreateAPIKeyRequiresStdin(t *testing.T) {
	var calls atomic.Int32
	_, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) { calls.Add(1) })
	var stdout, stderr bytes.Buffer
	args := []string{"--display-name", "p", "--endpoint", "https://api.example.com/v1", "--auth-type", "api_key", "--default-model", "m"}
	if code := runModelProfilesCreate(args, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, store); code != 2 {
		t.Fatalf("create exit = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "no API key on stdin") || calls.Load() != 0 {
		t.Fatalf("stderr=%q calls=%d", stderr.String(), calls.Load())
	}
}

func TestModelProfilesCreateNoRecipientsFailsBeforeCreate(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"credential_store_installation_id":"` + testStoreID + `","recipients":[]}`))
	})
	var stdout, stderr bytes.Buffer
	args := []string{"--display-name", "p", "--endpoint", "https://api.example.com/v1", "--auth-type", "api_key", "--default-model", "m"}
	if code := runModelProfilesCreate(args, &stdout, &stderr, strings.NewReader(testAPIKey), http.DefaultClient, store); code != 1 {
		t.Fatalf("create exit = %d, want 1", code)
	}
	assertRequest(t, fake.only(t), http.MethodGet, recipientsPath)
	if !strings.Contains(stderr.String(), "credential store not ready (no_sync_runtime)") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestModelProfilesCreateValidation(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"--display-name", "x"}, "--default-model"},
		{[]string{"--display-name", "x", "--endpoint", "https://e", "--auth-type", "bearer", "--default-model", "m"}, "none or api_key"},
		{[]string{"--display-name", "x", "--endpoint", "https://e", "--auth-type", "none", "--default-model", "m", "--agent", testAgentID}, "require --workspace"},
		{[]string{"--workspace", "Main", "--display-name", "x", "--endpoint", "https://e", "--auth-type", "api_key", "--default-model", "m"}, "--agent or --workspace-default"},
	}
	for _, tc := range cases {
		var stdout, stderr bytes.Buffer
		if code := runModelProfilesCreate(tc.args, &stdout, &stderr, strings.NewReader(testAPIKey), http.DefaultClient, &memoryCredentialStore{}); code != 2 {
			t.Fatalf("create %v exit = %d, want 2", tc.args, code)
		}
		if !strings.Contains(stderr.String(), tc.want) {
			t.Fatalf("create %v stderr = %q, want %q", tc.args, stderr.String(), tc.want)
		}
	}
}

func TestModelProfilesUpdateSendsOnlyChangedFieldsWithPUT(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(testProfileJSON))
	})
	var stdout, stderr bytes.Buffer
	if code := runModelProfilesUpdate([]string{testProfileID, "--display-name", "renamed"}, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, store); code != 0 {
		t.Fatalf("update exit = %d, stderr=%s", code, stderr.String())
	}
	got := fake.only(t)
	assertRequest(t, got, http.MethodPut, orgProfilesPath+"/"+testProfileID)
	if len(got.Body) != 1 || got.Body["display_name"] != "renamed" {
		t.Fatalf("update body = %#v", got.Body)
	}
}

func TestModelProfilesUpdateRotateKeySealsToAssignedAgentRuntimes(t *testing.T) {
	private, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		switch {
		case r.Path == recipientsPath:
			_, _ = w.Write([]byte(`{"credential_store_installation_id":"` + testStoreID + `","recipients":[{"runtime_installation_id":"` + testRuntimeID + `","key_id":"k1","public_key":"` + base64.RawStdEncoding.EncodeToString(private.PublicKey().Bytes()) + `"}]}`))
		case r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"profile_id":"` + testProfileID + `","assigned_agent_id":"` + testAgentID + `","auth_type":"api_key"}`))
		default:
			_, _ = w.Write([]byte(testProfileJSON))
		}
	})
	var stdout, stderr bytes.Buffer
	args := []string{testProfileID, "--workspace", "Main", "--rotate-key"}
	if code := runModelProfilesUpdate(args, &stdout, &stderr, strings.NewReader(testAPIKey), http.DefaultClient, store); code != 0 {
		t.Fatalf("update exit = %d, stderr=%s", code, stderr.String())
	}
	requests := fake.all()
	if len(requests) != 3 {
		t.Fatalf("requests = %#v", requests)
	}
	assertRequest(t, requests[0], http.MethodGet, wsProfilesPath+"/"+testProfileID)
	assertRequest(t, requests[1], http.MethodGet, recipientsPath)
	if requests[1].Query != "agent_id="+testAgentID+"&workspace_id="+testWorkspaceID {
		t.Fatalf("recipients query = %q", requests[1].Query)
	}
	assertRequest(t, requests[2], http.MethodPut, wsProfilesPath+"/"+testProfileID)
	if strings.Contains(requests[2].Raw, testAPIKey) {
		t.Fatal("plaintext API key sent")
	}
	recipient := requests[2].Body["recipients"].([]any)[0].(map[string]any)
	if opened, err := openKMP1ForTest(recipient["sealed_payload"].(string), testRuntimeID, "k1", private); err != nil || opened != testAPIKey {
		t.Fatalf("runtime key opened %q, %v", opened, err)
	}
}

const (
	testSecretName    = "acme/openai"
	testSecretVersion = "0123456789abcdef0123456789abcdef"
)

// TestModelProfilesCreateWithSecretName proves a reference profile reads no
// key, seals nothing, sends the name for the catalog to compose, and still
// sends the resolved credential store.
func TestModelProfilesCreateWithSecretName(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		switch r.Path {
		case recipientsPath:
			// No credential-sync runtime: a reference profile does not need one.
			_, _ = w.Write([]byte(`{"credential_store_installation_id":"` + testStoreID + `","recipients":[]}`))
		default:
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(testProfileJSON))
		}
	})
	var stdout, stderr bytes.Buffer
	args := []string{"--workspace", "Main", "--display-name", "primary", "--endpoint", "https://api.example.com/v1", "--auth-type", "api_key", "--default-model", "gpt-x", "--secret-name", testSecretName}
	if code := runModelProfilesCreate(args, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, store); code != 0 {
		t.Fatalf("create exit = %d, stderr=%s", code, stderr.String())
	}
	requests := fake.all()
	if len(requests) != 2 {
		t.Fatalf("requests = %#v", requests)
	}
	assertRequest(t, requests[0], http.MethodGet, recipientsPath)
	create := requests[1]
	assertRequest(t, create, http.MethodPost, wsProfilesPath)
	if create.Body["secret_name"] != testSecretName || create.Body["credential_store_installation_id"] != testStoreID || create.Body["auth_type"] != "api_key" {
		t.Fatalf("create body = %#v", create.Body)
	}
	for _, field := range []string{"recipients", "secret_ref", "secret_version"} {
		if _, ok := create.Body[field]; ok {
			t.Fatalf("reference create must not send %s: %#v", field, create.Body)
		}
	}
}

func TestModelProfilesCreateWithSecretVersion(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Path == recipientsPath {
			_, _ = w.Write([]byte(`{"credential_store_installation_id":"` + testStoreID + `","recipients":[]}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(testProfileJSON))
	})
	var stdout, stderr bytes.Buffer
	args := []string{"--display-name", "p", "--endpoint", "https://api.example.com/v1", "--auth-type", "api_key", "--default-model", "m", "--secret-name", "openai", "--secret-version", testSecretVersion}
	if code := runModelProfilesCreate(args, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, store); code != 0 {
		t.Fatalf("create exit = %d, stderr=%s", code, stderr.String())
	}
	create := fake.all()[1]
	if create.Body["secret_name"] != "openai" || create.Body["secret_version"] != testSecretVersion {
		t.Fatalf("create body = %#v", create.Body)
	}
}

func TestModelProfilesCreateSecretNameNoStore(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"recipients":[]}`))
	})
	var stdout, stderr bytes.Buffer
	args := []string{"--display-name", "p", "--endpoint", "https://api.example.com/v1", "--auth-type", "api_key", "--default-model", "m", "--secret-name", testSecretName}
	if code := runModelProfilesCreate(args, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, store); code != 1 {
		t.Fatalf("create exit = %d, want 1", code)
	}
	assertRequest(t, fake.only(t), http.MethodGet, recipientsPath)
	if !strings.Contains(stderr.String(), "credential store not ready (no_store)") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestModelProfilesNoSyncRuntimeSuggestsSecretName(t *testing.T) {
	_, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"credential_store_installation_id":"` + testStoreID + `","recipients":[]}`))
	})
	var stdout, stderr bytes.Buffer
	args := []string{"--display-name", "p", "--endpoint", "https://api.example.com/v1", "--auth-type", "api_key", "--default-model", "m"}
	if code := runModelProfilesCreate(args, &stdout, &stderr, strings.NewReader(testAPIKey), http.DefaultClient, store); code != 1 {
		t.Fatalf("create exit = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "no_sync_runtime") || !strings.Contains(stderr.String(), "--secret-name") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestModelProfilesSecretNameValidation(t *testing.T) {
	base := []string{"create", "--display-name", "x", "--endpoint", "https://e.example", "--default-model", "m"}
	with := func(extra ...string) []string { return append(append([]string{}, base...), extra...) }
	cases := []struct {
		name  string
		args  []string
		stdin string
		want  string
	}{
		{"create auth none", with("--auth-type", "none", "--secret-name", testSecretName), "", "requires --auth-type api_key"},
		{"create full ref", with("--auth-type", "api_key", "--secret-name", "https://acme.vault.azure.net/secrets/openai"), "", "not a full reference"},
		{"create bad version", with("--auth-type", "api_key", "--secret-name", "openai", "--secret-version", "latest"), "", "--secret-version must be"},
		{"create version alone", with("--auth-type", "api_key", "--secret-version", testSecretVersion), testAPIKey, "--secret-version requires --secret-name"},
		{"create piped key", with("--auth-type", "api_key", "--secret-name", testSecretName), testAPIKey + "\n", "do not pipe a key"},
		{"create secret-ref removed", with("--auth-type", "api_key", "--secret-ref", "aws-secrets-manager://us-east-1/x"), "", "secret-ref"},
		{"update auth none", []string{"update", testProfileID, "--auth-type", "none", "--secret-name", testSecretName}, "", "--auth-type none"},
		{"update rotate", []string{"update", testProfileID, "--rotate-key", "--secret-name", testSecretName}, "", "--rotate-key"},
		{"update version alone", []string{"update", testProfileID, "--secret-version", "3"}, "", "--secret-version requires --secret-name"},
		{"update piped key", []string{"update", testProfileID, "--secret-name", testSecretName}, testAPIKey, "do not pipe a key"},
		{"update bad name", []string{"update", testProfileID, "--secret-name", "has space"}, "", "--secret-name must be"},
		{"create key as name", with("--auth-type", "api_key", "--secret-name", "sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123"), "", "looks like an API key"},
		{"update key as name", []string{"update", testProfileID, "--secret-name", "sk-proj-abcdefghijklmnopqrstuvwxyz0123"}, "", "looks like an API key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake, store := newProfileConsole(t, failOnRequest(t))
			var stdout, stderr bytes.Buffer
			if code := runModelProfilesCommand(tc.args, &stdout, &stderr, strings.NewReader(tc.stdin), http.DefaultClient, store); code != 2 {
				t.Fatalf("exit = %d, want 2 (stderr=%s)", code, stderr.String())
			}
			if fake.count() != 0 || !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("requests=%d stderr=%q, want %q", fake.count(), stderr.String(), tc.want)
			}
			if strings.Contains(stderr.String(), testAPIKey) || strings.Contains(stderr.String(), "has space") || strings.Contains(stderr.String(), "abcdefghij") {
				t.Fatalf("stderr echoed a value: %q", stderr.String())
			}
		})
	}
}

func TestValidateSecretName(t *testing.T) {
	for _, tc := range []struct{ name, version string }{
		{"openai", ""},
		{"openai-prod", testSecretVersion}, // Azure
		{"acme/openai+v2=x.y@z", ""},       // AWS
		{"openai-prod", "12"},              // GCP
		{strings.Repeat("a", 512), ""},     // AWS maximum
	} {
		if err := validateSecretName(tc.name, tc.version); err != nil {
			t.Errorf("validateSecretName(%q, %q) = %v", tc.name, tc.version, err)
		}
	}
	for _, tc := range []struct{ name, version string }{
		{"", ""},
		{strings.Repeat("a", 513), ""},
		{"aws-secrets-manager://us-east-1/x", ""},
		{"a b", ""},
		{"openai", "latest"},
		{"openai", "0123456789abcdef"},
	} {
		if err := validateSecretName(tc.name, tc.version); err == nil {
			t.Errorf("validateSecretName(%q, %q) = nil, want error", tc.name, tc.version)
		}
	}
}

// TestValidateSecretNameRejectsKeys checks that a pasted provider key is
// refused as a --secret-name, even where its characters fit a store's name
// rule, and that the error never echoes it.
func TestValidateSecretNameRejectsKeys(t *testing.T) {
	for _, key := range []string{
		"sk-abcdefghijklmnopqrstuvwxyz0123456789",
		"sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789",
		"sk-proj-abcdefghijklmnopqrstuvwxyz0123456789",
		"sk_live_abcdefghijklmnop",
		"ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"github_pat_abcdefghijklmnop",
		"xoxb-123-456-abcdef",
		"AKIAABCDEFGHIJKLMNOP",
		"AIzaSyabcdefghijklmnopqrstuvwxyz",
		"kh_live_abcdefghijklmnop",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abcdefghijklmnop",
	} {
		err := validateSecretName(key, "")
		if err == nil {
			t.Errorf("validateSecretName accepted a key-shaped name %q", key)
			continue
		}
		if !strings.Contains(err.Error(), "looks like an API key") || strings.Contains(err.Error(), key) {
			t.Errorf("validateSecretName(%q) = %q", key, err)
		}
	}
	for _, name := range []string{"openai-sk", "skeleton", "ask-openai", "anthropic-prod"} {
		if err := validateSecretName(name, ""); err != nil {
			t.Errorf("validateSecretName(%q) = %v", name, err)
		}
	}
}

// TestSecretNameGCPRule pins the GCP branch to kei-proxy's rule, which the
// catalog enforces: a lowercase letter, then lowercase letters, digits and
// hyphens, 255 characters at most.
func TestSecretNameGCPRule(t *testing.T) {
	for _, name := range []string{"o", "openai-prod-2", "a" + strings.Repeat("b", 254)} {
		if !secretNameGCP.MatchString(name) {
			t.Errorf("GCP rule rejected %q", name)
		}
	}
	for _, name := range []string{"", "2openai", "OpenAI", "openai_prod", "-x", "a" + strings.Repeat("b", 255)} {
		if secretNameGCP.MatchString(name) {
			t.Errorf("GCP rule accepted %q", name)
		}
	}
}

func TestModelProfilesUpdateSecretName(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		switch r.Path {
		case recipientsPath:
			_, _ = w.Write([]byte(`{"credential_store_installation_id":"` + testStoreID + `","recipients":[]}`))
		default:
			_, _ = w.Write([]byte(testProfileJSON))
		}
	})
	var stdout, stderr bytes.Buffer
	args := []string{testProfileID, "--auth-type", "api_key", "--secret-name", testSecretName}
	if code := runModelProfilesUpdate(args, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, store); code != 0 {
		t.Fatalf("update exit = %d, stderr=%s", code, stderr.String())
	}
	requests := fake.all()
	if len(requests) != 2 {
		t.Fatalf("requests = %#v", requests)
	}
	assertRequest(t, requests[0], http.MethodGet, recipientsPath)
	put := requests[1]
	assertRequest(t, put, http.MethodPut, orgProfilesPath+"/"+testProfileID)
	// The name and version replace the reference together: no
	// --secret-version clears a pinned one.
	if len(put.Body) != 3 || put.Body["secret_name"] != testSecretName || put.Body["secret_version"] != "" || put.Body["auth_type"] != "api_key" {
		t.Fatalf("update body = %#v", put.Body)
	}
}

func TestModelProfilesListShowsReferenceSecret(t *testing.T) {
	_, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`[{"profile_id":"` + testProfileID + `","display_name":"ref","default_model":"m","auth_type":"api_key","credential_source":"reference","secret_name":"openai","secret_ref":"https://acme.vault.azure.net/secrets/openai","status":"active","endpoint":"https://e.example"},{"profile_id":"44444444-4444-4444-4444-444444444444","display_name":"sync","default_model":"m","auth_type":"api_key","credential_source":"delivered","secret_ref":"https://acme.vault.azure.net/secrets/kei-x","status":"active","endpoint":"https://e.example"}]`))
	})
	var stdout, stderr bytes.Buffer
	if code := runModelProfilesList(nil, &stdout, &stderr, http.DefaultClient, store); code != 0 {
		t.Fatalf("list exit = %d, stderr=%s", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "https://acme.vault.azure.net/secrets/openai") || strings.Contains(out, "kei-x") {
		t.Fatalf("list output = %q", out)
	}
}

// TestRejectPipedKeyNeverBlocks proves the stdin probe returns promptly when
// stdin is an open pipe with no data (a CI runner), and still catches a key
// in a pipe or a file.
func TestRejectPipedKeyNeverBlocks(t *testing.T) {
	old := stdinProbeTimeout
	stdinProbeTimeout = 50 * time.Millisecond
	t.Cleanup(func() { stdinProbeTimeout = old })

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close(); _ = writer.Close() })
	start := time.Now()
	if err := rejectPipedKey(reader); err != nil {
		t.Fatalf("open empty pipe: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("open empty pipe blocked for %s", elapsed)
	}

	keyReader, keyWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = keyReader.Close() })
	_, _ = keyWriter.WriteString(testAPIKey + "\n")
	_ = keyWriter.Close()
	if err := rejectPipedKey(keyReader); err == nil {
		t.Fatal("piped key was not rejected")
	}

	dir := t.TempDir()
	empty, err := os.Create(filepath.Join(dir, "empty"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = empty.Close() })
	if err := rejectPipedKey(empty); err != nil {
		t.Fatalf("empty file: %v", err)
	}
	keyFile := filepath.Join(dir, "key")
	if err := os.WriteFile(keyFile, []byte(testAPIKey), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	if err := rejectPipedKey(file); err == nil {
		t.Fatal("key in a file was not rejected")
	}

	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = devNull.Close() })
	if err := rejectPipedKey(devNull); err != nil {
		t.Fatalf("/dev/null: %v", err)
	}
}

func TestModelProfilesUpdateRequiresAChange(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runModelProfilesUpdate([]string{testProfileID}, &stdout, &stderr, strings.NewReader(""), http.DefaultClient, &memoryCredentialStore{}); code != 2 {
		t.Fatalf("update exit = %d, want 2", code)
	}
}

func TestModelProfilesDelete(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"status":"deleted"}`))
	})
	var stdout, stderr bytes.Buffer
	if code := runModelProfilesDelete([]string{testProfileID}, &stdout, &stderr, http.DefaultClient, store); code != 2 || fake.count() != 0 {
		t.Fatalf("delete without --yes exit = %d, requests = %d", code, fake.count())
	}
	if code := runModelProfilesDelete([]string{testProfileID, "--yes", "--workspace", "Main"}, &stdout, &stderr, http.DefaultClient, store); code != 0 {
		t.Fatalf("delete exit = %d, stderr=%s", code, stderr.String())
	}
	assertRequest(t, fake.only(t), http.MethodDelete, wsProfilesPath+"/"+testProfileID)
	if !strings.Contains(stdout.String(), "deleted") {
		t.Fatalf("delete output = %q", stdout.String())
	}
}

func TestModelProfilesSetDefaultOrgUsesCustomMethod(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"default_model_profile_id":"` + testProfileID + `"}`))
	})
	var stdout, stderr bytes.Buffer
	if code := runModelProfilesSetDefault([]string{testProfileID}, &stdout, &stderr, http.DefaultClient, store); code != 0 {
		t.Fatalf("set-default exit = %d, stderr=%s", code, stderr.String())
	}
	got := fake.only(t)
	assertRequest(t, got, http.MethodPost, orgProfilesPath+":setDefault")
	if len(got.Body) != 1 || got.Body["profile_id"] != testProfileID {
		t.Fatalf("setDefault body = %#v", got.Body)
	}
}

func TestModelProfilesSetDefaultWorkspace(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(testProfileJSON))
	})
	var stdout, stderr bytes.Buffer
	if code := runModelProfilesSetDefault([]string{testProfileID, "--workspace", "Main"}, &stdout, &stderr, http.DefaultClient, store); code != 0 {
		t.Fatalf("set-default exit = %d, stderr=%s", code, stderr.String())
	}
	got := fake.only(t)
	assertRequest(t, got, http.MethodPut, wsProfilesPath+"/"+testProfileID)
	if len(got.Body) != 1 || got.Body["is_workspace_default"] != true {
		t.Fatalf("workspace default body = %#v", got.Body)
	}
}

func TestModelProfilesAssignUnassignAssignment(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte(`{"workspace_id":"` + testWorkspaceID + `","agent_id":"` + testAgentID + `","model_profile_id":"` + testProfileID + `"}`))
	})
	var stdout, stderr bytes.Buffer
	if code := runModelProfilesAssign([]string{testProfileID, "--workspace", "Main", "--agent", testAgentID}, &stdout, &stderr, http.DefaultClient, store); code != 0 {
		t.Fatalf("assign exit = %d, stderr=%s", code, stderr.String())
	}
	if code := runModelProfilesAssignment([]string{"--workspace", "Main", "--agent", testAgentID}, &stdout, &stderr, http.DefaultClient, store); code != 0 {
		t.Fatalf("assignment exit = %d, stderr=%s", code, stderr.String())
	}
	if code := runModelProfilesUnassign([]string{testProfileID, "--workspace", "Main", "--agent", testAgentID}, &stdout, &stderr, http.DefaultClient, store); code != 0 {
		t.Fatalf("unassign exit = %d, stderr=%s", code, stderr.String())
	}
	requests := fake.all()
	if len(requests) != 3 {
		t.Fatalf("requests = %#v", requests)
	}
	assertRequest(t, requests[0], http.MethodPost, agentAssignPath)
	if len(requests[0].Body) != 1 || requests[0].Body["model_profile_id"] != testProfileID {
		t.Fatalf("assign body = %#v", requests[0].Body)
	}
	assertRequest(t, requests[1], http.MethodGet, agentAssignPath)
	assertRequest(t, requests[2], http.MethodDelete, agentAssignPath+"/"+testProfileID)
	if !strings.Contains(stdout.String(), "assignment removed") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestModelProfilesWorkspaceAndAgentRequired(t *testing.T) {
	t.Setenv("KEI_WORKSPACE_ID", "")
	cases := map[string][]string{
		"assign no agent":       {"assign", testProfileID, "--workspace", "Main"},
		"assign no workspace":   {"assign", testProfileID, "--agent", testAgentID},
		"assign bad agent":      {"assign", testProfileID, "--workspace", "Main", "--agent", "bot"},
		"unassign no workspace": {"unassign", "--agent", testAgentID},
		"assignment no agent":   {"assignment", "--workspace", "Main"},
		"readiness no ws":       {"readiness", testProfileID},
	}
	for name, args := range cases {
		want := 2
		var stdout, stderr bytes.Buffer
		if code := runModelProfilesCommand(args, &stdout, &stderr, nil, http.DefaultClient, &memoryCredentialStore{}); code != want {
			t.Errorf("%s exit = %d, want %d (stderr=%s)", name, code, want, stderr.String())
		}
	}
}

func TestModelProfilesReadiness(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(`{"profile_id":"` + testProfileID + `","workspace_id":"` + testWorkspaceID + `","state":"ready","runtimes":[]}`))
	})
	var stdout, stderr bytes.Buffer
	if code := runModelProfilesReadiness([]string{testProfileID, "--workspace", "Main"}, &stdout, &stderr, http.DefaultClient, store); code != 0 {
		t.Fatalf("readiness exit = %d, stderr=%s", code, stderr.String())
	}
	assertRequest(t, fake.only(t), http.MethodGet, wsProfilesPath+"/"+testProfileID+"/readiness")
	if !strings.Contains(stdout.String(), `"state":"ready"`) {
		t.Fatalf("readiness output = %s", stdout.String())
	}
}

func TestValidateModelProfileEndpoint(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		rule     string // "" means valid
	}{
		{"https", "https://api.openai.com/v1", ""},
		{"https with port and path", "https://llm.internal:8443/v1/chat", ""},
		{"https bare host", "https://llm.internal", ""},
		{"http rejected", "http://llm.internal/v1", "scheme \"http\" is not https"},
		{"other scheme rejected", "ftp://llm.internal/v1", "scheme \"ftp\" is not https"},
		{"no scheme or host", "llm.internal/v1", "has no host"},
		{"empty host", "https:///v1", "has no host"},
		{"userinfo", "https://user:pass@llm.internal/v1", "embedded credentials"},
		{"user only", "https://user@llm.internal/v1", "embedded credentials"},
		{"query", "https://llm.internal/v1?key=abc", "query"},
		{"empty query marker is allowed like the console", "https://llm.internal/v1?", ""},
		{"fragment", "https://llm.internal/v1#frag", "fragment"},
		{"unparsable", "https://llm internal/%zz", "not a valid URL"},
		{"control character", "https://llm.internal/\x7f", "not a valid URL"},
		{"empty", "", "has no host"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateModelProfileEndpoint(tt.endpoint)
			if tt.rule == "" {
				if err != nil {
					t.Fatalf("validate(%q) = %v, want valid", tt.endpoint, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("validate(%q) = nil, want error naming %q", tt.endpoint, tt.rule)
			}
			if !strings.Contains(err.Error(), tt.rule) {
				t.Fatalf("validate(%q) = %q, want it to name %q", tt.endpoint, err, tt.rule)
			}
			if !strings.HasPrefix(err.Error(), "endpoint must be an https URL without embedded credentials, query, or fragment") {
				t.Fatalf("validate(%q) = %q, want the console's rule sentence", tt.endpoint, err)
			}
		})
	}
}

// TestModelProfilesTestEndpointIsLocal matches the console's Test button
// (POST /api/model-profiles/test), which validates the endpoint and never
// contacts the provider: the CLI makes no request at all.
func TestModelProfilesTestEndpointIsLocal(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		code     int
		stdout   string
		stderr   string
	}{
		{"valid", "https://api.openai.com/v1", 0, modelProfileTestOK + "\n", ""},
		{"http", "http://llm.internal/v1", 1, "", "scheme \"http\" is not https"},
		{"userinfo", "https://u:p@llm.internal/v1", 1, "", "embedded credentials"},
		{"query", "https://llm.internal/v1?a=b", 1, "", "query string"},
		{"fragment", "https://llm.internal/v1#x", 1, "", "fragment"},
		{"no host", "llm.internal", 1, "", "has no host"},
		{"unparsable", "https://llm internal/%zz", 1, "", "not a valid URL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake, store := newProfileConsole(t, failOnRequest(t))
			var stdout, stderr bytes.Buffer
			code := runModelProfilesCommand([]string{"test", "--endpoint", tt.endpoint}, &stdout, &stderr, nil, http.DefaultClient, store)
			if code != tt.code {
				t.Fatalf("exit = %d, want %d (stderr=%s)", code, tt.code, stderr.String())
			}
			if fake.count() != 0 {
				t.Fatalf("test made %d requests, want none", fake.count())
			}
			if stdout.String() != tt.stdout {
				t.Fatalf("stdout = %q, want %q", stdout.String(), tt.stdout)
			}
			if tt.stderr == "" && stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want empty", stderr.String())
			}
			if tt.stderr != "" && (!strings.HasPrefix(stderr.String(), "model-profiles test: ") || !strings.Contains(stderr.String(), tt.stderr)) {
				t.Fatalf("stderr = %q, want it to name %q", stderr.String(), tt.stderr)
			}
		})
	}
}

// TestModelProfilesTestNeedsNoLogin: --endpoint validation works logged out.
// TestModelProfilesTestNeverEchoesEndpoint: userinfo or a query may hold a
// secret, so a rejected endpoint is never printed.
func TestModelProfilesTestNeverEchoesEndpoint(t *testing.T) {
	for _, endpoint := range []string{"https://u:sekret@llm.internal/v1", "https://llm.internal/v1?api_key=sekret", "https://llm.internal/v1#sekret", "https://u:sekret@llm internal/"} {
		var stdout, stderr bytes.Buffer
		if code := runModelProfilesCommand([]string{"test", "--endpoint", endpoint}, &stdout, &stderr, nil, http.DefaultClient, &memoryCredentialStore{}); code != 1 {
			t.Fatalf("%s exit = %d, want 1", endpoint, code)
		}
		if strings.Contains(stdout.String()+stderr.String(), "sekret") {
			t.Fatalf("echoed the secret: %q", stderr.String())
		}
	}
}

func TestModelProfilesTestNeedsNoLogin(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runModelProfilesCommand([]string{"test", "--endpoint", "https://api.openai.com/v1"}, &stdout, &stderr, nil, http.DefaultClient, &memoryCredentialStore{})
	if code != 0 || stdout.String() != modelProfileTestOK+"\n" {
		t.Fatalf("exit = %d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestModelProfilesTestSuccessMessageMatchesConsole(t *testing.T) {
	const console = "Configuration is valid; provider credentials will be verified by credential sync."
	if modelProfileTestOK != console {
		t.Fatalf("message = %q, want the console's %q", modelProfileTestOK, console)
	}
}

func TestModelProfilesTestUsage(t *testing.T) {
	t.Setenv("KEI_WORKSPACE_ID", "")
	cases := map[string][]string{
		"nothing":              {"test"},
		"empty endpoint":       {"test", "--endpoint", ""},
		"profile and endpoint": {"test", testProfileID, "--endpoint", "https://api.openai.com/v1"},
		"workspace no profile": {"test", "--workspace", "Main", "--endpoint", "https://api.openai.com/v1"},
		"extra argument":       {"test", testProfileID, "extra"},
		"unknown flag":         {"test", "--model", "m", "--endpoint", "https://api.openai.com/v1"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			fake, store := newProfileConsole(t, failOnRequest(t))
			var stdout, stderr bytes.Buffer
			if code := runModelProfilesCommand(args, &stdout, &stderr, nil, http.DefaultClient, store); code != 2 {
				t.Fatalf("exit = %d, want 2 (stderr=%s)", code, stderr.String())
			}
			if fake.count() != 0 || stdout.Len() != 0 {
				t.Fatalf("requests=%d stdout=%q", fake.count(), stdout.String())
			}
		})
	}
}

// TestModelProfilesTestStoredProfile fetches a profile and validates its
// stored endpoint, pointing at readiness for provider reachability.
func TestModelProfilesTestStoredProfile(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected %s %s", r.Method, r.Path)
		}
		_, _ = w.Write([]byte(testProfileJSON))
	})
	var stdout, stderr bytes.Buffer
	code := runModelProfilesCommand([]string{"test", testProfileID, "--workspace", "Main"}, &stdout, &stderr, nil, http.DefaultClient, store)
	if code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, stderr.String())
	}
	assertRequest(t, fake.only(t), http.MethodGet, wsProfilesPath+"/"+testProfileID)
	want := modelProfileTestOK + "\nTo check that runtimes can reach the provider: kei model-profiles readiness " + testProfileID + " --workspace Main\n"
	if stdout.String() != want {
		t.Fatalf("stdout = %q, want %q", stdout.String(), want)
	}
}

func TestModelProfilesTestStoredProfileOrgLevel(t *testing.T) {
	fake, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(testProfileJSON))
	})
	var stdout, stderr bytes.Buffer
	if code := runModelProfilesCommand([]string{"test", testProfileID}, &stdout, &stderr, nil, http.DefaultClient, store); code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, stderr.String())
	}
	assertRequest(t, fake.only(t), http.MethodGet, orgProfilesPath+"/"+testProfileID)
	if !strings.Contains(stdout.String(), "kei model-profiles readiness "+testProfileID+" --workspace WORKSPACE") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestModelProfilesTestStoredProfileInvalidEndpoint(t *testing.T) {
	_, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		_, _ = w.Write([]byte(strings.Replace(testProfileJSON, "https://api.example.com/v1", "http://api.example.com/v1", 1)))
	})
	var stdout, stderr bytes.Buffer
	if code := runModelProfilesCommand([]string{"test", testProfileID, "--workspace", "Main"}, &stdout, &stderr, nil, http.DefaultClient, store); code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), "scheme \"http\" is not https") {
		t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestModelProfilesTestStoredProfileNotLoggedIn(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runModelProfilesCommand([]string{"test", testProfileID}, &stdout, &stderr, nil, http.DefaultClient, &memoryCredentialStore{}); code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "kei login") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

// TestModelProfilesWriteForbiddenForNonAdmin surfaces the console's admin
// check on writes as a failure with the server's reason.
func TestModelProfilesWriteForbiddenForNonAdmin(t *testing.T) {
	_, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":7,"status":"PERMISSION_DENIED","message":"organization admin required","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"PERMISSION_DENIED","domain":"haikeilabs.com","metadata":{}}]}}`))
	})
	var stdout, stderr bytes.Buffer
	if code := runModelProfilesSetDefault([]string{testProfileID}, &stdout, &stderr, http.DefaultClient, store); code != 1 {
		t.Fatalf("set-default exit = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "organization admin required (HTTP 403)") || stdout.Len() != 0 {
		t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

// TestModelProfilesHTMLFallthroughIsAnError covers a console that does not
// yet proxy these /api/v1 routes: the SPA answers with HTML.
func TestModelProfilesHTMLFallthroughIsAnError(t *testing.T) {
	_, store := newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><html><body>app</body></html>`))
	})
	var stdout, stderr bytes.Buffer
	if code := runModelProfilesList(nil, &stdout, &stderr, http.DefaultClient, store); code != 1 {
		t.Fatalf("list exit = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "returned HTML") || stdout.Len() != 0 {
		t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestModelProfilesCommandDispatch(t *testing.T) {
	tests := []struct {
		args []string
		code int
	}{
		{[]string{}, 0}, // help to stdout
		{[]string{"unknown"}, 2},
		{[]string{"list"}, 1},           // no token
		{[]string{"get"}, 2},            // no profile
		{[]string{"delete", "x"}, 2},    // no --yes
		{[]string{"readiness", "x"}, 2}, // no --workspace
		{[]string{"test"}, 2},           // no --endpoint or profile
	}
	t.Setenv("KEI_WORKSPACE_ID", "")
	for _, tt := range tests {
		var stdout, stderr bytes.Buffer
		if code := runModelProfilesCommand(tt.args, &stdout, &stderr, nil, http.DefaultClient, &memoryCredentialStore{}); code != tt.code {
			t.Errorf("model-profiles %v exit = %d, want %d", tt.args, code, tt.code)
		}
	}
}
