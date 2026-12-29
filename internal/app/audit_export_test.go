package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

const auditTestOperationID = "55555555-5555-5555-5555-555555555555"

var (
	auditExportPath    = "/api/v1/organizations/" + auditTestOrgID + "/workspaces/" + auditTestWorkspaceID + "/audit-records:export"
	auditOperationPath = "/api/v1/organizations/" + auditTestOrgID + "/workspaces/" + auditTestWorkspaceID + "/operations/" + auditTestOperationID
)

// exportFake is a catalog stand-in for the export custom method and its
// operation. The operation reports pendingPolls not-done answers before the
// final one.
type exportFake struct {
	mu           sync.Mutex
	exportBody   map[string]any
	exportCalls  int
	polls        int
	pendingPolls int
	final        string
	downloadAuth string
	downloaded   bool
}

func (f *exportFake) handler(t *testing.T, serverURL *string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == auditExportPath:
			f.exportCalls++
			if err := json.NewDecoder(r.Body).Decode(&f.exportBody); err != nil {
				t.Errorf("decode export body: %v", err)
			}
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprintf(w, `{"name":"operations/%s","done":false,"state":"PENDING","kind":"audit-records:export","metadata":{"format":"csv"}}`, auditTestOperationID)
		case r.Method == http.MethodGet && r.URL.Path == auditOperationPath:
			f.polls++
			if f.polls <= f.pendingPolls {
				fmt.Fprintf(w, `{"name":"operations/%s","done":false,"state":"RUNNING"}`, auditTestOperationID)
				return
			}
			_, _ = w.Write([]byte(strings.ReplaceAll(f.final, "{{URL}}", *serverURL)))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}
}

func succeededOperation() string {
	return fmt.Sprintf(`{"name":"operations/%s","done":true,"state":"SUCCEEDED","result":{"download_url":"{{URL}}/download/export.csv?sig=abc","expires_at":"2026-12-17T11:00:00Z","record_count":42}}`, auditTestOperationID)
}

func runAuditExportTest(t *testing.T, fake *exportFake, args ...string) (int, string, string) {
	t.Helper()
	return runAuditExportTestWithTimeout(t, fake, 5*time.Second, args...)
}

func runAuditExportTestWithTimeout(t *testing.T, fake *exportFake, timeout time.Duration, args ...string) (int, string, string) {
	t.Helper()
	oldInterval, oldTimeout := auditExportPollInterval, auditExportTimeout
	auditExportPollInterval, auditExportTimeout = time.Millisecond, timeout
	t.Cleanup(func() { auditExportPollInterval, auditExportTimeout = oldInterval, oldTimeout })

	var serverURL string
	api := fake.handler(t, &serverURL)
	server := auditTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		api(w, r)
	})
	serverURL = server.URL
	// The presigned download is a separate host in production; serve it from
	// the same test server but record whether a bearer was sent to it.
	downloadServer := http.NewServeMux()
	downloadServer.HandleFunc("/download/export.csv", func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		fake.downloadAuth = r.Header.Get("Authorization")
		fake.downloaded = true
		fake.mu.Unlock()
		_, _ = w.Write([]byte("timestamp,user\n2026-12-17T10:00:00Z,alice\n"))
	})
	server.Config.Handler = wrapDownload(server.Config.Handler, downloadServer)

	store := &memoryCredentialStore{server: server.URL, token: testToken(auditTestOrgID)}
	var stdout, stderr bytes.Buffer
	code := runAuditCommand(append([]string{"export"}, args...), &stdout, &stderr, strings.NewReader(""), server.Client(), store)
	return code, stdout.String(), stderr.String()
}

// wrapDownload routes /download/ to the download mux and everything else to
// the API handler, which checks the CLI bearer.
func wrapDownload(api http.Handler, download *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/download/") {
			download.ServeHTTP(w, r)
			return
		}
		api.ServeHTTP(w, r)
	})
}

func TestAuditExportStartsOperationWithoutWaiting(t *testing.T) {
	fake := &exportFake{final: succeededOperation()}
	code, stdout, stderr := runAuditExportTest(t, fake, "--workspace", "prod", "--format", "csv",
		"--from", "2026-12-01T00:00:00Z", "--to", "2026-12-17T00:00:00Z")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if fake.exportCalls != 1 {
		t.Fatalf("export calls = %d, want 1", fake.exportCalls)
	}
	if fake.polls != 0 {
		t.Fatalf("polled %d times without --wait", fake.polls)
	}
	want := map[string]any{"format": "csv", "start": "2026-12-01T00:00:00Z", "end": "2026-12-17T00:00:00Z"}
	for k, v := range want {
		if fake.exportBody[k] != v {
			t.Errorf("export body %s = %v, want %v", k, fake.exportBody[k], v)
		}
	}
	if !strings.Contains(stdout, "operations/"+auditTestOperationID) || !strings.Contains(stdout, "--wait") {
		t.Fatalf("stdout = %q", stdout)
	}
}

func TestAuditExportDefaultsToNDJSONAndAcceptsWorkspaceID(t *testing.T) {
	fake := &exportFake{final: succeededOperation()}
	code, _, stderr := runAuditExportTest(t, fake, "--workspace", auditTestWorkspaceID)
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if fake.exportBody["format"] != "json" {
		t.Fatalf("format = %v, want json", fake.exportBody["format"])
	}
	if _, ok := fake.exportBody["start"]; ok {
		t.Fatalf("start sent without --from: %v", fake.exportBody)
	}
}

func TestAuditExportWaitPollsOperationUntilDone(t *testing.T) {
	fake := &exportFake{pendingPolls: 2, final: succeededOperation()}
	code, stdout, stderr := runAuditExportTest(t, fake, "--workspace", "prod", "--wait")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if fake.polls != 3 {
		t.Fatalf("polls = %d, want 3", fake.polls)
	}
	for _, s := range []string{"42 records", "/download/export.csv?sig=abc", "2026-12-17T11:00:00Z"} {
		if !strings.Contains(stdout, s) {
			t.Errorf("stdout missing %q:\n%s", s, stdout)
		}
	}
	if fake.downloaded {
		t.Fatal("downloaded without --out")
	}
}

func TestAuditExportWaitOutDownloadsWithoutBearer(t *testing.T) {
	fake := &exportFake{pendingPolls: 1, final: succeededOperation()}
	out := filepath.Join(t.TempDir(), "audit.csv")
	code, stdout, stderr := runAuditExportTest(t, fake, "--workspace", "prod", "--format", "csv", "--wait", "--out", out)
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "alice") {
		t.Fatalf("file = %q", data)
	}
	if fake.downloadAuth != "" {
		t.Fatalf("download sent Authorization %q to the presigned URL", fake.downloadAuth)
	}
	info, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 0600", info.Mode().Perm())
	}
	if !strings.Contains(stdout, out) || strings.Contains(stdout, "sig=abc") {
		t.Fatalf("stdout = %q", stdout)
	}
}

func TestAuditExportWaitJSONPrintsOperation(t *testing.T) {
	fake := &exportFake{final: succeededOperation()}
	code, stdout, stderr := runAuditExportTest(t, fake, "--workspace", "prod", "--wait", "--json")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	var op struct {
		Name   string `json:"name"`
		Done   bool   `json:"done"`
		Result struct {
			RecordCount int `json:"record_count"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdout), &op); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if !op.Done || op.Result.RecordCount != 42 || op.Name != "operations/"+auditTestOperationID {
		t.Fatalf("operation = %+v", op)
	}
}

// TestAuditExportWarnsAboutRecordsLeftOut: records that are missing from the
// file are named on stderr only. Stdout, the file and the exit code are those
// of a complete export.
func TestAuditExportWarnsAboutRecordsLeftOut(t *testing.T) {
	const file = "timestamp,user\n2026-12-17T10:00:00Z,alice\n"
	download := regexp.MustCompile(`http://[^/]+/download`)
	for _, mode := range []struct {
		name string
		args []string
		out  bool
	}{
		{"url", nil, false},
		{"file", nil, true},
		{"json", []string{"--json"}, false},
		{"file and json", []string{"--json"}, true},
	} {
		// run returns stdout with the test server's address and the file name
		// replaced, so two runs can be compared.
		run := func(t *testing.T, field string) (stdout, stderr string) {
			t.Helper()
			fake := &exportFake{final: strings.Replace(succeededOperation(), `"record_count":42`, `"record_count":42`+field, 1)}
			args := append([]string{"--workspace", "prod", "--wait"}, mode.args...)
			out := filepath.Join(t.TempDir(), "audit.csv")
			if mode.out {
				args = append(args, "--out", out)
			}
			code, stdout, stderr := runAuditExportTest(t, fake, args...)
			if code != 0 {
				t.Fatalf("exit = %d, want 0; stderr = %s", code, stderr)
			}
			if mode.out {
				if data, err := os.ReadFile(out); err != nil || string(data) != file {
					t.Errorf("file = %q, err = %v, want %q", data, err, file)
				}
			}
			stdout = download.ReplaceAllString(stdout, "URL")
			return strings.ReplaceAll(stdout, out, "FILE"), stderr
		}
		for _, tc := range []struct{ name, field, want string }{
			{"missing", "", ""},
			{"0", `,"records_left_out":0`, ""},
			{"1", `,"records_left_out":1`, "warning: 1 record was too large for this export and was left out\n"},
			{"3", `,"records_left_out":3`, "warning: 3 records were too large for this export and were left out\n"},
		} {
			t.Run(mode.name+"/"+tc.name, func(t *testing.T) {
				complete, _ := run(t, "")
				stdout, stderr := run(t, tc.field)
				if stderr != tc.want {
					t.Errorf("stderr = %q, want %q", stderr, tc.want)
				}
				if len(mode.args) == 0 {
					if stdout != complete {
						t.Errorf("stdout = %q, want %q", stdout, complete)
					}
					return
				}
				// --json prints the operation as the server sent it.
				want := complete
				if tc.field != "" {
					want = strings.Replace(complete, `"record_count": 42`, `"record_count": 42,`+"\n    "+strings.Replace(tc.field[1:], ":", ": ", 1), 1)
				}
				if stdout != want {
					t.Errorf("stdout = %q, want %q", stdout, want)
				}
			})
		}
	}
}

func TestAuditExportFailedOperation(t *testing.T) {
	fake := &exportFake{final: fmt.Sprintf(`{"name":"operations/%s","done":true,"state":"FAILED","error":{"code":500,"status":"INTERNAL","message":"archive unavailable"}}`, auditTestOperationID)}
	code, _, stderr := runAuditExportTest(t, fake, "--workspace", "prod", "--wait")
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(stderr, "archive unavailable") {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestAuditExportTimesOut(t *testing.T) {
	fake := &exportFake{pendingPolls: 1 << 30, final: succeededOperation()}
	code, _, stderr := runAuditExportTestWithTimeout(t, fake, 20*time.Millisecond, "--workspace", "prod", "--wait")
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(stderr, "timed out") || !strings.Contains(stderr, "operations/"+auditTestOperationID) {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestAuditExportMaps4xx(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"admin", http.StatusForbidden, `{"error":{"code":403,"message":"organization administrator role is required","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"ORGANIZATION_ADMINISTRATOR_ROLE_IS_REQUIRED"}]}}`, "owner or admin role is required"},
		{"bad range", http.StatusBadRequest, `{"error":{"code":400,"message":"end must not be before start","status":"INVALID_ARGUMENT"}}`, "HTTP 400): end must not be before start"},
		{"workspace", http.StatusNotFound, `{"error":{"code":404,"message":"workspace not found","status":"NOT_FOUND"}}`, "HTTP 404): workspace not found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := auditTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != auditExportPath {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			store := &memoryCredentialStore{server: server.URL, token: testToken(auditTestOrgID)}
			var stdout, stderr bytes.Buffer
			code := runAuditCommand([]string{"export", "--workspace", "prod", "--wait"}, &stdout, &stderr, strings.NewReader(""), server.Client(), store)
			if code != 1 {
				t.Fatalf("exit = %d, want 1", code)
			}
			if !strings.Contains(stderr.String(), "audit export") || !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), tc.want)
			}
		})
	}
}

func TestAuditExportRequiresWorkspace(t *testing.T) {
	fake := &exportFake{final: succeededOperation()}
	code, _, stderr := runAuditExportTest(t, fake)
	if code != 2 {
		t.Fatalf("exit = %d, want 2; stderr = %s", code, stderr)
	}
	if !strings.Contains(stderr, "workspace is required") || !strings.Contains(stderr, "prod") {
		t.Fatalf("stderr = %q", stderr)
	}
	if fake.exportCalls != 0 {
		t.Fatal("export started without a workspace")
	}
}

func TestAuditExportRejectsBadFlagsBeforeCallingTheAPI(t *testing.T) {
	cases := [][]string{
		{"--workspace", "prod", "--out", "x.csv"},
		{"--workspace", "prod", "--format", "xml"},
		{"--workspace", "prod", "--from", "last week"},
		{"--workspace", "prod", "extra"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			fake := &exportFake{final: succeededOperation()}
			code, _, stderr := runAuditExportTest(t, fake, args...)
			if code != 2 {
				t.Fatalf("exit = %d, want 2; stderr = %s", code, stderr)
			}
			if fake.exportCalls != 0 {
				t.Fatal("export started")
			}
		})
	}
}

func TestAuditExportOutRefusesExistingFile(t *testing.T) {
	out := filepath.Join(t.TempDir(), "audit.csv")
	if err := os.WriteFile(out, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := &exportFake{final: succeededOperation()}
	code, _, stderr := runAuditExportTest(t, fake, "--workspace", "prod", "--wait", "--out", out)
	if code != 2 || !strings.Contains(stderr, "already exists") {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
	if fake.exportCalls != 0 {
		t.Fatal("export started")
	}
}
