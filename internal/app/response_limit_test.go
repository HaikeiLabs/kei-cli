package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestWorkspaceLookupLargeResponse(t *testing.T) {
	workspaces := make([]workspaceInfo, 500)
	for i := range workspaces {
		workspaces[i] = workspaceInfo{ID: testWorkspaceID, Name: fmt.Sprintf("workspace-%03d", i)}
	}
	data, err := json.Marshal(workspaces)
	if err != nil {
		t.Fatal(err)
	}
	client, store := limitTestClient(t, string(data))
	var stdout, stderr bytes.Buffer
	if code := runAgentGet([]string{testMoveAgentID, "--workspace", "workspace-499"}, &stdout, &stderr, client, store); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
}

func TestWorkspaceLookupOversizeResponse(t *testing.T) {
	body := `[{"id":"` + testWorkspaceID + `","name":"` + strings.Repeat("x", 4<<20) + `"}]`
	client, store := limitTestClient(t, body)
	var stdout, stderr bytes.Buffer
	code := runAgentGet([]string{testMoveAgentID, "--workspace", "Main"}, &stdout, &stderr, client, store)
	if code == 0 || !strings.Contains(stderr.String(), "too large") || strings.Contains(stderr.String(), "JSON") || stdout.Len() != 0 {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func limitTestClient(t *testing.T, body string) (*http.Client, *memoryCredentialStore) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	const base = "https://example.test"
	t.Setenv("KEI_WEB_URL", base)
	t.Setenv("KEI_WORKSPACE", "")
	t.Setenv("KEI_WORKSPACE_ID", "")
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		data := testGetUpdateAgentJSON
		if strings.HasSuffix(r.URL.Path, "/workspaces") {
			data = body
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(data)), Request: r}, nil
	})}
	return client, &memoryCredentialStore{server: base, token: testToken("org-1")}
}

func TestReadResponseLimit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		name, body string
		wantErr    bool
	}{
		{"at limit", "1234", false},
		{"valid JSON followed by excess", "{}   ", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readResponse(strings.NewReader(tc.body), 4)
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "too large") || got != nil {
					t.Fatalf("got %q, %v; want oversized error and no data", got, err)
				}
			} else if err != nil || string(got) != tc.body {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}

func TestBotErrorsKeepStatusAndCapBody(t *testing.T) {
	for _, action := range []string{"delete", "update", "revoke"} {
		for _, size := range []int{1 << 20, 5 << 20} {
			t.Run(fmt.Sprintf("%s/%dMiB", action, size>>20), func(t *testing.T) {
				t.Setenv("HOME", t.TempDir())
				const base = "https://example.test"
				t.Setenv("KEI_WEB_URL", base)
				client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: 502, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(strings.Repeat("x", size))), Request: r}, nil
				})}
				store := &memoryCredentialStore{server: base, token: testToken("org-1")}
				var stdout, stderr bytes.Buffer
				var code int
				switch action {
				case "delete":
					code = runBotDeleteCommand([]string{updateInstallationID, "--yes"}, &stdout, &stderr, strings.NewReader(""), client, store)
				case "update":
					code = runBotUpdateCommand([]string{"--installation", updateInstallationID, "--name", "test"}, &stdout, &stderr, client, store)
				case "revoke":
					code = runBotLifecycleCommand("revoke", []string{updateInstallationID, "--yes"}, &stdout, &stderr, strings.NewReader(""), client, store)
				}
				if code != 1 || !strings.Contains(stderr.String(), "502") || strings.Count(stderr.String(), "x") > 16<<10 {
					t.Errorf("exit=%d stderr bytes=%d x count=%d has 502=%t", code, stderr.Len(), strings.Count(stderr.String(), "x"), strings.Contains(stderr.String(), "502"))
				}
			})
		}
	}
}

func TestAuditRequestAcceptsFiveMiB(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	payload := `{"records":[],"padding":"` + strings.Repeat("x", 5<<20) + `"}`
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload)), Request: r}, nil
	})}
	session := &apiSession{client: client, baseURL: "https://example.test", token: "test"}
	var stderr bytes.Buffer
	got, ok := auditRequest(session, "audit query", http.MethodGet, "/audit", nil, nil, &stderr)
	if !ok || string(got) != payload {
		t.Fatalf("ok=%v response bytes=%d stderr=%s", ok, len(got), stderr.String())
	}
}

func TestBoundedJSONResponsesRejectOversize(t *testing.T) {
	cases := []struct {
		name   string
		limit  int
		invoke func(*http.Client) error
	}{
		{"runtime updates", 64 << 10, func(client *http.Client) error {
			_, err := readRuntimeUpdateInstructions(context.Background(), client, runtimeConfig{ControlPlaneURL: "https://example.test", RuntimeToken: "test", HarnessURL: "http://127.0.0.1:8088"})
			return err
		}},
		{"runtime identity", 32 << 10, func(client *http.Client) error {
			_, err := verifyRuntimeToken(context.Background(), client, "https://example.test", "test")
			return err
		}},
		{"skills", 1 << 20, func(client *http.Client) error {
			_, err := fetchUpstreamSkillSHAs(context.Background(), client)
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			body := "{}" + strings.Repeat(" ", tc.limit)
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})}
			if err := tc.invoke(client); err == nil || !strings.Contains(err.Error(), "too large") {
				t.Fatalf("error = %v, want too large", err)
			}
		})
	}
}

func TestBotStatusReportsHTML404(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const base = "https://example.test"
	t.Setenv("KEI_WEB_URL", base)
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{"Content-Type": []string{"text/html"}}, Body: io.NopCloser(strings.NewReader("<html>not found</html>")), Request: r}, nil
	})}
	store := &memoryCredentialStore{server: base, token: testToken("org-1")}
	var stdout, stderr bytes.Buffer
	code := runBotStatusCommand([]string{"--installation", updateInstallationID}, &stdout, &stderr, client, store)
	if code != 1 || !strings.Contains(stderr.String(), "returned HTML") || !strings.Contains(stderr.String(), "404") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}
