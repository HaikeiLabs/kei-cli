package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/HaikeiLabs/kei-cli/internal/harness"
	policybundle "github.com/HaikeiLabs/kei-connector-contracts/bundle"
	"github.com/google/uuid"
)

type harnessResource struct {
	InstallationID string `json:"installation_id"`
	AgentID        string `json:"agent_id"`
	Kind           string `json:"kind"`
	AgentName      string `json:"agent_name"`
	LastSyncedAt   string `json:"last_synced_at,omitempty"`
}

var harnessGroup = commandGroup{
	name: "harness",
	commands: []groupCommand{
		{name: "add", summary: "Add a custom (SDK) harness"},
		{name: "list", summary: "List harnesses for a runtime installation"},
		{name: "remove", summary: "Remove a harness"},
		{name: "sync", summary: "Sync desktop harnesses to the runtime"},
	},
}

// usageHarness is the kei help entry for kei harness.
var usageHarness = registerUsage(usageAreaLogin, 60, "kei harness add|list|remove|sync [--installation ID] [--harness kind] [--dry-run | --check [--json]] [--install-skills]", "connect a coding harness and sync its skills")

func runHarnessCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := harnessGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "add":
		return runHarnessAdd(rest, stdout, stderr, client, store, harness.Default)
	case "list":
		return runHarnessList(rest, stdout, stderr, client, store)
	case "remove":
		return runHarnessRemove(rest, stdout, stderr, client, store, harness.Default)
	case "sync":
		return runHarnessSync(rest, stdout, stderr, client, store, harness.Default)
	default:
		panic("unexpected subcommand: " + sub)
	}
}

func harnessCollectionPath(installation string) string {
	return "/api/v1/runtime-installations/" + installation + "/harnesses"
}

func harnessSession(store credentialStore, stderr io.Writer) (string, string, bool) {
	baseURL, token, ok := loadCLIWebTokenAndBaseURL(store, stderr)
	return baseURL, token, ok
}

func harnessRequest(ctx context.Context, client *http.Client, baseURL, token, method, path string, body any) ([]byte, int, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, reader)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	payload, err := readResponse(resp.Body, 4<<20)
	return payload, resp.StatusCode, err
}

func runHarnessAdd(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore, registry *harness.Registry) int {
	lc := newCommandFlags("harness", "add", "Register a custom (SDK) harness on a runtime installation. Desktop harnesses (Claude Code, Codex, OpenCode, Cursor) are sessions of the installation and are configured by 'kei harness sync'; they do not need 'kei harness add'.", stdout, stderr)
	installation := lc.fs.String("installation", "", "runtime installation ID")
	kind := lc.fs.String("kind", "", harness.JoinOr(registry.Kinds()))
	agentID := lc.fs.String("agent", "", "assigned agent ID")
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if *kind == (harness.OpenWebUI{}).Kind() {
		fmt.Fprintln(stderr, "harness add: Open WebUI configures itself on deploy; use kei harness list/sync --harness openwebui")
		return 2
	}
	if _, ok := registry.Get(*kind); !ok {
		fmt.Fprintf(stderr, "harness add requires --kind %s\n", strings.Join(registry.Kinds(), "|"))
		return 2
	}
	if *installation == "" {
		resolved, err := defaultInstallationID(client, stderr)
		if err != nil {
			fmt.Fprintf(stderr, "harness add: %v; specify --installation\n", err)
			return 1
		}
		installation = &resolved
	}
	if !isUUID(*installation) {
		fmt.Fprintln(stderr, "harness add: --installation must be a UUID")
		return 2
	}
	baseURL, token, ok := harnessSession(store, stderr)
	if !ok {
		return 1
	}
	if *agentID == "" {
		resolved, err := defaultAgentID(client, baseURL, token, *installation)
		if err != nil {
			fmt.Fprintf(stderr, "harness add: %v; specify --agent\n", err)
			return 1
		}
		agentID = &resolved
	}
	if !isUUID(*agentID) {
		fmt.Fprintln(stderr, "harness add: --agent must be a UUID")
		return 2
	}
	body := struct {
		Kind    string `json:"kind"`
		AgentID string `json:"agent_id"`
	}{*kind, *agentID}
	payload, status, err := harnessRequest(context.Background(), client, baseURL, token, http.MethodPost, harnessCollectionPath(*installation), body)
	if err != nil || status < 200 || status > 299 {
		msg := harnessResponseError(payload, status, err)
		fmt.Fprintf(stderr, "harness add: %s\n", msg)
		if status == http.StatusConflict && (strings.Contains(msg, "already_exists") || strings.Contains(msg, "agent_harness_exists")) {
			fmt.Fprintln(stderr, "Hint: Claude Code, Codex and OpenCode don't need kei harness add; run kei harness sync. For another custom (SDK) harness, pass --agent with a different agent assigned to this installation.")
		} else if status >= 400 && status < 500 && (strings.Contains(msg, "agent") || strings.Contains(msg, "assign")) {
			fmt.Fprintln(stderr, "Hint: ensure the agent is assigned to the installation: kei bot agents add")
		}
		return 1
	}
	var result harnessResource
	if err := json.Unmarshal(payload, &result); err != nil {
		fmt.Fprintf(stderr, "harness add: decode response: %v\n", err)
		return 1
	}
	safeFprintf(stdout, "Added %s harness (%s) for agent %s.\n", result.Kind, result.AgentName, result.AgentID)
	return 0
}

// defaultInstallationID resolves the runtime installation ID from the local
// runtime config by verifying the runtime token against the control plane.
func defaultInstallationID(client *http.Client, stderr io.Writer) (string, error) {
	configPath, err := defaultConfigPath()
	if err != nil {
		return "", err
	}
	config, err := loadRuntimeConfig(configPath)
	if err != nil {
		return "", err
	}
	if err := config.validate(); err != nil {
		return "", err
	}
	identity, err := verifyRuntimeToken(context.Background(), client, config.ControlPlaneURL, config.RuntimeToken)
	if err != nil {
		return "", err
	}
	return identity.ID, nil
}

// defaultAgentID resolves the default agent for a runtime installation via
// the organization-scoped agents list endpoint.
func defaultAgentID(client *http.Client, baseURL, token, installationID string) (string, error) {
	orgID, err := organizationIDFromCLIToken(token)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/api/v1/organizations/"+url.PathEscape(orgID)+"/runtime-installations/"+url.PathEscape(installationID)+"/agents", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	statusCode, body, err := doRequest(client, req)
	if err != nil {
		return "", err
	}
	if statusCode != http.StatusOK {
		return "", fmt.Errorf("list agents returned HTTP %d", statusCode)
	}
	var agents []runtimeInstallationAgent
	if err := json.Unmarshal(body, &agents); err != nil {
		var wrapper struct {
			Agents []runtimeInstallationAgent `json:"agents"`
		}
		if err2 := json.Unmarshal(body, &wrapper); err2 != nil || len(wrapper.Agents) == 0 {
			return "", fmt.Errorf("could not parse agents list")
		}
		agents = wrapper.Agents
	}
	for _, a := range agents {
		if a.IsDefault {
			return a.AgentID, nil
		}
	}
	return "", fmt.Errorf("no default agent found for installation %s; set one with 'kei bot agents add --default'", installationID)
}

func runHarnessList(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("harness", "list", "List harnesses", stdout, stderr)
	installation := lc.fs.String("installation", "", "runtime installation ID (omit to resolve current installation; falls back to Open WebUI only)")
	jsonOutput := lc.fs.Bool("json", false, "output JSON")
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if *installation != "" && !isUUID(*installation) {
		fmt.Fprintln(stderr, "harness list: --installation must be a UUID")
		return 2
	}
	baseURL, token, ok := harnessSession(store, stderr)
	if !ok {
		return 1
	}
	// HAI-810: resolve the current installation when --installation is omitted.
	if *installation == "" {
		id, err := defaultInstallationID(client, stderr)
		if err == nil {
			*installation = id
		}
		// If defaultInstallationID fails (no runtime config yet), fall
		// through to the original behaviour (Open WebUI only).
	}
	harnesses, ok := listInstallationHarnesses(client, baseURL, token, *installation, stderr)
	if !ok {
		return 1
	}
	// HAI-810: ensure JSON output shows [] not null when no harnesses exist.
	if harnesses == nil {
		harnesses = []harnessResource{}
	}
	// Open WebUI installations are listed from the existing
	// runtime-installations calls; with --installation they are best effort.
	openWebUI, err := listOpenWebUIInstallations(context.Background(), client, baseURL, token)
	if err != nil {
		if *installation == "" {
			fmt.Fprintf(stderr, "harness list: Open WebUI installations: %v\n", err)
			return 1
		}
		fmt.Fprintf(stderr, "harness list: Open WebUI installations unavailable: %v\n", err)
	}
	if *jsonOutput {
		out, err := json.Marshal(struct {
			Harnesses              []harnessResource               `json:"harnesses"`
			NextPageToken          string                          `json:"next_page_token"`
			OpenWebUIInstallations []harness.OpenWebUIInstallation `json:"openwebui_installations,omitempty"`
		}{Harnesses: harnesses, OpenWebUIInstallations: openWebUI})
		if err != nil {
			fmt.Fprintf(stderr, "harness list: encode output: %v\n", err)
			return 1
		}
		_, _ = stdout.Write(out)
		return 0
	}
	if *installation != "" {
		if len(harnesses) == 0 {
			fmt.Fprintln(stdout, "No harnesses found.")
		}
		for _, h := range harnesses {
			if h.LastSyncedAt != "" {
				safeFprintf(stdout, "%s\t%s\t%s\t%s\n", h.AgentName, h.Kind, h.AgentID, h.LastSyncedAt)
			} else {
				safeFprintf(stdout, "%s\t%s\t%s\n", h.AgentName, h.Kind, h.AgentID)
			}
		}
	}
	if len(openWebUI) > 0 {
		if *installation != "" {
			fmt.Fprintln(stdout)
		}
		harness.WriteOpenWebUIInstallations(stdout, openWebUI, time.Now())
	} else if *installation == "" {
		fmt.Fprintln(stdout, "No Open WebUI installations found.")
	}
	return 0
}

// listInstallationHarnesses pages through the harnesses registered on one
// installation; it returns none when installation is empty.
func listInstallationHarnesses(client *http.Client, baseURL, token, installation string, stderr io.Writer) ([]harnessResource, bool) {
	var harnesses []harnessResource
	if installation == "" {
		return nil, true
	}
	pageToken := ""
	seenTokens := map[string]bool{}
	for {
		query := url.Values{"page_size": {"100"}}
		if pageToken != "" {
			query.Set("page_token", pageToken)
		}
		payload, status, err := harnessRequest(context.Background(), client, baseURL, token, http.MethodGet, harnessCollectionPath(installation)+"?"+query.Encode(), nil)
		if err != nil || status < 200 || status > 299 {
			fmt.Fprintf(stderr, "harness list: %s\n", harnessResponseError(payload, status, err))
			return nil, false
		}
		var page struct {
			Harnesses     []harnessResource `json:"harnesses"`
			NextPageToken string            `json:"next_page_token"`
		}
		if err := json.Unmarshal(payload, &page); err != nil {
			fmt.Fprintf(stderr, "harness list: decode response: %v\n", err)
			return nil, false
		}
		harnesses = append(harnesses, page.Harnesses...)
		if page.NextPageToken == "" {
			break
		}
		if seenTokens[page.NextPageToken] {
			fmt.Fprintln(stderr, "harness list: repeated page token")
			return nil, false
		}
		seenTokens[page.NextPageToken] = true
		pageToken = page.NextPageToken
	}
	return harnesses, true
}

// parseHarnessRemoveLeaf is like parseLeaf but extracts a leading or trailing
// positional agent ID (used by harness remove).
func parseHarnessRemoveLeaf(lc leafCommand, args []string) (agentID string, code int, ok bool) {
	rest := args
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		agentID = rest[0]
		rest = rest[1:]
	}
	code, ok = parseLeaf(lc, rest)
	if !ok {
		return "", code, false
	}
	if agentID == "" && lc.fs.NArg() > 0 {
		agentID = lc.fs.Arg(0)
	}
	expected := 0
	if agentID != "" {
		expected = 1
	}
	if lc.fs.NArg() > expected {
		fmt.Fprintf(lc.stderr, "%s: unexpected argument %q\n", lc, lc.fs.Arg(expected))
		return "", 2, false
	}
	return agentID, 0, true
}

func runHarnessRemove(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore, registry *harness.Registry) int {
	lc := newCommandFlags("harness", "remove", "Remove a harness", stdout, stderr).WithArgs("[AGENT_ID]")
	installation := lc.fs.String("installation", "", "runtime installation ID")
	agentID, rc, ok := parseHarnessRemoveLeaf(lc, args)
	if !ok {
		return rc
	}
	if !isUUID(*installation) || !isUUID(agentID) {
		fmt.Fprintln(stderr, "harness remove requires AGENT_ID and --installation UUID")
		return 2
	}
	baseURL, token, ok := harnessSession(store, stderr)
	if !ok {
		return 1
	}
	path := harnessCollectionPath(*installation) + "/" + agentID
	payload, status, err := harnessRequest(context.Background(), client, baseURL, token, http.MethodDelete, path, nil)
	if err != nil || status < 200 || status > 299 {
		fmt.Fprintf(stderr, "harness remove: %s\n", harnessResponseError(payload, status, err))
		return 1
	}
	if err := registry.RemoveLocal(harness.OSEnv(), agentID); err != nil {
		fmt.Fprintf(stderr, "harness remove: removed remotely but could not clean local entries: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Removed harness for agent %s and its Kei-managed local entries.\n", agentID)
	return 0
}

func isUUID(value string) bool { _, err := uuid.Parse(value); return err == nil }

func responseError(payload []byte, status int, err error) string {
	if err != nil {
		return err.Error()
	}
	if len(payload) != 0 {
		return apiErrorMessage(payload)
	}
	return fmt.Sprintf("request failed (HTTP %d)", status)
}

func harnessResponseError(payload []byte, status int, err error) string {
	return terminalSafe(rawHarnessResponseError(payload, status, err))
}

func rawHarnessResponseError(payload []byte, status int, err error) string {
	if err != nil {
		return err.Error()
	}
	var body struct {
		Reason  string `json:"reason"`
		Message string `json:"message"`
		Detail  string `json:"detail"`
		Subject string `json:"subject"`
	}
	if json.Unmarshal(payload, &body) == nil {
		if body.Reason != "" && body.Message != "" {
			return body.Reason + ": " + body.Message
		}
		if body.Message != "" {
			return body.Message
		}
		if body.Detail != "" {
			hint := bundleFetchHint(body.Detail)
			if hint != "" {
				return body.Detail + ": " + body.Subject + " (" + hint + ")"
			}
			if body.Subject != "" {
				return body.Detail + ": " + body.Subject
			}
			return body.Detail
		}
	}
	return responseError(payload, status, nil)
}

// bundleFetchHint maps known catalog bundle-fetch detail reason codes to
// one-line user-facing hints that are appended to the error message.
func bundleFetchHint(detail string) string {
	switch detail {
	case "bundle_version_conflict":
		return "try 'kei harness sync' again"
	case "runtime_not_bound":
		return "run 'kei bot bind' to assign a workspace"
	case "token_revoked":
		return "rotate the runtime credential with 'kei bot credential --rotate'"
	case "installation_not_found":
		return "check that the runtime installation ID is correct"
	default:
		return ""
	}
}

// Tool-manifest schema and media-type identifiers. kei.tool-manifest/v4 is
// the only supported format: v2 and v3 were sunset and the catalog accepts
// nothing else. The file is PUT byte for byte, so nothing but the schema and
// the dry-run listing fields are decoded.
const (
	toolManifestSchemaV4     = "kei.tool-manifest/v4"
	toolManifestV4Accept     = "application/vnd.kei.tool-manifest.v4+json"
	toolManifestSchemaHeader = "X-Kei-Tool-Manifest-Schema"
)

// manifestToolEntry captures the fields of a single tool needed for --manifest
// dry-run listing. Everything else is validated server-side.
type manifestToolEntry struct {
	Name           string `json:"name"`
	OperationClass string `json:"operation_class,omitempty"`
}

// parsedToolManifest is a validated --manifest file. fileData holds the raw
// bytes so the file can be PUT unchanged.
type parsedToolManifest struct {
	entries  []manifestToolEntry
	fileData []byte
}

// parseToolManifest reads a tool-manifest file for --manifest. Only
// kei.tool-manifest/v4 is accepted; v2 and v3 are refused with a
// regenerate-as-v4 message and any other schema is named.
func parseToolManifest(data []byte) (*parsedToolManifest, error) {
	var header struct {
		Schema string          `json:"schema"`
		Tools  json.RawMessage `json:"tools"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return nil, fmt.Errorf("invalid JSON: %v", err)
	}
	if header.Schema == "" {
		return nil, fmt.Errorf("missing 'schema' field; the only supported schema is %s", toolManifestSchemaV4)
	}
	if header.Schema != toolManifestSchemaV4 {
		if header.Schema == "kei.tool-manifest/v2" || header.Schema == "kei.tool-manifest/v3" {
			return nil, fmt.Errorf("%s is no longer supported; regenerate the file as %s", header.Schema, toolManifestSchemaV4)
		}
		return nil, fmt.Errorf("unsupported schema %q; the only supported schema is %s", header.Schema, toolManifestSchemaV4)
	}
	if len(header.Tools) == 0 {
		return nil, errors.New("missing 'tools' field")
	}
	var entries []manifestToolEntry
	if err := json.Unmarshal(header.Tools, &entries); err != nil {
		return nil, fmt.Errorf("'tools' must be a JSON array: %v", err)
	}
	if len(entries) == 0 {
		return nil, errors.New("tools array is empty; nothing to sync")
	}
	return &parsedToolManifest{entries: entries, fileData: data}, nil
}

func runHarnessSync(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore, registry *harness.Registry) int {
	defaultPath, err := defaultConfigPath()
	if err != nil {
		fmt.Fprintf(stderr, "harness sync: %v\n", err)
		return 1
	}
	lc := newCommandFlags("harness", "sync", "Sync harnesses", stdout, stderr)
	configPath := lc.fs.String("config", defaultPath, "runtime configuration path")
	kindFilter := lc.fs.String("harness", "", "only sync this harness kind")
	manifestPath := lc.fs.String("manifest", "", "path to a kei.tool-manifest/v4 JSON file (requires --harness custom; older schemas are no longer accepted)")
	dryRun := lc.fs.Bool("dry-run", false, "show changes without writing")
	noHook := lc.fs.Bool("no-hook", false, "skip audit-hook installation")
	check := lc.fs.Bool("check", false, "report drift between native config, the sync ledger and the current bundle; exit 1 on drift, 2 on error")
	jsonOutput := lc.fs.Bool("json", false, "with --check, print a machine-readable report ("+harness.DriftSchema+")")
	openWebUIURL := lc.fs.String("url", "", "with --harness openwebui, the Open WebUI base URL to report on (admin token from OPENWEBUI_ADMIN_TOKEN)")
	installSkills := lc.fs.Bool("install-skills", false, "check the Haikei skills after the sync and offer to update them now")
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if *kindFilter == (harness.OpenWebUI{}).Kind() {
		// Read-only: kei-openwebui seeds its own functions and kei-proxy
		// decides every call live, so there is no bundle to render.
		if *openWebUIURL == "" || *jsonOutput {
			fmt.Fprintln(stderr, "harness sync --harness openwebui requires --url BASE_URL and does not take --json")
			return 2
		}
		return checkOpenWebUI(context.Background(), *openWebUIURL, os.Getenv("OPENWEBUI_ADMIN_TOKEN"), stdout, stderr, client)
	}
	if *openWebUIURL != "" {
		fmt.Fprintln(stderr, "harness sync: --url requires --harness openwebui")
		return 2
	}
	if *jsonOutput && !*check {
		fmt.Fprintln(stderr, "harness sync: --json requires --check")
		return 2
	}
	if *check && *dryRun {
		fmt.Fprintln(stderr, "harness sync: --check and --dry-run are mutually exclusive")
		return 2
	}
	if *check && *manifestPath != "" {
		fmt.Fprintln(stderr, "harness sync: --check and --manifest are mutually exclusive")
		return 2
	}
	if _, ok := registry.Get(*kindFilter); *kindFilter != "" && !ok {
		fmt.Fprintf(stderr, "--harness must be %s\n", harness.JoinOr(registry.Kinds()))
		return 2
	}
	var manifest *parsedToolManifest // populated by --manifest, used after config
	if *manifestPath != "" {
		if *kindFilter != "custom" {
			fmt.Fprintln(stderr, "harness sync: --manifest requires --harness custom")
			return 2
		}
		if _, err := os.Stat(*manifestPath); err != nil {
			fmt.Fprintf(stderr, "harness sync: --manifest: %v\n", err)
			return 2
		}
		data, err := os.ReadFile(*manifestPath)
		if err != nil {
			fmt.Fprintf(stderr, "harness sync: --manifest: read: %v\n", err)
			return 2
		}
		parsed, err := parseToolManifest(data)
		if err != nil {
			fmt.Fprintf(stderr, "harness sync: --manifest: %v\n", err)
			return 2
		}
		manifest = parsed
		if *dryRun {
			fmt.Fprintf(stdout, "Would sync %d tool(s) from %s:\n", len(manifest.entries), *manifestPath)
			for _, t := range manifest.entries {
				fmt.Fprintf(stdout, "  %s (%s)\n", t.Name, t.OperationClass)
			}
			return 0
		}
	}
	config, err := loadRuntimeConfig(*configPath)
	if err != nil {
		fmt.Fprintf(stderr, "harness sync: read config: %v\n", err)
		return 1
	}
	if err := config.validate(); err != nil {
		fmt.Fprintf(stderr, "harness sync: %v\n", err)
		return 1
	}
	if *check {
		return checkHarnessDrift(context.Background(), config, *kindFilter, *jsonOutput, stdout, stderr, client, registry, harness.OSEnv(), time.Now)
	}
	if manifest != nil {
		return syncManifestTools(context.Background(), config, *manifestPath, manifest, stdout, stderr, client)
	}
	code := syncHarnessBundle(context.Background(), config, *kindFilter, *dryRun, *noHook, stdout, stderr, client, registry, harness.OSEnv(), time.Now)
	if code == 0 && !*dryRun {
		maybePromptSkillsUpdate(skillsPromptStdin, isTerminalReader(skillsPromptStdin), stdout, stderr, client, *installSkills)
	}
	return code
}

// syncManifestTools PUTs the --manifest tool manifest file to the Kei catalog
// byte for byte with the v4 Accept media type; the server validates everything
// but the schema header. A 2xx only counts as success when the server
// acknowledges kei.tool-manifest/v4; otherwise exit 1 and never retry. It
// exits 0 on success, 1 on server error, 2 on client error.
func syncManifestTools(ctx context.Context, config runtimeConfig, manifestPath string, manifest *parsedToolManifest, stdout, stderr io.Writer, client *http.Client) int {
	endpoint := strings.TrimRight(config.ControlPlaneURL, "/") + "/api/v1/runtime/tools"
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, bytes.NewReader(manifest.fileData))
	if err != nil {
		fmt.Fprintf(stderr, "harness sync: create request: %v\n", err)
		return 2
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", toolManifestV4Accept)
	req.Header.Set("Authorization", "Bearer "+config.RuntimeToken)

	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintf(stderr, "harness sync: %v\n", err)
		return 1
	}
	defer resp.Body.Close()

	respBody, err := readResponse(resp.Body, 64<<10)
	if err != nil {
		fmt.Fprintf(stderr, "harness sync: read response: %v\n", err)
		return 1
	}

	if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
		if got := resp.Header.Get(toolManifestSchemaHeader); got != toolManifestSchemaV4 {
			fmt.Fprintf(stderr, "harness sync: server did not acknowledge %s (%s: %q)\n", toolManifestSchemaV4, toolManifestSchemaHeader, got)
			return 1
		}
		fmt.Fprintf(stdout, "Synced %d tool(s) from %s to the Kei catalog.\n", len(manifest.entries), manifestPath)
		return 0
	}

	msg := strings.TrimSpace(string(respBody))
	if msg != "" {
		fmt.Fprintf(stderr, "harness sync: %s\n", msg)
	} else {
		fmt.Fprintf(stderr, "harness sync: server returned HTTP %d\n", resp.StatusCode)
	}
	return 1
}

// checkHarnessDrift is `kei harness sync --check`: it compares each harness's
// native config with its sync ledger and the current bundle and writes
// nothing. It exits 0 in sync, 1 on drift and 2 on error, so a bundle
// refresher can run sync only when needed.
func checkHarnessDrift(ctx context.Context, config runtimeConfig, kindFilter string, jsonOutput bool, stdout, stderr io.Writer, client *http.Client, registry *harness.Registry, env harness.Env, now func() time.Time) int {
	bundle, _, err := fetchHarnessBundle(ctx, config, client)
	if err != nil {
		fmt.Fprintf(stderr, "harness sync --check: %v\n", err)
		return 2
	}
	report := harness.NewDriftReport(bundle, now())
	if report.Bundle.Expired {
		report.Drift = harness.LedgersUnexpired(env)
	} else {
		harnesses, err := selectHarnesses(registry, env, kindFilter)
		if err != nil {
			fmt.Fprintf(stderr, "harness sync --check: %v\n", err)
			return 2
		}
		for _, h := range harnesses {
			rendered, err := h.Render(bundle)
			if err != nil {
				report.Add(harness.Drift{Kind: h.Kind(), Status: harness.DriftError, Error: safeSyncDetail(err)})
				continue
			}
			if h.Kind() == "cursor" && len(rendered.NotEnforceable) > 0 {
				stale, err := harness.CursorStaleAllows(env, rendered)
				if err != nil {
					report.Add(harness.Drift{Kind: h.Kind(), Status: harness.DriftError, Error: safeSyncDetail(err)})
					continue
				}
				if len(stale) > 0 {
					var entries []harness.DriftEntry
					file := ""
					if targets, err := h.Targets(env); err == nil && len(targets) > 0 {
						file = targets[0].Path
					}
					for _, pattern := range stale {
						entries = append(entries, harness.DriftEntry{File: file, Effect: "allow", Entry: pattern})
					}
					report.Add(harness.Drift{Kind: h.Kind(), Status: harness.DriftDetected, Stale: entries})
				} else {
					report.Add(harness.Drift{Kind: h.Kind(), Status: harness.DriftUnsupported})
				}
				continue
			}
			drift, err := harness.CheckDrift(h, env, rendered)
			if err != nil {
				report.Add(harness.Drift{Kind: h.Kind(), Status: harness.DriftError, Error: safeSyncDetail(err)})
				continue
			}
			report.Add(drift)
		}
	}
	if jsonOutput {
		out, err := json.Marshal(report)
		if err != nil {
			fmt.Fprintf(stderr, "harness sync --check: encode report: %v\n", err)
			return 2
		}
		fmt.Fprintln(stdout, string(out))
	} else {
		if len(report.Harnesses) == 0 && !report.Bundle.Expired {
			fmt.Fprintln(stdout, "No harness kinds detected locally; use --harness KIND to check a specific one.")
		}
		report.WriteText(stdout)
	}
	if report.Drift {
		return 1
	}
	return 0
}

// harnessSetPolicy is one policy in the policy set handed to the harness
// renderer. Fields are declared in alphabetical order of their JSON keys so the
// output matches the map it replaced byte for byte.
type harnessSetPolicy struct {
	DstPattern string             `json:"dst_pattern"`
	Effect     string             `json:"effect"`
	Enabled    bool               `json:"enabled"`
	ID         string             `json:"id"`
	Name       string             `json:"name"`
	Scope      harnessPolicyScope `json:"scope"`
	SrcPattern string             `json:"src_pattern"`
}

// harnessPolicyScope is the scope object of a harnessSetPolicy.
type harnessPolicyScope struct {
	AgentID *string `json:"agent_id"`
}

// fetchHarnessBundle verifies the runtime token and fetches the current
// policy bundle, checking that it is addressed to this installation.
func fetchHarnessBundle(ctx context.Context, config runtimeConfig, client *http.Client) (harness.Bundle, []byte, error) {
	var bundle harness.Bundle
	controlPlane, parseErr := url.Parse(config.ControlPlaneURL)
	if parseErr != nil || !strings.EqualFold(controlPlane.Scheme, "https") && !isLoopbackHost(controlPlane.Hostname()) {
		return bundle, nil, errors.New("runtime policy bundles require HTTPS")
	}
	identity, err := verifyRuntimeToken(ctx, client, config.ControlPlaneURL, config.RuntimeToken)
	if err != nil {
		return bundle, nil, fmt.Errorf("verify runtime token: %w", err)
	}
	endpoint := strings.TrimRight(config.ControlPlaneURL, "/") + "/api/v1/runtime/policy-bundles/current"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return bundle, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+config.RuntimeToken)
	req.Header.Set("Accept", "application/vnd.kei.policy-bundle.v2+json, application/vnd.kei.policy-bundle.v1+json")
	resp, err := client.Do(req)
	if err != nil {
		return bundle, nil, fmt.Errorf("fetch bundle: %w", err)
	}
	payload, readErr := readResponse(resp.Body, 8<<20)
	_ = resp.Body.Close()
	if readErr != nil {
		return bundle, nil, fmt.Errorf("read bundle: %w", readErr)
	}
	// Older catalogs may reject v2 negotiation. Retry explicitly as v1; do not
	// mask authentication, authorization, or transient server failures.
	if resp.StatusCode == http.StatusNotAcceptable || resp.StatusCode == http.StatusUnsupportedMediaType {
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return bundle, nil, err
		}
		req.Header.Set("Authorization", "Bearer "+config.RuntimeToken)
		req.Header.Set("Accept", "application/vnd.kei.policy-bundle.v1+json")
		resp, err = client.Do(req)
		if err != nil {
			return bundle, nil, fmt.Errorf("fetch v1 bundle: %w", err)
		}
		payload, readErr = readResponse(resp.Body, 8<<20)
		_ = resp.Body.Close()
		if readErr != nil {
			return bundle, nil, fmt.Errorf("read v1 bundle: %w", readErr)
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return bundle, nil, fmt.Errorf("fetch bundle: %s", harnessResponseError(payload, resp.StatusCode, nil))
	}
	if err := json.Unmarshal(payload, &bundle); err != nil || (bundle.Schema != "kei.policy-bundle/v1" && bundle.Schema != "kei.policy-bundle/v2") || bundle.BundleID == "" || bundle.BundleVersion < 1 || bundle.PolicyRevision < 1 || bundle.NotAfter.IsZero() {
		return harness.Bundle{}, nil, errors.New("invalid policy bundle")
	}
	if bundle.Schema == "kei.policy-bundle/v2" {
		var v2 struct {
			PolicySet struct {
				HarnessPolicies []struct {
					PolicyID   string `json:"policy_id"`
					Name       string `json:"name"`
					SrcPattern string `json:"src_pattern"`
					DstPattern string `json:"dst_pattern"`
					Action     string `json:"action"`
					Scope      struct {
						AgentID *string `json:"agent_id"`
					} `json:"scope"`
				} `json:"harness_policies"`
				// Connectors are the workspace's connector descriptors; the
				// skills step reads the skills_repo ones (HAI-431).
				Connectors json.RawMessage `json:"connectors"`
			} `json:"policy_set"`
		}
		if err := json.Unmarshal(payload, &v2); err != nil {
			return harness.Bundle{}, nil, errors.New("invalid v2 harness policies")
		}
		policies := make([]harnessSetPolicy, 0, len(v2.PolicySet.HarnessPolicies))
		for _, p := range v2.PolicySet.HarnessPolicies {
			policies = append(policies, harnessSetPolicy{
				DstPattern: p.DstPattern,
				Effect:     p.Action,
				Enabled:    true,
				ID:         p.PolicyID,
				Name:       p.Name,
				Scope:      harnessPolicyScope{AgentID: p.Scope.AgentID},
				SrcPattern: p.SrcPattern,
			})
		}
		set := map[string]any{"policies": policies}
		if len(v2.PolicySet.Connectors) > 0 {
			set["connectors"] = v2.PolicySet.Connectors
		}
		bundle.PolicySet, err = json.Marshal(set)
		if err != nil {
			return harness.Bundle{}, nil, errors.New("invalid v2 harness policies")
		}
	}
	digest := sha256.Sum256(payload)
	bundle.PayloadDigest = "sha256:" + hex.EncodeToString(digest[:])
	if bundle.Audience.InstallationID != identity.ID || bundle.Audience.OrgID != identity.OrgID || bundle.Audience.WorkspaceID == "" {
		return harness.Bundle{}, nil, errors.New("policy bundle audience does not match runtime installation")
	}
	if len(bundle.Harnesses) > 0 && bundle.HarnessMatchSemantics != "kei.harness-match/v1" {
		return harness.Bundle{}, nil, errors.New("unsupported harness match semantics")
	}
	return bundle, payload, nil
}

// selectHarnesses returns the harness of kindFilter, or every harness
// installed in env when kindFilter is empty (HP-C11).
func selectHarnesses(registry *harness.Registry, env harness.Env, kindFilter string) ([]harness.Harness, error) {
	if kindFilter == "" {
		return registry.Detected(env), nil
	}
	h, ok := registry.Get(kindFilter)
	if !ok {
		return nil, fmt.Errorf("invalid kind %q", kindFilter)
	}
	return []harness.Harness{h}, nil
}

type syncReportStatusError struct{ Status int }

func (e *syncReportStatusError) Error() string { return fmt.Sprintf("HTTP %d", e.Status) }

func safeSyncDetail(err error) string {
	var file *harness.SyncFileError
	if errors.As(err, &file) {
		return safeSyncPath(file.Path) + ": " + file.Detail
	}
	var path *os.PathError
	if errors.As(err, &path) {
		detail := "file operation failed"
		if errors.Is(err, os.ErrPermission) {
			detail = "permission denied"
		} else if errors.Is(err, os.ErrNotExist) {
			detail = "file not found"
		}
		return safeSyncPath(path.Path) + ": " + detail
	}
	var status *syncReportStatusError
	if errors.As(err, &status) {
		return fmt.Sprintf("HTTP %d", status.Status)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "request timed out"
	}
	if errors.Is(err, os.ErrPermission) {
		return "permission denied"
	}
	var networkError net.Error
	if errors.As(err, &networkError) {
		return "network request failed"
	}
	return "operation failed"
}
func safeSyncPath(path string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return '?'
		}
		return r
	}, path)
}

func syncHarnessBundle(ctx context.Context, config runtimeConfig, kindFilter string, dryRun, noHook bool, stdout, stderr io.Writer, client *http.Client, registry *harness.Registry, env harness.Env, now func() time.Time) int {
	bundle, payload, err := fetchHarnessBundle(ctx, config, client)
	if err != nil {
		fmt.Fprintf(stderr, "harness sync: %v\n", err)
		return 1
	}
	if !bundle.NotAfter.After(now()) {
		if err := registry.ExpireEntriesWithOutput(env, now(), stdout); err != nil {
			var failures *harness.ExpiryErrors
			if errors.As(err, &failures) {
				for _, failure := range failures.Failures {
					fmt.Fprintf(stderr, "harness sync: %s: apply_failed: %s\n", failure.Kind, safeSyncDetail(failure.Err))
				}
			} else {
				fmt.Fprintf(stderr, "harness sync: remove expired allows: %s\n", safeSyncDetail(err))
			}
			return 1
		}
		fmt.Fprintln(stdout, "Harness policy bundle expired; removed Kei-written allow entries. Run kei harness sync after renewing the runtime bundle.")
		return 0
	}
	// HP-C11: sync no longer requires a registered harness. It renders for the
	// harness kinds installed locally, or for a single --harness KIND.
	harnesses, err := selectHarnesses(registry, env, kindFilter)
	if err != nil {
		fmt.Fprintf(stderr, "harness sync: %v\n", err)
		return 1
	}
	if len(harnesses) == 0 {
		fmt.Fprintln(stdout, "No harness kinds detected locally; use --harness KIND to sync a specific one.")
		return 0
	}
	var desktopApplied, failed bool
	for _, h := range harnesses {
		rendered, err := h.Render(bundle)
		if err != nil {
			fmt.Fprintf(stderr, "harness sync: %s: render_failed: %s\n", h.Kind(), safeSyncDetail(err))
			failed = true
			continue
		}
		if h.Kind() == "cursor" && len(rendered.NotEnforceable) > 0 {
			stale, err := harness.CursorStaleAllows(env, rendered)
			if err == nil {
				err = harness.RemoveCursorStaleAllows(env, stale, dryRun, now())
			}
			if err != nil {
				fmt.Fprintf(stderr, "harness sync: cursor: apply_failed: %s\n", safeSyncDetail(err))
				if targets, targetErr := h.Targets(env); targetErr == nil && len(targets) > 0 {
					for _, pattern := range stale {
						fmt.Fprintf(stdout, "Cursor: remove old allow rule %s from %s by hand\n", safeSyncPath(pattern), safeSyncPath(targets[0].Path))
					}
				}
				failed = true
				continue
			}
			for _, pattern := range stale {
				if dryRun {
					fmt.Fprintf(stdout, "Cursor: would remove old allow rule %s; add it again yourself if you still want it (would record in %s)\n", safeSyncPath(pattern), safeSyncPath(harness.RemovalLogPath(env)))
				} else {
					fmt.Fprintf(stdout, "Cursor: removed old allow rule %s; add it again yourself if you still want it (recorded in %s)\n", safeSyncPath(pattern), safeSyncPath(harness.RemovalLogPath(env)))
				}
			}
			if kindFilter != "" {
				fmt.Fprintln(stderr, "harness sync: cursor: not_supported_for_policies")
				failed = true
			} else {
				fmt.Fprintln(stdout, "cursor: not supported for these policies")
			}
			continue
		}
		result, err := h.Apply(ctx, rendered, harness.ApplyOpts{Env: env, DryRun: dryRun, NoHook: noHook, Out: stdout, Now: now()})
		if err != nil {
			fmt.Fprintf(stderr, "harness sync: %s: apply_failed: %s\n", h.Kind(), safeSyncDetail(err))
			failed = true
			continue
		}
		if result.Skipped {
			printLines(stdout, result.Notes)
			continue
		}
		if !desktopApplied {
			switch h.Kind() {
			case "claude_code", "codex", "opencode":
				desktopApplied = true
			}
		}
		printLines(stderr, result.Warnings)
		if !dryRun {
			// Registered SDK integrations retain their per-harness sync report.
			// Desktop harnesses are intentionally not registered; report their
			// successful local sync against the installation instead.
			if registered := findRegisteredHarness(bundle, h.Kind()); registered != nil {
				if err := reportHarnessSync(ctx, client, config, *registered, bundle, payload, now()); err != nil {
					fmt.Fprintf(stderr, "harness sync: %s: report_failed: %s\n", h.Kind(), safeSyncDetail(err))
					failed = true
					continue
				}
				// HAI-641: the skills inventory is advisory. Until the catalog
				// accepts installed_skills, a 400/404 only warns.
				if err := reportInstalledSkills(ctx, client, config, registered.AgentID); err != nil {
					safeFprintf(stderr, "harness sync: report installed skills for %s: %v\n", registered.AgentID, err)
				}
			} else if err := reportDesktopHarnessSync(ctx, client, config, h.Kind(), bundle, payload, now()); err != nil {
				fmt.Fprintf(stderr, "harness sync: %s: report_failed: %s\n", h.Kind(), safeSyncDetail(err))
				failed = true
				continue
			}
		}
		printLines(stdout, result.Notes)
		if !dryRun {
			printLines(stdout, harnessSyncGuidance(h.Kind(), bundle.Audience.WorkspaceID, bundle.PolicySet, bundle.Connectors))
		}
	}
	if desktopApplied {
		fmt.Fprintln(stdout, "Desktop harnesses are configured locally and do not appear in kei harness list; run kei doctor to confirm the hooks, then restart your agent session.")
	}
	// HAI-431: after rendering, install the org skills the bundle permits
	// into each harness's skill dir, read through kei-proxy. The permission
	// entries are already in force, so a skills failure (a deny, or a
	// kei-proxy without skills_repo) is reported without failing the sync;
	// kei skills install exits non-zero on it.
	if err := installOrgSkills(ctx, config, bundle, harnesses, dryRun, true, stdout, stderr, env, now()); err != nil {
		fmt.Fprintf(stderr, "harness sync: skills not installed: %v (retry with kei skills install)\n", err)
	}
	if failed {
		return 1
	}
	return 0
}

// harnessSyncGuidance adds actionable setup steps to a successful sync. It
// only reads bundle metadata for display; policy rendering and evaluation stay
// in the harness renderer and runtime.
func harnessSyncGuidance(kind, workspaceID string, policySet json.RawMessage, connectors []harness.BundleConnector) []string {
	var decoded struct {
		Policies []struct {
			ID         string `json:"id"`
			Name       string `json:"name"`
			SrcPattern string `json:"src_pattern"`
			DstPattern string `json:"dst_pattern"`
			Enabled    bool   `json:"enabled"`
		} `json:"policies"`
	}
	if len(policySet) > 0 && json.Unmarshal(policySet, &decoded) != nil {
		return nil
	}
	type missingPolicy struct{ id, label string }
	var missing []missingPolicy
	for _, p := range decoded.Policies {
		if !p.Enabled || !strings.HasPrefix(p.SrcPattern, "harness:") || p.SrcPattern == "harness:*" || p.SrcPattern == "harness:"+kind {
			continue
		}
		label := p.Name
		if label == "" {
			label = p.DstPattern
		}
		missing = append(missing, missingPolicy{id: p.ID, label: fmt.Sprintf("%s (%s)", label, p.DstPattern)})
	}
	var mcp []string
	for _, c := range connectors {
		if c.Kind == "mcp" && c.Slug != "" {
			mcp = append(mcp, c.Slug)
		}
	}
	if len(missing) == 0 && kind != "codex" && len(mcp) == 0 {
		return nil
	}
	var lines []string
	n := 1
	if len(missing) > 0 {
		lines = append(lines, fmt.Sprintf("Next steps (%s):", harnessDisplayName(kind)))
		for _, p := range missing {
			lines = append(lines, fmt.Sprintf("  %d. Share %s with this harness: kei policies update %s --workspace %s --src-pattern harness:*", n, p.label, p.id, workspaceID))
			n++
		}
	}
	if kind == "codex" {
		if len(lines) == 0 {
			lines = append(lines, "Next steps (Codex):")
		}
		lines = append(lines, fmt.Sprintf("  %d. Open Codex and run /hooks to trust the Kei hooks.", n))
		n++
	}
	for _, slug := range mcp {
		if len(lines) == 0 {
			lines = append(lines, "Next steps:")
		}
		lines = append(lines, fmt.Sprintf("  %d. If no manifest exists, ask %s: \"List tools from the %s MCP server\"; this first tools/list call creates a candidate manifest for admin review.", n, harnessDisplayName(kind), slug))
		n++
	}
	return lines
}

func harnessDisplayName(kind string) string {
	switch kind {
	case "codex":
		return "Codex"
	case "opencode":
		return "OpenCode"
	case "cursor":
		return "Cursor"
	default:
		return kind
	}
}

func printLines(out io.Writer, lines []string) {
	for _, line := range lines {
		fmt.Fprintln(out, line)
	}
}

// findRegisteredHarness returns the bundle's registered harness for a kind, or
// nil when the bundle has none (HP-C11: sync works without one).
func findRegisteredHarness(bundle harness.Bundle, kind string) *policybundle.Harness {
	for i := range bundle.Harnesses {
		if bundle.Harnesses[i].Kind == kind {
			return &bundle.Harnesses[i]
		}
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func reportHarnessSync(ctx context.Context, client *http.Client, config runtimeConfig, h policybundle.Harness, bundle harness.Bundle, payload []byte, now time.Time) error {
	digest := sha256.Sum256(payload)
	body := map[string]any{"last_synced_at": now.UTC().Format(time.RFC3339Nano), "last_synced_bundle_version": bundle.BundleVersion, "last_synced_digest": "sha256:" + hex.EncodeToString(digest[:])}
	path := "/api/v1/runtime/harnesses/" + h.AgentID + "?update_mask=last_synced_at,last_synced_bundle_version,last_synced_digest"
	_, status, err := harnessRequest(ctx, client, strings.TrimRight(config.ControlPlaneURL, "/"), config.RuntimeToken, http.MethodPatch, path, body)
	if err != nil {
		return err
	}
	if status < 200 || status > 299 {
		return &syncReportStatusError{Status: status}
	}
	return nil
}

// installedSkill is one HaikeiLabs/skills entry reported at sync: the folder
// name and the first 12 characters of its installed folder hash. No file
// contents ever leave the machine.
type installedSkill struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// reportInstalledSkills replaces the harness's installed-skill set with the
// Haikei skills in the local lock files. No lock file reports an empty set.
func reportInstalledSkills(ctx context.Context, client *http.Client, config runtimeConfig, agentID string) error {
	installed, err := installedHaikeiSkills()
	if err != nil {
		return err
	}
	skills := make([]installedSkill, 0, len(installed))
	for name, hash := range installed {
		skills = append(skills, installedSkill{Name: name, Version: skillVersion(hash)})
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })
	body := map[string]any{"installed_skills": skills}
	path := "/api/v1/runtime/harnesses/" + agentID + "?update_mask=installed_skills"
	_, status, err := harnessRequest(ctx, client, strings.TrimRight(config.ControlPlaneURL, "/"), config.RuntimeToken, http.MethodPatch, path, body)
	if err != nil {
		return err
	}
	if status < 200 || status > 299 {
		return fmt.Errorf("runtime installed skills report returned HTTP %d", status)
	}
	return nil
}

func skillVersion(hash string) string {
	if len(hash) > 12 {
		return hash[:12]
	}
	return hash
}

func reportDesktopHarnessSync(ctx context.Context, client *http.Client, config runtimeConfig, kind string, bundle harness.Bundle, payload []byte, now time.Time) error {
	digest := sha256.Sum256(payload)
	body := map[string]any{
		"kind":                       kind,
		"last_synced_at":             now.UTC().Format(time.RFC3339Nano),
		"last_synced_bundle_version": bundle.BundleVersion,
		"last_synced_digest":         "sha256:" + hex.EncodeToString(digest[:]),
	}
	_, status, err := harnessRequest(ctx, client, strings.TrimRight(config.ControlPlaneURL, "/"), config.RuntimeToken, http.MethodPost, "/api/v1/runtime/harnesses:reportSync", body)
	if err != nil {
		return err
	}
	if status < 200 || status > 299 {
		return &syncReportStatusError{Status: status}
	}
	return nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
