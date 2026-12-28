package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

// transcriptSettings and transcriptOperation are deliberately small wire types.
// They keep the CLI independent of catalog implementation details while matching
// the ADR-055 settings singleton and AIP-151 operation resources.
type transcriptSettings struct {
	State            string `json:"state"`
	CaptureEpoch     uint64 `json:"capture_epoch"`
	TermsVersion     string `json:"terms_version,omitempty"`
	EnabledBy        string `json:"enabled_by,omitempty"`
	EnabledAt        string `json:"enabled_at,omitempty"`
	PurgeOperationID string `json:"purge_operation_id,omitempty"`
	KeiKeyEnabled    bool   `json:"kei_key_enabled"`
}

type transcriptOperation struct {
	ID       string          `json:"id,omitempty"`
	Name     string          `json:"name,omitempty"`
	State    string          `json:"state,omitempty"`
	Done     bool            `json:"done,omitempty"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
	Response json.RawMessage `json:"response,omitempty"`
	Result   json.RawMessage `json:"result,omitempty"`
	Error    json.RawMessage `json:"error,omitempty"`
}

type transcriptAPI struct{ session *apiSession }

func (a transcriptAPI) workspacePath(workspaceID string) string {
	return "/api/v1/organizations/" + url.PathEscape(a.session.orgID) + "/workspaces/" + url.PathEscape(workspaceID)
}

func (a transcriptAPI) settings(workspaceID string) (transcriptSettings, []byte, error) {
	var settings transcriptSettings
	_, payload, err := a.session.do(http.MethodGet, a.workspacePath(workspaceID)+"/transcript-settings", nil, nil)
	if err != nil {
		return settings, nil, err
	}
	if err := json.Unmarshal(payload, &settings); err != nil {
		return settings, nil, fmt.Errorf("decode transcript settings: %w", err)
	}
	return settings, payload, nil
}

func (a transcriptAPI) updateSettings(workspaceID string, body map[string]any, mask string) (transcriptSettings, []byte, error) {
	var settings transcriptSettings
	query := url.Values{"update_mask": []string{mask}}
	_, payload, err := a.session.do(http.MethodPatch, a.workspacePath(workspaceID)+"/transcript-settings", query, body)
	if err != nil {
		return settings, nil, err
	}
	if err := json.Unmarshal(payload, &settings); err != nil {
		return settings, nil, fmt.Errorf("decode transcript settings: %w", err)
	}
	return settings, payload, nil
}

func (a transcriptAPI) get(path string, out any) ([]byte, error) {
	_, payload, err := a.session.do(http.MethodGet, path, nil, nil)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(payload, out); err != nil {
		return nil, fmt.Errorf("decode transcript response: %w", err)
	}
	return payload, nil
}

func (a transcriptAPI) purge(scope, workspaceID, sessionID, requestID string) (transcriptOperation, []byte, error) {
	path := "/api/v1/organizations/" + url.PathEscape(a.session.orgID)
	switch scope {
	case "organization":
		path += "/transcripts:purge"
	case "workspace":
		path += "/workspaces/" + url.PathEscape(workspaceID) + "/transcripts:purge"
	case "session":
		path += "/workspaces/" + url.PathEscape(workspaceID) + "/sessions/" + url.PathEscape(sessionID) + "/transcript:purge"
	default:
		return transcriptOperation{}, nil, fmt.Errorf("unsupported purge scope %q", scope)
	}
	var operation transcriptOperation
	_, payload, err := a.session.do(http.MethodPost, path, nil, map[string]string{"request_id": requestID})
	if err != nil {
		return operation, nil, err
	}
	if err := json.Unmarshal(payload, &operation); err != nil {
		return operation, nil, fmt.Errorf("decode purge operation: %w", err)
	}
	return operation, payload, nil
}

func (a transcriptAPI) operation(operationID, workspaceID string, organizationScope bool) (transcriptOperation, []byte, error) {
	path := "/api/v1/organizations/" + url.PathEscape(a.session.orgID)
	if !organizationScope {
		path += "/workspaces/" + url.PathEscape(workspaceID)
	}
	path += "/operations/" + url.PathEscape(operationID)
	var operation transcriptOperation
	_, payload, err := a.session.do(http.MethodGet, path, nil, nil)
	if err != nil {
		return operation, nil, err
	}
	if err := json.Unmarshal(payload, &operation); err != nil {
		return operation, nil, fmt.Errorf("decode transcript operation: %w", err)
	}
	return operation, payload, nil
}

var transcriptsGroup = commandGroup{
	name: "transcripts",
	commands: []groupCommand{
		{name: "status", summary: "Show transcript capture state for a workspace"},
		{name: "enable", summary: "Enable transcript capture for a workspace"},
		{name: "disable", summary: "Disable capture without deleting existing transcripts"},
		{name: "purge", summary: "Start an asynchronous, irreversible transcript purge"},
		{name: "operation", summary: "Read transcript purge or export operation status"},
	},
}

var transcriptsPurgeGroup = commandGroup{
	name: "transcripts purge",
	commands: []groupCommand{
		{name: "organization", summary: "Purge every transcript in the organization (owner required)"},
		{name: "workspace", summary: "Purge every transcript in a workspace"},
		{name: "session", summary: "Purge one session transcript"},
	},
}

var transcriptsOperationGroup = commandGroup{
	name:     "transcripts operation",
	commands: []groupCommand{{name: "get", summary: "Read operation status"}},
}

var usageTranscripts = []usageEntry{
	registerUsage(usageAreaAudit, 60, "kei transcripts status --workspace ID [--json]", "show capture state"),
	registerUsage(usageAreaAudit, 61, "kei transcripts enable|disable --workspace ID --confirm-workspace NAME [--terms-version VERSION] [--no-kei-key --confirm-key-disclosure TEXT] [--yes]", "manage capture; disabling retains stored history"),
	registerUsage(usageAreaAudit, 62, "kei transcripts purge organization|workspace|session [ID] --request-id UUID --confirm-scope TEXT [--workspace ID] [--yes]", "start a typed, idempotent purge"),
	registerUsage(usageAreaAudit, 63, "kei transcripts operation get ID (--workspace ID|--organization) [--json]", "read purge or export status"),
}

func runTranscriptsCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := transcriptsGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "status":
		return runTranscriptsStatus(rest, stdout, stderr, client, store)
	case "enable":
		return runTranscriptsSettings(rest, stdout, stderr, stdin, client, store, true)
	case "disable":
		return runTranscriptsSettings(rest, stdout, stderr, stdin, client, store, false)
	case "purge":
		return runTranscriptsPurge(rest, stdout, stderr, stdin, client, store)
	case "operation":
		return runTranscriptsOperation(rest, stdout, stderr, client, store)
	default:
		panic("unexpected transcripts command: " + sub)
	}
}

func openTranscriptAPI(command string, stderr io.Writer, client *http.Client, store credentialStore) (transcriptAPI, bool) {
	session, ok := openAPISession(command, stderr, client, store)
	if !ok {
		return transcriptAPI{}, false
	}
	return transcriptAPI{session: session}, true
}

func runTranscriptsStatus(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	const command = "transcripts status"
	lc := newCommandFlags("transcripts", "status", "Show transcript capture state for a workspace", stdout, stderr)
	workspace := lc.fs.String("workspace", "", "workspace ID")
	jsonOutput := jsonFlag(lc.fs)
	if rc, ok := parseOrgLeaf(lc, args); !ok {
		return rc
	}
	if !isUUID(*workspace) {
		fmt.Fprintln(stderr, "transcripts status requires --workspace with a UUID")
		return 2
	}
	api, ok := openTranscriptAPI(command, stderr, client, store)
	if !ok {
		return 1
	}
	settings, payload, err := api.settings(*workspace)
	if err != nil {
		return transcriptFailed(command, err, stderr)
	}
	if *jsonOutput {
		return writeIndentedJSON(stdout, stderr, command, payload)
	}
	fmt.Fprintf(stdout, "Workspace: %s\nTranscript capture: %s\nCapture epoch: %d\n", terminalSafe(*workspace), terminalSafe(settings.State), settings.CaptureEpoch)
	if settings.PurgeOperationID != "" {
		fmt.Fprintf(stdout, "Purge operation: %s\n", terminalSafe(settings.PurgeOperationID))
	}
	return 0
}

var managedTranscriptKeyPollInterval = 5 * time.Second

func waitForManagedTranscriptKey(api transcriptAPI) (bool, error) {
	deadline := time.Now().Add(5 * time.Minute)
	for {
		var keys auditKeyListResponse
		if _, err := api.get("/api/v1/organizations/"+url.PathEscape(api.session.orgID)+"/audit-encryption-keys?purpose=transcript", &keys); err != nil {
			return false, err
		}
		for _, key := range keys.Keys {
			if key.Kind == "kei_managed" && strings.EqualFold(key.State, "active") {
				return true, nil
			}
		}
		if time.Now().After(deadline) {
			return false, nil
		}
		time.Sleep(managedTranscriptKeyPollInterval)
	}
}

func runTranscriptsSettings(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore, enable bool) int {
	verb := "disable"
	if enable {
		verb = "enable"
	}
	command := "transcripts " + verb
	lc := newCommandFlags("transcripts", verb, "Manage transcript capture for a workspace", stdout, stderr)
	workspace := lc.fs.String("workspace", "", "workspace ID")
	termsVersion := lc.fs.String("terms-version", "", "accepted transcript capture notice version (required when enabling)")
	confirmName := lc.fs.String("confirm-workspace", "", "type the exact workspace name to confirm (required)")
	noKeiKey := lc.fs.Bool("no-kei-key", false, "exclude Kei-managed keys (requires an active customer key and typed disclosure)")
	keyDisclosure := lc.fs.String("confirm-key-disclosure", "", "type the exact customer-key disclosure when --no-kei-key is set")
	yes := yesFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	if rc, ok := parseOrgLeaf(lc, args); !ok {
		return rc
	}
	if !isUUID(*workspace) {
		fmt.Fprintf(stderr, "%s requires --workspace with a UUID\n", command)
		return 2
	}
	if enable && strings.TrimSpace(*termsVersion) == "" {
		fmt.Fprintln(stderr, "transcripts enable requires --terms-version for the capture notice")
		return 2
	}
	api, ok := openTranscriptAPI(command, stderr, client, store)
	if !ok {
		return 1
	}
	settings, _, err := api.settings(*workspace)
	if err != nil {
		return transcriptFailed(command, err, stderr)
	}
	var workspaces []workspaceInfo
	if _, err := api.get("/api/v1/organizations/"+url.PathEscape(api.session.orgID)+"/workspaces", &workspaces); err != nil {
		return transcriptFailed(command, err, stderr)
	}
	workspaceName := ""
	for _, item := range workspaces {
		if item.ID == *workspace {
			workspaceName = item.Name
			break
		}
	}
	if workspaceName == "" {
		fmt.Fprintln(stderr, "workspace is not visible to this account")
		return 1
	}
	if strings.TrimSpace(*confirmName) != workspaceName {
		fmt.Fprintf(stderr, "confirmation mismatch: pass --confirm-workspace %q exactly\n", terminalSafe(workspaceName))
		return 2
	}
	if enable {
		if *noKeiKey && strings.TrimSpace(*keyDisclosure) != "If you lose your keys, Kei cannot recover these transcripts." {
			fmt.Fprintln(stderr, "--no-kei-key requires --confirm-key-disclosure to match the exact customer-key recovery disclosure")
			return 2
		}
		if strings.EqualFold(settings.State, "purging") {
			fmt.Fprintln(stderr, "cannot enable transcript capture while a purge is in progress")
			return 1
		}
		enabled, err := (featureFlagClient{session: api.session}).enabled("transcript_capture")
		if err != nil {
			return transcriptFailed(command, err, stderr)
		}
		if !enabled {
			fmt.Fprintln(stderr, "transcript capture is unavailable: feature flag is off or missing")
			return 1
		}
		entitlement := struct {
			TranscriptCapture bool `json:"transcript_capture"`
			RetentionDays     int  `json:"retention_days"`
		}{}
		if _, err := api.get("/api/v1/organizations/"+url.PathEscape(api.session.orgID)+"/transcript-entitlement-projection", &entitlement); err != nil {
			return transcriptFailed(command, err, stderr)
		}
		if !entitlement.TranscriptCapture || entitlement.RetentionDays <= 0 {
			fmt.Fprintln(stderr, "transcript capture requires an active paid entitlement and positive retention")
			return 1
		}
		if *noKeiKey {
			const disclosure = "If you lose your keys, Kei cannot recover these transcripts."
			if strings.TrimSpace(*keyDisclosure) != disclosure {
				fmt.Fprintf(stderr, "--no-kei-key requires --confirm-key-disclosure %q\n", disclosure)
				return 2
			}
			var keys auditKeyListResponse
			if _, err := api.get("/api/v1/organizations/"+url.PathEscape(api.session.orgID)+"/audit-encryption-keys?purpose=transcript", &keys); err != nil {
				return transcriptFailed(command, err, stderr)
			}
			customer := false
			for _, key := range keys.Keys {
				if key.Kind == "customer" && strings.EqualFold(key.State, "active") {
					customer = true
					break
				}
			}
			if !customer {
				fmt.Fprintln(stderr, "cannot exclude the Kei-managed key without an active customer transcript key")
				return 1
			}
		} else {
			managed, err := waitForManagedTranscriptKey(api)
			if err != nil {
				return transcriptFailed(command, err, stderr)
			}
			if !managed {
				fmt.Fprintln(stderr, "timed out waiting for the active Kei-managed transcript recipient key; capture was not enabled")
				return 1
			}
		}
		fmt.Fprintf(stderr, "Transcript capture: paid add-on\nRetention: %d days\nPrice: unavailable (no supported CLI price/config source is defined)\n", entitlement.RetentionDays)
		fmt.Fprintln(stderr, "Conversations in this workspace are recorded and encrypted for your organization's administrators. Source records may include messages, tool calls and results, code, and file or external-data excerpts. Known credential patterns are redacted, but redaction may miss secrets or personal, customer, confidential, or proprietary data.")
	} else {
		fmt.Fprintln(stderr, "Disabling capture stops future capture and rejects queued work from the prior capture epoch. It does not delete stored transcripts; existing history remains exportable until retention expiry or an explicit purge.")
	}
	if !confirmWrite(stdin, stderr, *yes, fmt.Sprintf("Set transcript capture to %t for workspace %s?", enable, terminalSafe(workspaceName))) {
		return 2
	}
	body := map[string]any{"state": "disabled"}
	mask := "state"
	if enable {
		body["state"] = "enabled"
		body["terms_version"] = strings.TrimSpace(*termsVersion)
		mask = "state,terms_version"
		if *noKeiKey {
			body["kei_key_enabled"] = false
			mask += ",kei_key_enabled"
		}
	}
	settings, payload, err := api.updateSettings(*workspace, body, mask)
	if err != nil {
		return transcriptFailed(command, err, stderr)
	}
	if *jsonOutput {
		return writeIndentedJSON(stdout, stderr, command, payload)
	}
	fmt.Fprintf(stdout, "Transcript capture is %s for workspace %s (epoch %d).\n", terminalSafe(settings.State), terminalSafe(workspaceName), settings.CaptureEpoch)
	if !enable {
		fmt.Fprintln(stdout, "Stored transcripts were not deleted.")
	}
	return 0
}

func runTranscriptsPurge(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	scope, rest, code, handled := transcriptsPurgeGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	return runTranscriptsPurgeScope(scope, rest, stdout, stderr, stdin, client, store)
}

func runTranscriptsPurgeScope(scope string, args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	command := "transcripts purge " + scope
	usageArg := "WORKSPACE_ID"
	if scope == "session" {
		usageArg = "SESSION_ID"
	}
	lc := newCommandFlags("transcripts purge", scope, "Start an asynchronous transcript purge", stdout, stderr).WithArgs(usageArg)
	workspace := lc.fs.String("workspace", "", "workspace ID (required for session purge)")
	requestID := lc.fs.String("request-id", "", "UUID idempotency key; reuse it to retry the same purge")
	confirmScope := lc.fs.String("confirm-scope", "", "type the exact scope phrase shown before confirmation")
	yes := yesFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
			lc.printUsage(stdout)
			return 0
		}
	}
	var positionals []string
	if scope == "organization" {
		if rc, ok := parseOrgLeaf(lc, args); !ok {
			return rc
		}
	} else {
		var err error
		positionals, err = parsePositionals(lc.fs, args, 1)
		if err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", command, err)
			return 2
		}
	}
	if scope != "organization" && len(positionals) != 1 {
		fmt.Fprintf(stderr, "%s requires one scope identifier\n", command)
		return 2
	}
	if scope == "session" && !isUUID(*workspace) {
		fmt.Fprintln(stderr, "session purge requires --workspace with a UUID")
		return 2
	}
	if scope == "workspace" && !isUUID(positionals[0]) {
		fmt.Fprintln(stderr, "workspace purge requires a workspace UUID")
		return 2
	}
	if scope == "session" && !isUUID(positionals[0]) {
		fmt.Fprintln(stderr, "session purge requires a session UUID")
		return 2
	}
	id := strings.TrimSpace(*requestID)
	if id == "" {
		id = uuid.NewString()
	} else if _, err := uuid.Parse(id); err != nil {
		fmt.Fprintln(stderr, "--request-id must be a UUID")
		return 2
	}
	api, ok := openTranscriptAPI(command, stderr, client, store)
	if !ok {
		return 1
	}
	var target, expected string
	switch scope {
	case "organization":
		target, expected = api.session.orgID, "organization "+api.session.orgID
	case "workspace":
		target = positionals[0]
		expected = "workspace " + target
	case "session":
		target = positionals[0]
		expected = "session " + target
	}
	fmt.Fprintln(stderr, "Purge is irreversible. It fences capture, cancels incomplete exports, deletes server-side transcript and export artifacts, and verifies cleanup. It cannot recall ciphertext already downloaded by a customer. Presigned URLs are valid for at most five minutes and no new URLs are issued after the fence.")
	fmt.Fprintf(stderr, "Type %q exactly to confirm the purge scope.\n", expected)
	if strings.TrimSpace(*confirmScope) != expected {
		if strings.TrimSpace(*confirmScope) != "" || !isTerminalReader(stdin) {
			fmt.Fprintln(stderr, "purge not confirmed: --confirm-scope must exactly match the requested scope")
			return 2
		}
		fmt.Fprint(stderr, "Scope: ")
		response, _ := readLine(stdin)
		if strings.TrimSpace(response) != expected {
			fmt.Fprintln(stderr, "purge not confirmed: typed scope did not match")
			return 2
		}
	}
	if !*yes && !confirmWrite(stdin, stderr, false, "Proceed with this permanent purge? The operation is asynchronous.") {
		return 2
	}
	// Surface the ID before sending so an operator can retry an uncertain
	// response with the same AIP-155 idempotency key.
	fmt.Fprintf(stderr, "Purge request ID: %s\n", id)
	workspaceID, sessionID := "", ""
	if scope == "workspace" {
		workspaceID = target
	}
	if scope == "session" {
		workspaceID, sessionID = *workspace, target
	}
	operation, payload, err := api.purge(scope, workspaceID, sessionID, id)
	if err != nil {
		return transcriptFailed(command, err, stderr)
	}
	if *jsonOutput {
		return writeIndentedJSON(stdout, stderr, command, payload)
	}
	fmt.Fprintf(stdout, "Purge operation %s created for %s scope %s (request_id %s); status is %s.\n", terminalSafe(operationID(operation)), scope, terminalSafe(target), id, terminalSafe(operationState(operation)))
	return 0
}

func runTranscriptsOperation(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := transcriptsOperationGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	if sub != "get" {
		panic("unexpected transcripts operation command: " + sub)
	}
	const command = "transcripts operation get"
	lc := newCommandFlags("transcripts operation", "get", "Read transcript operation status", stdout, stderr)
	workspace := lc.fs.String("workspace", "", "workspace ID for workspace-scoped operation")
	organization := lc.fs.Bool("organization", false, "operation is organization-scoped")
	jsonOutput := jsonFlag(lc.fs)
	for _, arg := range rest {
		if arg == "-h" || arg == "--help" {
			lc.WithArgs("OPERATION_ID").printUsage(stdout)
			return 0
		}
	}
	positionals, err := parsePositionals(lc.fs, rest, 1)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", command, err)
		return 2
	}
	if *organization == (*workspace != "") {
		fmt.Fprintln(stderr, "give exactly one of --organization or --workspace")
		return 2
	}
	if *workspace != "" && !isUUID(*workspace) {
		fmt.Fprintln(stderr, "--workspace must be a UUID")
		return 2
	}
	if !isUUID(positionals[0]) {
		fmt.Fprintln(stderr, "operation ID must be a UUID")
		return 2
	}
	api, ok := openTranscriptAPI(command, stderr, client, store)
	if !ok {
		return 1
	}
	operation, payload, err := api.operation(positionals[0], *workspace, *organization)
	if err != nil {
		return transcriptFailed(command, err, stderr)
	}
	if *jsonOutput {
		return writeIndentedJSON(stdout, stderr, command, payload)
	}
	fmt.Fprintf(stdout, "Operation: %s\nState: %s\nDone: %t\n", terminalSafe(operationID(operation)), terminalSafe(operationState(operation)), operation.Done || strings.EqualFold(operation.State, "succeeded") || strings.EqualFold(operation.State, "failed"))
	if len(operation.Metadata) > 0 {
		fmt.Fprintf(stdout, "Metadata: %s\n", terminalSafe(string(operation.Metadata)))
	}
	if len(operation.Error) > 0 && string(operation.Error) != "null" {
		fmt.Fprintf(stdout, "Error: %s\n", terminalSafe(string(operation.Error)))
	}
	return 0
}

func operationID(operation transcriptOperation) string {
	if operation.ID != "" {
		return operation.ID
	}
	return operation.Name
}

func operationState(operation transcriptOperation) string {
	if operation.State != "" {
		return operation.State
	}
	if operation.Done {
		return "done"
	}
	return "pending"
}

func transcriptFailed(command string, err error, stderr io.Writer) int {
	message := terminalSafe(err.Error())
	if strings.Contains(message, "(HTTP 403)") {
		message += "; verify transcripts permissions (organization-wide purge additionally requires an organization owner)"
	}
	fmt.Fprintf(stderr, "%s: %s\n", command, message)
	return 1
}
