package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// The --wait loop starts at auditExportPollInterval, doubles up to ten times
// that, and gives up after auditExportTimeout, as the console does. Tests
// shorten both.
var (
	auditExportPollInterval = time.Second
	auditExportTimeout      = 10 * time.Minute
)

// auditOperation is the AIP-151 long-running operation the export returns.
type auditOperation struct {
	Name   string `json:"name"`
	Done   bool   `json:"done"`
	State  string `json:"state"`
	Result *struct {
		DownloadURL string `json:"download_url"`
		ExpiresAt   string `json:"expires_at"`
		RecordCount int    `json:"record_count"`
		// RecordsLeftOut is how many records are not in the file, because a
		// single record was too large. The server omits it when it is 0.
		RecordsLeftOut int `json:"records_left_out"`
	} `json:"result"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type auditExportRequest struct {
	Format string `json:"format"`
	Start  string `json:"start,omitempty"`
	End    string `json:"end,omitempty"`
}

// runAuditExportCommand starts an export of one workspace's audit records
// (POST .../workspaces/{ws}/audit-records:export, an AIP-151 operation). With
// --wait it polls GET .../operations/{id} until the operation is done, and
// with --out it then downloads the file from the presigned URL.
// usageAuditExport is the kei help entry for kei audit export.
var usageAuditExport = registerUsage(usageAreaAudit, 20, "kei audit export --workspace WORKSPACE [--format json|csv] [--from TIME] [--to TIME] [--wait [--out FILE]] [--json]", "export audit records as JSON or CSV")

func runAuditExportCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("audit", "export", "Export a workspace's audit records", stdout, stderr)
	workspace := workspaceFlag(lc.fs)
	format := lc.fs.String("format", "json", "file format: json (NDJSON) or csv")
	from := lc.fs.String("from", "", "only records at or after this RFC 3339 time")
	to := lc.fs.String("to", "", "only records at or before this RFC 3339 time")
	wait := lc.fs.Bool("wait", false, "wait for the export to finish (up to 10 minutes)")
	out := lc.fs.String("out", "", "with --wait, download the export to this new file")
	asJSON := jsonFlag(lc.fs)
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "audit export takes no positional arguments")
		return 2
	}
	if *format != "json" && *format != "csv" {
		fmt.Fprintf(stderr, "audit export: --format must be json or csv, not %q\n", *format)
		return 2
	}
	if err := validateAuditTimeRange(*from, *to); err != nil {
		fmt.Fprintf(stderr, "audit export: %v\n", err)
		return 2
	}
	if *out != "" && !*wait {
		fmt.Fprintln(stderr, "audit export: --out needs --wait, because the file exists only once the export is done")
		return 2
	}
	if *out != "" {
		if _, err := os.Stat(*out); err == nil {
			fmt.Fprintf(stderr, "audit export: %s already exists; choose a new file\n", *out)
			return 2
		}
	}

	session, ok := openAPISession("audit export", stderr, client, store)
	if !ok {
		return 1
	}
	workspaceID, err := resolveAuditWorkspace(session, *workspace, false)
	if err != nil {
		fmt.Fprintf(stderr, "audit export: %v\n", err)
		return 2
	}
	base := "/api/v1/organizations/" + url.PathEscape(session.orgID) + "/workspaces/" + url.PathEscape(workspaceID)

	body, err := json.Marshal(auditExportRequest{Format: *format, Start: *from, End: *to})
	if err != nil {
		fmt.Fprintf(stderr, "audit export: %v\n", err)
		return 1
	}
	payload, ok := auditRequest(session, "audit export", http.MethodPost, base+"/audit-records:export", nil, bytes.NewReader(body), stderr)
	if !ok {
		return 1
	}
	op, err := decodeAuditOperation(payload)
	if err != nil {
		fmt.Fprintf(stderr, "audit export: %v\n", err)
		return 1
	}

	if *wait && !op.Done {
		payload, op, ok = waitForAuditOperation(session, base, op, stderr)
		if !ok {
			return 1
		}
	}

	if op.Done && op.Error != nil {
		message := op.Error.Message
		if message == "" {
			message = "the export failed"
		}
		safeFprintf(stderr, "audit export: %s failed: %s\n", op.Name, message)
		return 1
	}
	if op.Done && (op.Result == nil || op.Result.DownloadURL == "") {
		safeFprintf(stderr, "audit export: %s finished without a download URL\n", op.Name)
		return 1
	}
	if op.Done && *out != "" {
		if err := downloadAuditExport(op.Result.DownloadURL, *out); err != nil {
			fmt.Fprintf(stderr, "audit export: download: %v\n", err)
			return 1
		}
	}

	if op.Done {
		warnAuditRecordsLeftOut(stderr, op.Result.RecordsLeftOut)
	}

	if *asJSON {
		return writeIndentedJSON(stdout, stderr, "audit export", payload)
	}
	switch {
	case !op.Done:
		safeFprintf(stdout, "Export started: %s (%s)\n", op.Name, strings.ToLower(dashIfEmpty(op.State)))
		fmt.Fprintln(stdout, "Run kei audit export again with --wait to wait for the file and --out FILE to save it.")
	case *out != "":
		safeFprintf(stdout, "Exported %d records to %s\n", op.Result.RecordCount, *out)
	default:
		safeFprintf(stdout, "Exported %d records.\n", op.Result.RecordCount)
		safeFprintf(stdout, "Download URL (expires %s):\n%s\n", dashIfEmpty(op.Result.ExpiresAt), op.Result.DownloadURL)
	}
	return 0
}

// warnAuditRecordsLeftOut says that the exported file is not complete.
func warnAuditRecordsLeftOut(stderr io.Writer, n int) {
	switch {
	case n == 1:
		fmt.Fprintln(stderr, "warning: 1 record was too large for this export and was left out")
	case n > 1:
		fmt.Fprintf(stderr, "warning: %d records were too large for this export and were left out\n", n)
	}
}

func decodeAuditOperation(payload []byte) (auditOperation, error) {
	var op auditOperation
	if err := json.Unmarshal(payload, &op); err != nil {
		return op, fmt.Errorf("decode operation: %w", err)
	}
	if auditOperationID(op.Name) == "" {
		return op, errors.New("the server did not return an operation name")
	}
	return op, nil
}

// auditOperationID is the last segment of an operation name
// ("operations/{id}").
func auditOperationID(name string) string {
	id, ok := strings.CutPrefix(name, "operations/")
	if !ok || id == "" || strings.Contains(id, "/") {
		return ""
	}
	return id
}

// waitForAuditOperation polls the operation until it is done or the timeout
// passes. It returns the last response body and its decoded operation.
func waitForAuditOperation(session *apiSession, base string, op auditOperation, stderr io.Writer) ([]byte, auditOperation, bool) {
	path := base + "/operations/" + url.PathEscape(auditOperationID(op.Name))
	deadline := time.Now().Add(auditExportTimeout)
	delay := auditExportPollInterval
	for {
		if time.Now().After(deadline) {
			safeFprintf(stderr, "audit export: timed out after %s waiting for %s; it may still finish on the server\n", auditExportTimeout, op.Name)
			return nil, op, false
		}
		time.Sleep(min(delay, time.Until(deadline)))
		delay = min(delay*2, 10*auditExportPollInterval)
		payload, ok := auditRequest(session, "audit export", http.MethodGet, path, nil, nil, stderr)
		if !ok {
			return nil, op, false
		}
		next, err := decodeAuditOperation(payload)
		if err != nil {
			fmt.Fprintf(stderr, "audit export: %v\n", err)
			return nil, op, false
		}
		if next.Done {
			return payload, next, true
		}
		op = next
	}
}

// downloadAuditExport saves the presigned export to a new file readable only
// by the owner. The URL carries its own signature, so no Kei credential is
// sent to the storage host.
func downloadAuditExport(downloadURL, path string) error {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, downloadURL, nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("storage answered HTTP %d", resp.StatusCode)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, resp.Body); err != nil {
		file.Close()
		_ = os.Remove(path)
		return err
	}
	return file.Close()
}
