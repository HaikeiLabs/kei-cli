package app

import (
	"bytes"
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
