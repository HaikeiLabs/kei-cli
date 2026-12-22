package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/HaikeiLabs/kei-connector-contracts/contract"
	"github.com/HaikeiLabs/kei-connector-contracts/setup"
	"github.com/google/uuid"
	"github.com/pkg/browser"
	"golang.org/x/term"
)

// offeredConnectorProviders are the providers Kei has built connectors for,
// in the setup schema's display order (HAI-222). s3 is not a connector.
// notion is set up with its internal integration token only (opaque_ref);
// its per-user OAuth is not offered yet (HAI-1195). http_api is the generic connector any named API
// is registered as; there is no dedicated crm provider (HAI-384). skills_repo
// is the workspace's agent skill source (HAI-431). The console refuses the
// same set.
var offeredConnectorProviders = []contract.Provider{
	contract.ProviderGmail,
	contract.ProviderGoogle,
	contract.ProviderLinear,
	contract.ProviderGitHub,
	contract.ProviderTito,
	contract.ProviderNotion,
	contract.ProviderSkillsRepo,
	contract.ProviderHTTPAPI,
}

// openConnectorConsentURL opens a shared connector's OAuth consent page.
var openConnectorConsentURL = browser.OpenURL

// connectPollSleep is the sleep between connection-status polls, overridden in tests.
var connectPollSleep = time.Sleep

// connectWait pauses one poll interval for the connect flow and reports
// whether to keep polling; it returns false when the flow's context is done
// (the user interrupted with SIGINT or SIGTERM), overridden in tests.
var connectWait = func(ctx context.Context, interval time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(interval):
		return true
	}
}

// connectWaitHint renders the total wait for the waiting hint: whole minutes
// as "N minutes", Go's duration string otherwise (tests override the
// constant).
func connectWaitHint(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		return fmt.Sprintf("%d minutes", int(d/time.Minute))
	}
	return d.String()
}

// shellQuoteArgument quotes s so a POSIX shell reads it as one argument,
// leaving values made of safe characters bare.
func shellQuoteArgument(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-' || r == '_' || r == '.' || r == '/' || r == '@' || r == '+' || r == ':' || r == '=':
		default:
			safe = false
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// connectRetryCommand builds the command a user can paste to retry the
// connect. The --workspace flag is included only when the user passed it:
// a workspace that came from the saved choice, KEI_WORKSPACE or the server
// default resolves the same way on a rerun. Values a shell would treat
// specially are quoted (HAI-1483).
func connectRetryCommand(id, workspace string, workspaceSet, noBrowser bool) string {
	retry := "kei connectors connect " + id
	if workspaceSet && workspace != "" {
		retry += " --workspace " + shellQuoteArgument(workspace)
	}
	if noBrowser {
		retry += " --no-browser"
	}
	return retry
}

// connectPollInterval is the delay between connection-status polls, overridden
// in tests.
var connectPollInterval = 2 * time.Second

// connectPollMaxDuration is the total time to wait for a user to complete the
// OAuth flow in the browser, overridden in tests.
var connectPollMaxDuration = 10 * time.Minute

// presentConsentURL shows an OAuth consent URL the way `kei login` words its
// prompt (HAI-1483): always the instruction line and the URL on its own line,
// even when a browser is opened automatically, so the user knows the link is
// theirs to open. When the browser cannot be opened, login's fallback message
// keeps the URL visible with the reason instead of failing silently.
func presentConsentURL(stdout io.Writer, authURL string, noBrowser bool) {
	fmt.Fprintln(stdout, "Open this URL in your browser to continue:")
	safeFprintln(stdout, authURL)
	if noBrowser {
		return
	}
	if err := openConnectorConsentURL(authURL); err != nil {
		fmt.Fprintf(stdout, "Could not open a browser automatically; use the URL above. (%v)\n", err)
	}
}

type connectorPolicy struct {
	AllowedActions     []contract.Action `json:"allowed_actions"`
	AllowedResources   []string          `json:"allowed_resources"`
	DestructiveEnabled bool              `json:"destructive_enabled"`
}

// connectorCreateRequest is the body of POST /api/v1/data-connectors. It never
// carries a secret value. A secret the CLI delivers (HAI-262) has no
// credential_ref here: the catalog assigns the stored name.
type connectorCreateRequest struct {
	Name             string                    `json:"name"`
	Provider         contract.Provider         `json:"provider"`
	CredentialSource contract.CredentialSource `json:"credential_source"`
	CredentialRef    string                    `json:"credential_ref,omitempty"`
	AccountModel     contract.AccountModel     `json:"account_model,omitempty"`
	Scopes           []string                  `json:"scopes"`
	Resources        []string                  `json:"resources"`
	Policy           connectorPolicy           `json:"policy"`
	Capabilities     []contract.Capability     `json:"capabilities"`
	Config           map[string]any            `json:"config,omitempty"`
	HTTPAPI          *contract.HTTPAPI         `json:"http_api,omitempty"`
}

// contractMetadata is the connector the catalog would store for this request,
// so the CLI can run the catalog's own create check before sending.
func (c connectorCreateRequest) contractMetadata(id, orgID, workspaceID, createdBy string) contract.Metadata {
	return contract.Metadata{
		ID: id, TenantID: orgID, WorkspaceID: workspaceID, Name: c.Name, Provider: c.Provider,
		Status: contract.StatusPending, CredentialSource: c.CredentialSource, CredentialRef: c.CredentialRef,
		AccountModel: c.AccountModel, Scopes: c.Scopes, Resources: c.Resources, Capabilities: c.Capabilities,
		Policy:    contract.PolicyAttributes{AllowedActions: c.Policy.AllowedActions, AllowedResources: c.Policy.AllowedResources},
		CreatedBy: createdBy, Config: c.Config, HTTPAPI: c.HTTPAPI,
	}
}

// connector is the part of a catalog connector the CLI renders. Secret values
// are never part of it.
type connector struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	DisplayName      string            `json:"display_name"`
	Slug             string            `json:"slug"`
	Kind             string            `json:"kind"`
	MCPURL           string            `json:"mcp_url"`
	ExpectedIssuer   string            `json:"expected_issuer"`
	Provider         string            `json:"provider"`
	Status           string            `json:"status"`
	CredentialSource string            `json:"credential_source"`
	CredentialRef    string            `json:"credential_ref"`
	AccountModel     string            `json:"account_model"`
	Config           map[string]any    `json:"config"`
	HTTPAPI          *contract.HTTPAPI `json:"http_api"`
	Capabilities     []struct {
		Name string `json:"name"`
	} `json:"capabilities"`
}

var connectorsGroup = commandGroup{
	name: "connectors",
	commands: []groupCommand{
		{name: "create", summary: "Create a data connector"},
		{name: "test", summary: "Test a connector"},
		{name: "list", summary: "List connectors"},
		{name: "get", summary: "Get a connector by name or ID"},
		{name: "update", summary: "Update declared connector capabilities"},
		{name: "connect", summary: "Connect a connector (OAuth)"},
		{name: "reconnect", summary: "Reconnect a connector"},
		{name: "enable", summary: "Enable a suspended connector"},
		{name: "disable", summary: "Disable (suspend) a connector"},
		{name: "delete", summary: "Delete a connector"},
		{name: "manifests", summary: "Manage connector tool manifests"},
		{name: "templates", summary: "List connector templates"},
	},
	aliases: map[string]string{"tools": "manifests"},
}

// usageConnectors is the kei help entry for kei connectors.
var usageConnectors = registerUsage(usageAreaConnectors, 10, "kei connectors create --workspace WORKSPACE [--allow-group GROUP]... [--capabilities A,B] [--yes] | test NAME [--workspace WORKSPACE] | list --workspace WORKSPACE | get|connect|reconnect|enable|disable|delete CONNECTOR --workspace WORKSPACE | update CONNECTOR --workspace WORKSPACE [--capabilities A,B|--add-capabilities A,B|--remove-capabilities A,B] --yes", "manage workspace connectors")

// usageConnectorsConnect is the kei help entry for the per-user OAuth
// connector connect flow.
var usageConnectorsConnect = registerUsage(usageAreaConnectors, 20, "kei connectors connect CONNECTOR --workspace WORKSPACE [--no-browser]", "connect a per-user OAuth connector")

func runConnectorsCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := connectorsGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "create":
		return runConnectorsCreate(rest, stdout, stderr, stdin, client, store)
	case "test":
		return runConnectorsTest(rest, stdout, stderr, client, store)
	case "list":
		return runConnectorsList(rest, stdout, stderr, client, store)
	case "get":
		return runConnectorsGet(rest, stdout, stderr, client, store)
	case "update":
		return runConnectorsUpdate(rest, stdout, stderr, client, store)
	case "connect":
		return runConnectorsConnect(rest, stdout, stderr, client, store)
	case "reconnect":
		return runConnectorsReconnect(rest, stdout, stderr, stdin, client, store)
	case "enable":
		return runConnectorsSetStatus(connectorEnable, rest, stdout, stderr, stdin, client, store)
	case "disable":
		return runConnectorsSetStatus(connectorDisable, rest, stdout, stderr, stdin, client, store)
	case "delete":
		return runConnectorsDelete(rest, stdout, stderr, client, store)
	case "manifests", "tools":
		return runConnectorsManifests(rest, stdout, stderr, stdin, client, store)
	case "templates":
		return runConnectorsTemplates(rest, stdout, stderr, client, store)
	default:
		panic("unexpected subcommand: " + sub)
	}
}

// parseConnectorLeaf is like parseLeaf but also extracts a leading or trailing
// positional connector ID. It returns the ID and handles -h (exit 0, stdout)
// and parse errors (exit 2, stderr).
func parseConnectorLeaf(lc leafCommand, args []string) (id string, code int, ok bool) {
	// Try a leading positional connector ID (e.g. "get myid --workspace ws").
	rest := args
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		id = rest[0]
		rest = rest[1:]
	}
	code, ok = parseLeaf(lc, rest)
	if !ok {
		return "", code, false
	}
	// If no leading ID, take the first positional arg (e.g. "get --workspace ws myid").
	if id == "" && lc.fs.NArg() > 0 {
		id = lc.fs.Arg(0)
	}
	// Reject extra positional args.
	expected := 0
	if id != "" {
		expected = 1
	}
	if lc.fs.NArg() > expected {
		fmt.Fprintf(lc.stderr, "%s: unexpected argument %q\n", lc, lc.fs.Arg(expected))
		return "", 2, false
	}
	return id, 0, true
}

func requireConnectorWorkspace(command, workspace string, stderr io.Writer) (workspaceSelection, bool) {
	sel, err := selectWorkspace(workspace, keiWebURL())
	if err != nil {
		fmt.Fprintf(stderr, "connectors %s: %v\n", command, err)
		return workspaceSelection{}, false
	}
	if sel.fromIDEnv {
		fmt.Fprintln(stderr, deprecationNote)
	}
	return sel, true
}

// requireConnectorArg checks that a connector name or ID was given. A name is
// resolved within the workspace once the session is open (resolveConnectorArg).
func requireConnectorArg(command, arg string, stderr io.Writer) bool {
	if arg == "" {
		fmt.Fprintf(stderr, "connectors %s requires a connector name or ID\n", command)
		return false
	}
	return true
}

// resolveConnectorArg turns a connector name or ID into the connector's ID,
// printing a terminal-safe error when it cannot.
func resolveConnectorArg(command string, s *connectorSession, arg string, stderr io.Writer) (string, bool) {
	id, err := resolveConnectorID(s, arg)
	if err != nil {
		fmt.Fprintf(stderr, "connectors %s: %s\n", command, terminalSafe(err.Error()))
		return "", false
	}
	return id, true
}

// connectorSession is a logged-in CLI call scoped to one workspace.
type connectorSession struct {
	client      *http.Client
	baseURL     string
	token       string
	orgID       string
	workspaceID string
}

func openConnectorSession(command string, sel workspaceSelection, stderr io.Writer, client *http.Client, store credentialStore) (*connectorSession, bool) {
	baseURL, token, ok := loadCLIWebTokenAndBaseURL(store, stderr)
	if !ok {
		return nil, false
	}
	session, err := newConnectorSession(client, baseURL, token, sel)
	if err != nil {
		fmt.Fprintf(stderr, "connectors %s: %v\n", command, err)
		return nil, false
	}
	return session, true
}

// do sends one request to /api/v1/data-connectors<path>.
func (s *connectorSession) do(method, path string, body any) ([]byte, error) {
	return s.doPath(method, "/api/v1/data-connectors"+path, body)
}

// doCtx sends one request like do, but binds it to ctx so an interrupt
// cancels the in-flight request (HAI-1483).
func (s *connectorSession) doCtx(ctx context.Context, method, path string, body any) ([]byte, error) {
	return s.doPathWithQueryCtx(ctx, method, "/api/v1/data-connectors"+path, nil, body)
}

// doPath sends one workspace-scoped request and returns the response body, or
// an error carrying the console's message and HTTP status.
func (s *connectorSession) doPath(method, path string, body any) ([]byte, error) {
	return s.doPathWithQuery(method, path, nil, body)
}

func (s *connectorSession) doPathWithQuery(method, path string, extraQuery url.Values, body any) ([]byte, error) {
	return s.doPathWithQueryCtx(context.Background(), method, path, extraQuery, body)
}

func (s *connectorSession) doPathWithQueryCtx(ctx context.Context, method, path string, extraQuery url.Values, body any) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	query := url.Values{"workspace_id": {s.workspaceID}}
	for key, values := range extraQuery {
		for _, value := range values {
			query.Add(key, value)
		}
	}
	endpoint := s.baseURL + path + "?" + query.Encode()
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	payload, err := readResponse(resp.Body, 4<<20)
	if err != nil {
		return nil, err
	}
	if err := checkHTMLFallthrough(resp, payload); err != nil {
		return nil, withCLIUpgradeHint(s.client, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		statusErr := &connectorStatusError{StatusCode: resp.StatusCode, message: connectorErrorMessage(payload)}
		return nil, withCLIUpgradeHint(s.client, statusErr)
	}
	return payload, nil
}

// connectorStatusError is a non-2xx answer from the console: the catalog's
// message and the HTTP status.
type connectorStatusError struct {
	StatusCode int
	message    string
}

func (e *connectorStatusError) Error() string {
	return fmt.Sprintf("%s (HTTP %d)", e.message, e.StatusCode)
}

func connectorErrorMessage(payload []byte) string {
	return apiErrorMessage(payload)
}

// connectorState is the connection state shown to an admin.
func connectorState(status string) string {
	switch status {
	case string(contract.StatusActive):
		return "connected"
	case string(contract.StatusFailed):
		return "needs reconnect"
	default:
		return status
	}
}

func runConnectorsList(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("connectors", "list", "List data connectors", stdout, stderr)
	workspace := workspaceFlag(lc.fs)
	jsonOutput := lc.fs.Bool("json", false, "output as JSON")
	withManifests := lc.fs.Bool("manifests", false, "also show each mcp connector's tool-manifest status (one request per mcp connector)")
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	ws, ok := requireConnectorWorkspace("list", *workspace, stderr)
	if !ok {
		return 2
	}
	session, ok := openConnectorSession("list", ws, stderr, client, store)
	if !ok {
		return 1
	}
	payload, err := session.do(http.MethodGet, "", nil)
	if err != nil {
		fmt.Fprintf(stderr, "connectors list: %v\n", err)
		return 1
	}
	if *jsonOutput {
		_, _ = stdout.Write(payload)
		return 0
	}
	var connectors []connector
	if err := json.Unmarshal(payload, &connectors); err != nil {
		fmt.Fprintf(stderr, "connectors list: decode response: %v\n", err)
		return 1
	}
	if len(connectors) == 0 {
		fmt.Fprintln(stdout, "No connectors found.")
		return 0
	}
	table := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	header := "ID\tNAME\tSLUG\tKIND\tPROVIDER\tSTATE\tACCOUNT MODEL\tMCP URL"
	if *withManifests {
		header += "\tMANIFEST"
	}
	fmt.Fprintln(table, header)
	for _, c := range connectors {
		label := c.DisplayName
		if label == "" {
			label = c.Name
		}
		row := safeSprintf("%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s", c.ID, label, orDash(c.Slug), orDash(c.Kind), c.Provider, connectorState(c.Status), orDash(c.AccountModel), orDash(c.MCPURL))
		if *withManifests {
			status := "-"
			if c.Kind == connectorKindMCP {
				status = "unavailable"
				if _, manifests, err := session.toolManifests(c.ID); err == nil {
					status = manifestStatusColumn(manifests)
				}
			}
			row += "\t" + status
		}
		fmt.Fprintln(table, row)
	}
	_ = table.Flush()
	return 0
}

func runConnectorsGet(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("connectors", "get", "Get a connector by ID", stdout, stderr).WithArgs("NAME")
	workspace := workspaceFlag(lc.fs)
	jsonOutput := lc.fs.Bool("json", false, "output as JSON")
	id, rc, ok := parseConnectorLeaf(lc, args)
	if !ok {
		return rc
	}
	ws, ok := requireConnectorWorkspace("get", *workspace, stderr)
	if !ok || !requireConnectorArg("get", id, stderr) {
		return 2
	}
	session, ok := openConnectorSession("get", ws, stderr, client, store)
	if !ok {
		return 1
	}
	if id, ok = resolveConnectorArg("get", session, id, stderr); !ok {
		return 1
	}
	payload, err := session.do(http.MethodGet, "/"+url.PathEscape(id), nil)
	if err != nil {
		fmt.Fprintf(stderr, "connectors get: %v\n", err)
		return 1
	}
	if *jsonOutput {
		_, _ = stdout.Write(payload)
		return 0
	}
	var c connector
	if err := json.Unmarshal(payload, &c); err != nil {
		fmt.Fprintf(stderr, "connectors get: decode response: %v\n", err)
		return 1
	}
	credential := c.CredentialSource
	if c.AccountModel != "" {
		credential += " (" + c.AccountModel + ")"
	}
	safeFprintf(stdout, "ID:          %s\nName:        %s\n", c.ID, c.Name)
	if c.DisplayName != "" {
		safeFprintf(stdout, "Label:       %s\n", c.DisplayName)
	}
	if c.Slug != "" {
		safeFprintf(stdout, "Slug:        %s\n", c.Slug)
	}
	if c.Kind != "" {
		safeFprintf(stdout, "Kind:        %s\n", c.Kind)
	}
	safeFprintf(stdout, "Provider:    %s\nState:       %s (%s)\nCredential:  %s\n", c.Provider, connectorState(c.Status), c.Status, credential)
	if c.MCPURL != "" {
		safeFprintf(stdout, "MCP URL:     %s\n", c.MCPURL)
	}
	if c.ExpectedIssuer != "" {
		safeFprintf(stdout, "Issuer:      %s\n", c.ExpectedIssuer)
	}
	if c.Kind == connectorKindMCP {
		status := "unavailable"
		if _, manifests, err := session.toolManifests(c.ID); err == nil {
			status = manifestStatus(manifests)
		}
		safeFprintf(stdout, "Manifest:    %s\n", status)
	}
	if len(c.Capabilities) > 0 {
		names := make([]string, len(c.Capabilities))
		for i, capability := range c.Capabilities {
			names[i] = capability.Name
		}
		safeFprintf(stdout, "Capabilities: %s\n", strings.Join(names, ", "))
	}
	if c.CredentialSource == string(contract.CredentialSourceOpaqueRef) && c.CredentialRef != "" {
		safeFprintf(stdout, "Secret ref:  %s\n", c.CredentialRef)
	}
	if c.HTTPAPI != nil {
		printHTTPAPI(stdout, c.HTTPAPI)
	}
	if c.CredentialSource == string(contract.CredentialSourceOpaqueRef) {
		if secrets, err := session.do(http.MethodGet, "/"+url.PathEscape(id)+"/secrets", nil); err == nil {
			var list struct {
				Secrets []secretStatus `json:"secrets"`
			}
			if json.Unmarshal(secrets, &list) == nil {
				for _, secret := range list.Secrets {
					safeFprintf(stdout, "Secret:      %s\n", describeSecretStatus(secret))
				}
				// Like the console, a catalog provider's secret field shows
				// even before its first delivery (HAI-493).
				if field, ok := catalogSecretFieldForGet(session, contract.Provider(c.Provider)); ok &&
					!slices.ContainsFunc(list.Secrets, func(s secretStatus) bool { return s.Field == field.Name }) {
					safeFprintf(stdout, "Secret:      %s\n", describeSecretStatus(secretStatus{Field: field.Name}))
				}
			}
		}
	}
	if len(c.Config) > 0 {
		fmt.Fprintln(stdout, "Config:")
		keys := make([]string, 0, len(c.Config))
		for key := range c.Config {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			safeFprintf(stdout, "  %s: %v\n", key, c.Config[key])
		}
	}
	return 0
}

func runConnectorsConnect(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("connectors", "connect", "Connect a connector (OAuth)", stdout, stderr).WithArgs("NAME")
	workspace := workspaceFlag(lc.fs)
	noBrowser := lc.fs.Bool("no-browser", false, "print the auth URL without opening a browser")
	id, rc, ok := parseConnectorLeaf(lc, args)
	if !ok {
		return rc
	}
	ws, ok := requireConnectorWorkspace("connect", *workspace, stderr)
	if !ok || !requireConnectorArg("connect", id, stderr) {
		return 2
	}
	workspaceSet := false
	lc.fs.Visit(func(f *flag.Flag) {
		if f.Name == "workspace" {
			workspaceSet = true
		}
	})
	session, ok := openConnectorSession("connect", ws, stderr, client, store)
	if !ok {
		return 1
	}
	if id, ok = resolveConnectorArg("connect", session, id, stderr); !ok {
		return 1
	}
	fail := func(err error) int {
		var status *connectorStatusError
		if errors.As(err, &status) && status.StatusCode == http.StatusForbidden {
			err = fmt.Errorf("%w; ask an admin to allow your group, e.g. kei policy create --group <group> --allow connector:%s --workspace %s", err, id, ws.value)
		}
		fmt.Fprintf(stderr, "connectors connect: %v\n", err)
		return 1
	}

	payload, err := session.do(http.MethodGet, "/"+url.PathEscape(id), nil)
	if err != nil {
		return fail(err)
	}
	var current connector
	if err := json.Unmarshal(payload, &current); err != nil {
		return fail(fmt.Errorf("decode connector: %w", err))
	}
	capabilities := make([]string, 0, len(current.Capabilities))
	for _, capability := range current.Capabilities {
		capabilities = append(capabilities, capability.Name)
	}
	var connectBody any
	if len(capabilities) > 0 {
		connectBody = struct {
			Capabilities []string `json:"capabilities"`
		}{Capabilities: capabilities}
	}
	payload, err = session.do(http.MethodPost, "/"+url.PathEscape(id)+":connect", connectBody)
	if err != nil {
		return fail(err)
	}
	var startResult struct {
		AuthURL  string `json:"auth_url"`
		Provider string `json:"provider"`
		Status   string `json:"status"`
		Scope    string `json:"scope"`
	}
	if err := json.Unmarshal(payload, &startResult); err != nil {
		return fail(fmt.Errorf("decode response: %w", err))
	}

	if startResult.AuthURL == "" && startResult.Status == "connected" {
		fmt.Fprintf(stdout, "Connector %s already has the required OAuth scopes", id)
		if startResult.Scope != "" {
			safeFprintf(stdout, ": %s", startResult.Scope)
		}
		fmt.Fprintln(stdout, ".")
		return 0
	}
	if startResult.AuthURL == "" {
		return fail(errors.New("connect response did not include an auth URL or connected status"))
	}
	fmt.Fprintf(stdout, "Connect your account for connector %s.\n", id)
	presentConsentURL(stdout, startResult.AuthURL, *noBrowser)
	fmt.Fprintf(stderr, "Waiting for you to approve in the browser... (waits up to %s; run the same command again to retry)\n", connectWaitHint(connectPollMaxDuration))

	deadline := time.Now().Add(connectPollMaxDuration)
	pollPath := "/" + url.PathEscape(id) + ":connect"
	// The context is canceled by SIGINT or SIGTERM; stop() restores default
	// handling so a second signal kills the command the normal way.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// On interrupt: restore default handling first so a second signal kills
	// the command the normal way, then explain what happened. The wording
	// makes no claim about whether the user approved: they may have clicked
	// through just before interrupting. The retry command sits alone on the
	// last line, indented, no full stop, so it survives pasting (HAI-1483).
	stopped := func() int {
		stop()
		retry := connectRetryCommand(id, ws.value, workspaceSet, *noBrowser)
		return fail(fmt.Errorf("stopped before Kei saw your approval.\nTo check or try again, run the command below. If you already approved, it reports connected straight away and you can ignore the new link.\n  %s", retry))
	}
	// The first poll's value is the baseline: it is the user's OAuth
	// connection status when the command started, which is not news
	// (HAI-1483). It is a different field from the connector resource status
	// and must not be compared against it.
	lastStatus := ""
	baselined := false
	for {
		payload, err := session.doCtx(ctx, http.MethodGet, pollPath, nil)
		if err != nil {
			if ctx.Err() != nil {
				return stopped()
			}
			// The poll itself failed (network timeout, connection reset, a
			// 401 or 403). Kei could not confirm the approval either way, and
			// the user may already have approved. The console's own message
			// comes first — a "run kei login" hint must not be hidden by the
			// retry command (HAI-1483).
			retry := connectRetryCommand(id, ws.value, workspaceSet, *noBrowser)
			return fail(fmt.Errorf("%v\nKei could not confirm your approval. To check or try again, run the command below. If you already approved, it reports connected straight away and you can ignore the new link.\n  %s", err, retry))
		}
		var pollResult struct {
			Status       string `json:"status"`
			Scope        string `json:"scope,omitempty"`
			AccountEmail string `json:"account_email,omitempty"`
		}
		if err := json.Unmarshal(payload, &pollResult); err != nil {
			return fail(fmt.Errorf("decode poll response: %w", err))
		}

		if pollResult.Status == "connected" {
			parts := []string{fmt.Sprintf("Status: %s", pollResult.Status)}
			if pollResult.Scope != "" {
				parts = append(parts, fmt.Sprintf("Scopes: %s", pollResult.Scope))
			}
			if pollResult.AccountEmail != "" {
				parts = append(parts, fmt.Sprintf("Account: %s", pollResult.AccountEmail))
			}
			safeFprintln(stdout, strings.Join(parts, " | "))
			return 0
		}

		if time.Now().After(deadline) {
			retry := connectRetryCommand(id, ws.value, workspaceSet, *noBrowser)
			return fail(fmt.Errorf("Kei saw no approval within %s. To try again, run:\n  %s", connectWaitHint(connectPollMaxDuration), retry))
		}
		// A status line per poll drowned the one thing the user had to do
		// (HAI-1483). Print only a change from the first poll, and on stderr
		// so stdout stays machine-readable.
		if !baselined {
			baselined = true
			lastStatus = pollResult.Status
		} else if pollResult.Status != lastStatus {
			lastStatus = pollResult.Status
			_, _ = safeFprintf(stderr, "Status: %s\n", pollResult.Status)
		}
		if !connectWait(ctx, connectPollInterval) {
			// Interrupted between polls: same wording and second-signal
			// handling as an interrupt during a poll request.
			return stopped()
		}
	}
}

func runConnectorsReconnect(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("connectors", "reconnect", "Reconnect a connector", stdout, stderr).WithArgs("NAME")
	workspace := workspaceFlag(lc.fs)
	noBrowser := lc.fs.Bool("no-browser", false, "print the consent URL without opening a browser")
	keepSecret := lc.fs.Bool("keep-secret", false, "reactivate a shared-secret connector without replacing its secret")
	secretFile := lc.fs.String("secret-file", "", "read the replacement secret from this file instead of the prompt or stdin (use it for a multi-line value such as a Snowflake key pair); never pass a secret as a flag")
	id, rc, ok := parseConnectorLeaf(lc, args)
	if !ok {
		return rc
	}
	ws, ok := requireConnectorWorkspace("reconnect", *workspace, stderr)
	if !ok || !requireConnectorArg("reconnect", id, stderr) {
		return 2
	}
	if *keepSecret && *secretFile != "" {
		fmt.Fprintln(stderr, "connectors reconnect: --secret-file replaces the secret; it cannot be combined with --keep-secret")
		return 2
	}
	session, ok := openConnectorSession("reconnect", ws, stderr, client, store)
	if !ok {
		return 1
	}
	if id, ok = resolveConnectorArg("reconnect", session, id, stderr); !ok {
		return 1
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "connectors reconnect: %v\n", err)
		return 1
	}
	payload, err := session.do(http.MethodGet, "/"+url.PathEscape(id), nil)
	if err != nil {
		return fail(err)
	}
	var current connector
	if err := json.Unmarshal(payload, &current); err != nil {
		return fail(fmt.Errorf("decode connector: %w", err))
	}
	if current.CredentialSource == string(contract.CredentialSourceOAuth) && current.AccountModel == string(contract.AccountModelPerUser) {
		return fail(fmt.Errorf("this is a per-user connector; connect your own account with: kei connectors connect %s --workspace %s", id, ws.value))
	}

	// A shared-secret connector reconnects with a replacement secret: a new
	// generation, sealed and delivered like the first (HAI-262). A provider
	// the CLI knows only from the catalog (postgres, mysql, mssql, snowflake:
	// HAI-493) takes its secret field from the catalog's setup schema.
	provider := contract.Provider(current.Provider)
	opaqueRef := current.CredentialSource == string(contract.CredentialSourceOpaqueRef)
	field, hasSecret := connectorSecretField(provider, contract.AccountModel(current.AccountModel))
	if opaqueRef && catalogSourcedProvider(provider) && !*keepSecret {
		if field, err = session.catalogSecretField(provider); err != nil {
			return fail(fmt.Errorf("%w; to reactivate without replacing the secret, pass --keep-secret", err))
		}
		hasSecret = true
	}
	if *secretFile != "" && (!opaqueRef || !hasSecret) {
		return fail(errors.New("--secret-file applies only to a connector with a secret field"))
	}
	if opaqueRef && hasSecret && !*keepSecret {
		secret, err := readConnectorSecret(field, *secretFile, bufio.NewReader(stdin), stdin, stdout)
		if err != nil {
			return fail(err)
		}
		request, err := session.sealForWorkspace(field.Name, secret)
		if err != nil {
			return fail(err)
		}
		status, err := session.setSecret(id, request)
		if err != nil {
			return fail(fmt.Errorf("set secret %q: %w", field.Name, err))
		}
		safeFprintf(stdout, "Secret %q sealed and queued for delivery (generation %d).\n", field.Name, status.Generation)
		if current.Status == string(contract.StatusPending) {
			fmt.Fprintf(stdout, "Connector %s becomes connected when the runtime stores the secret.\n", id)
			return 0
		}
	}

	payload, err = session.do(http.MethodPost, "/"+url.PathEscape(id)+":reconnect", nil)
	if err != nil {
		return fail(err)
	}
	var result struct {
		AuthURL string `json:"auth_url"`
		Status  string `json:"status"`
	}
	if err := json.Unmarshal(payload, &result); err != nil {
		return fail(fmt.Errorf("decode response: %w", err))
	}
	if result.AuthURL != "" {
		fmt.Fprintf(stdout, "Connect the shared account for connector %s.\n", id)
		presentConsentURL(stdout, result.AuthURL, *noBrowser)
		return 0
	}
	safeFprintf(stdout, "Connector %s is %s (%s).\n", id, connectorState(result.Status), result.Status)
	return 0
}

func runConnectorsDelete(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("connectors", "delete", "Delete a connector", stdout, stderr).WithArgs("NAME")
	workspace := workspaceFlag(lc.fs)
	yes := lc.fs.Bool("yes", false, "confirm deletion")
	id, rc, ok := parseConnectorLeaf(lc, args)
	if !ok {
		return rc
	}
	ws, ok := requireConnectorWorkspace("delete", *workspace, stderr)
	if !ok || !requireConnectorArg("delete", id, stderr) {
		return 2
	}
	if !*yes {
		fmt.Fprintln(stderr, "connectors delete revokes the connector for every agent and user; pass --yes to confirm")
		return 2
	}
	session, ok := openConnectorSession("delete", ws, stderr, client, store)
	if !ok {
		return 1
	}
	if id, ok = resolveConnectorArg("delete", session, id, stderr); !ok {
		return 1
	}
	if _, err := session.do(http.MethodDelete, "/"+url.PathEscape(id), nil); err != nil {
		fmt.Fprintf(stderr, "connectors delete: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Connector %s revoked; every invocation now denies.\n", id)
	return 0
}

func runConnectorsTest(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("connectors", "test", "Test a connector", stdout, stderr).WithArgs("NAME")
	workspace := workspaceFlag(lc.fs)
	id, rc, ok := parseConnectorLeaf(lc, args)
	if !ok {
		return rc
	}
	if id == "" {
		fmt.Fprintln(stderr, "connectors test requires a connector name or ID")
		return 2
	}
	ws, ok := requireConnectorWorkspace("test", *workspace, stderr)
	if !ok {
		return 2
	}
	session, ok := openConnectorSession("test", ws, stderr, client, store)
	if !ok {
		return 1
	}
	resolved, ok := resolveConnectorArg("test", session, id, stderr)
	if !ok {
		return 1
	}
	connectorBody, err := session.do(http.MethodGet, "/"+url.PathEscape(resolved), nil)
	if err != nil {
		fmt.Fprintln(stdout, "Decision: deny\nReason: connector lookup unavailable")
		return 0
	}
	var target connector
	if err := json.Unmarshal(connectorBody, &target); err != nil || len(target.Capabilities) == 0 {
		fmt.Fprintln(stdout, "Decision: no_match\nReason: connector has no testable capability")
		return 0
	}
	principal, err := userPrincipalFromCLIToken(session.token)
	if err != nil {
		fmt.Fprintln(stdout, "Decision: deny\nReason: calling user is unavailable in the login token")
		return 0
	}
	orgID, err := organizationIDFromCLIToken(session.token)
	if err != nil {
		fmt.Fprintln(stdout, "Decision: deny\nReason: organization is unavailable in the login token")
		return 0
	}
	testRequest := map[string]string{"as": principal, "target": "connector:" + resolved}
	api := &apiSession{client: session.client, baseURL: session.baseURL, token: session.token, orgID: orgID}
	var result struct {
		Decision   string  `json:"decision"`
		DecidedBy  string  `json:"decided_by"`
		ReasonCode *string `json:"reason_code"`
		Hint       *string `json:"hint"`
	}
	_, body, err := api.do(http.MethodPost, "/api/v1/organizations/"+url.PathEscape(orgID)+"/workspaces/"+url.PathEscape(session.workspaceID)+"/policies:test", nil, testRequest)
	if err != nil {
		fmt.Fprintln(stdout, "Decision: deny\nReason: smoke test unavailable")
		return 0
	}
	if err := json.Unmarshal(body, &result); err != nil {
		fmt.Fprintf(stdout, "Smoke test unavailable: deny (invalid test response)\n")
		return 0
	}
	reason := "no matching policy"
	switch {
	case result.ReasonCode != nil && *result.ReasonCode != "":
		reason = *result.ReasonCode
	case result.Hint != nil && *result.Hint != "":
		reason = *result.Hint
	case result.DecidedBy != "":
		reason = "decided by policy " + result.DecidedBy
	}
	safeFprintf(stdout, "Capability: %s\nDecision: %s\nReason: %s\n", target.Capabilities[0].Name, result.Decision, reason)
	return 0
}

// setupValues collects repeated --set name=value flags.
type setupValues map[string]string

func (s setupValues) String() string { return "" }

func (s setupValues) Set(value string) error {
	name, raw, ok := strings.Cut(value, "=")
	if !ok || strings.TrimSpace(name) == "" {
		return errors.New("--set takes name=value")
	}
	s[strings.TrimSpace(name)] = raw
	return nil
}

// defaultConnectorAllowGroup is the subject `connectors create` permits when
// no --allow-group is given. It is a built-in autogroup, not a seeded
// workspace group, so it exists in every workspace (ADR-049).
const defaultConnectorAllowGroup = "autogroup:member"

// defaultAccessConfirmText is the confirmation `connectors create` shows when
// it will add the default permit for defaultConnectorAllowGroup.
func defaultAccessConfirmText(connectorName string) string {
	return "Create connector " + connectorName + "? This will allow " + defaultConnectorAllowGroup + " (everyone in the workspace) to use it."
}

// connectorAllowPrincipal returns the policy principal pattern for an
// --allow-group value: autogroups as they are, anything else as a group.
func connectorAllowPrincipal(groupName string) string {
	if strings.HasPrefix(groupName, "autogroup:") {
		return groupName
	}
	return "group:" + groupName
}

type repeatedStrings []string

func (s *repeatedStrings) String() string { return strings.Join(*s, ",") }
func (s *repeatedStrings) Set(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return errors.New("value cannot be empty")
	}
	*s = append(*s, value)
	return nil
}

func runConnectorsCreate(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("connectors", "create", "Create a data connector", stdout, stderr)
	workspace := workspaceFlag(lc.fs)
	providerFlag := lc.fs.String("provider", "", "provider: gmail, google_drive, linear, github, tito, notion, skills_repo, http_api, or a database provider the catalog lists: postgres, mysql, mssql (or --template for a catalog template such as an MCP server)")
	name := lc.fs.String("name", "", "connector name (letters, digits, and . _ : / -)")
	accountModelFlag := lc.fs.String("account-model", "", "OAuth account model: per_user, shared, or domain_delegation (gmail, google_drive); skills_repo takes per_user, or --credential-ref instead; database providers (postgres, mysql, mssql) take shared only; cannot be combined with --template")
	values := setupValues{}
	lc.fs.Var(values, "set", "non-secret setup field as name=value (repeatable)")
	credentialRef := lc.fs.String("credential-ref", "", "existing secret-manager reference for the provider's secret field")
	secretFile := lc.fs.String("secret-file", "", "read the provider's secret field (a database provider's read-only DSN) from this file instead of the prompt or stdin; never pass a secret as a flag")
	capabilitiesFlag := lc.fs.String("capabilities", "", "comma-separated capabilities (default: the provider's read capabilities)")
	var allowGroups repeatedStrings
	lc.fs.Var(&allowGroups, "allow-group", "group name to allow (repeatable; defaults to autogroup:member, everyone in the workspace)")
	noDefaultAccess := lc.fs.Bool("no-default-access", false, "skip the default autogroup:member allow policy")
	yes := lc.fs.Bool("yes", false, "confirm without prompting")
	httpAPI := registerHTTPAPIFlags(lc.fs)
	fromTemplate := registerTemplateCreateFlags(lc.fs)
	jsonOutput := lc.fs.Bool("json", false, "output as JSON")
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	ws, ok := requireConnectorWorkspace("create", *workspace, stderr)
	if !ok {
		return 2
	}
	if !checkCreateFlagPaths(lc.fs, stderr) {
		return 2
	}
	if *noDefaultAccess && len(allowGroups) > 0 {
		fmt.Fprintln(stderr, "connectors create: --allow-group cannot be combined with --no-default-access")
		return 2
	}
	defaultAccess := len(allowGroups) == 0 && !*noDefaultAccess
	if defaultAccess {
		allowGroups = []string{defaultConnectorAllowGroup}
	}
	if *fromTemplate.template != "" {
		return runConnectorsCreateFromTemplate(fromTemplate, *name, ws, splitList(*capabilitiesFlag), allowGroups, defaultAccess, *noDefaultAccess, *yes, stdin, *jsonOutput, stdout, stderr, client, store)
	}
	provider := contract.Provider(*providerFlag)
	if !slices.Contains(offeredConnectorProviders, provider) {
		if provider == "" {
			fmt.Fprintf(stderr, "connectors create: --provider must be one of %s\n", offeredProviderNames())
			return 2
		}
		// Any other provider is set up from the catalog's connector-providers
		// listing (HAI-493), never from a list in this CLI.
		return runConnectorsCreateFromCatalog(catalogConnectorCreate{
			provider: provider, name: *name, accountModel: contract.AccountModel(*accountModelFlag),
			values: values, credentialRef: *credentialRef, secretFile: *secretFile,
			capabilities: splitList(*capabilitiesFlag), httpAPI: httpAPI, ws: ws,
			access: connectorCreateAccess{allowGroups: allowGroups, defaultAccess: defaultAccess, noDefaultAccess: *noDefaultAccess},
			yes:    *yes, jsonOutput: *jsonOutput,
		}, stdout, stderr, stdin, client, store)
	}
	if *name == "" {
		fmt.Fprintln(stderr, "connectors create requires --name")
		return 2
	}
	if !httpAPI.check(provider, stderr) {
		return 2
	}
	baseURL, token, ok := loadCLIWebTokenAndBaseURL(store, stderr)
	if !ok {
		return 1
	}

	interactive := isTerminalReader(stdin)
	reader := bufio.NewReader(stdin)
	fail := func(err error) int {
		fmt.Fprintf(stderr, "connectors create: %v\n", err)
		return 1
	}

	model, err := chooseAccountModel(provider, contract.AccountModel(*accountModelFlag), *credentialRef != "", interactive, reader, stdout)
	if err != nil {
		return fail(err)
	}
	schema, _ := setup.SetupSchemaFor(provider)
	fields := schema.FieldsFor(model)
	config, err := collectSetupConfig(provider, fields, values, interactive, reader, stdout)
	if err != nil {
		return fail(err)
	}
	if err := setup.ValidateConfig(provider, model, config); err != nil {
		return fail(err)
	}
	var registration *contract.HTTPAPI
	if provider == contract.ProviderHTTPAPI {
		if registration, err = httpAPI.registration(); err != nil {
			return fail(err)
		}
	}

	// A secret is read (without echo on a terminal) and validated before any
	// request, then sealed to the workspace's runtime keys; plaintext never
	// leaves the CLI.
	secretField, hasSecret := connectorSecretField(provider, model)
	if *secretFile != "" && (!hasSecret || *credentialRef != "") {
		return fail(errors.New("--secret-file applies only to a provider's secret field, without --credential-ref"))
	}
	secret := ""
	if hasSecret && *credentialRef == "" {
		if secret, err = readConnectorSecret(secretField, *secretFile, reader, stdin, stdout); err != nil {
			return fail(err)
		}
	}

	var capabilityNames []string
	if *capabilitiesFlag != "" {
		capabilityNames = splitList(*capabilitiesFlag)
	}
	request, err := buildConnectorCreateRequest(provider, model, *name, config, registration, *credentialRef, capabilityNames)
	if err != nil {
		return fail(err)
	}

	session, err := newConnectorSession(client, baseURL, token, ws)
	if err != nil {
		return fail(err)
	}
	return completeConnectorCreate(session, connectorCreatePlan{
		name: *name, request: request, model: model, secretField: secretField, secret: secret,
		access: connectorCreateAccess{allowGroups: allowGroups, defaultAccess: defaultAccess, noDefaultAccess: *noDefaultAccess},
		ws:     ws, yes: *yes, jsonOutput: *jsonOutput,
	}, stdout, stderr, stdin)
}

func workspaceNameByID(ctx context.Context, client *http.Client, baseURL, token, orgID, workspaceID string) string {
	workspaces, err := listWorkspaces(ctx, client, baseURL, token)
	if err == nil {
		for _, ws := range workspaces {
			if ws.ID == workspaceID {
				return ws.Name
			}
		}
	}
	return workspaceID
}

// resolveConnectorID resolves a connector name or ID within the session's
// workspace. A UUID is returned in canonical form. Otherwise the workspace's
// connectors are listed and the argument must match exactly one connector's
// name, display name or slug; a name several connectors share is an error
// that lists their IDs, so the caller can pick one.
func resolveConnectorID(s *connectorSession, name string) (string, error) {
	if parsed, err := uuid.Parse(name); err == nil {
		return parsed.String(), nil
	}
	body, err := s.do(http.MethodGet, "", nil)
	if err != nil {
		return "", err
	}
	var list []connector
	if err := json.Unmarshal(body, &list); err != nil {
		return "", fmt.Errorf("decode connectors: %w", err)
	}
	var matches []string
	for _, item := range list {
		if item.Name == name || item.DisplayName == name || item.Slug == name {
			// The ID is printed and put in request paths: use it only as a
			// canonical UUID, never as the server sent it.
			parsed, err := uuid.Parse(item.ID)
			if err != nil {
				return "", fmt.Errorf("the connector list returned an invalid connector ID for %q", name)
			}
			if id := parsed.String(); !slices.Contains(matches, id) {
				matches = append(matches, id)
			}
		}
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("connector %q not found in this workspace", name)
	case 1:
		return matches[0], nil
	default:
		return "", fmt.Errorf("%d connectors are named %q in this workspace; use an ID: %s", len(matches), name, strings.Join(matches, ", "))
	}
}

func userPrincipalFromCLIToken(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", errors.New("invalid login token")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", errors.New("invalid login token")
	}
	var claims struct {
		Subject string `json:"sub"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || strings.TrimSpace(claims.Subject) == "" {
		return "", errors.New("user claim missing")
	}
	return "user:" + claims.Subject, nil
}

func resolveConnectorGroupIDs(connectorSession *connectorSession, groupNames []string) (map[string]string, error) {
	resolved := make(map[string]string, len(groupNames))
	if len(groupNames) == 0 {
		return resolved, nil
	}
	api := &apiSession{client: connectorSession.client, baseURL: connectorSession.baseURL, token: connectorSession.token, orgID: connectorSession.orgID}
	_, body, err := api.do(http.MethodGet, "/api/v1/groups", groupsQuery(api, connectorSession.workspaceID), nil)
	if err != nil {
		return nil, err
	}
	var groups []catalogGroup
	if err := json.Unmarshal(body, &groups); err != nil {
		return nil, err
	}
	for _, group := range groups {
		for _, name := range groupNames {
			if group.Name == name {
				resolved[name] = group.ID
			}
		}
	}
	for _, name := range groupNames {
		if strings.HasPrefix(name, "autogroup:") {
			continue // built in; not a workspace group
		}
		if resolved[name] == "" {
			return nil, fmt.Errorf("group %q was not found in this workspace", name)
		}
	}
	return resolved, nil
}

type connectorAllowPolicy struct {
	GroupName string
	Name      string
}

func createConnectorGroupAllows(connectorSession *connectorSession, groupNames []string, connectorID, connectorName, source string, capabilityNames []string) ([]connectorAllowPolicy, error) {
	policies := &policySession{client: connectorSession.client, baseURL: connectorSession.baseURL, token: connectorSession.token, orgID: connectorSession.orgID, workspaceID: connectorSession.workspaceID}
	created := make([]connectorAllowPolicy, 0, len(groupNames)*max(1, len(capabilityNames)))
	for _, groupName := range groupNames {
		targets := capabilityNames
		if len(targets) == 0 {
			targets = []string{""}
		}
		for _, capability := range targets {
			policyName := "Allow " + groupName + " " + connectorName
			dstPattern := "connector:" + connectorID
			selector := &createPolicySelectorV2{ConnectorID: connectorID}
			if capability != "" {
				policyName += " " + capability
				dstPattern = "capability:" + capability
				selector.Source = source
				selector.Capability = capability
			}
			request := createPolicyRequest{Name: policyName, Principal: typedPrincipal(connectorAllowPrincipal(groupName)), Target: typedTarget(dstPattern), Effect: "permit", Action: "permit", Enabled: true, SelectorV2: selector}
			if _, err := policies.do(http.MethodPost, "", request, nil); err != nil {
				return nil, err
			}
			created = append(created, connectorAllowPolicy{GroupName: groupName, Name: policyName})
		}
	}
	return created, nil
}

func offeredProviderNames() string {
	names := make([]string, len(offeredConnectorProviders))
	for i, provider := range offeredConnectorProviders {
		names[i] = string(provider)
	}
	return strings.Join(names, ", ")
}

func isTerminalReader(r io.Reader) bool {
	file, ok := r.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

// chooseAccountModel picks the account model, or none. A provider that offers
// both OAuth and a shared-secret token without an account model (skills_repo)
// takes the shared-secret path when --credential-ref is given and no account
// model is requested.
func chooseAccountModel(provider contract.Provider, requested contract.AccountModel, byCredentialRef, interactive bool, reader *bufio.Reader, stdout io.Writer) (contract.AccountModel, error) {
	allowed := contract.AccountModelsFor(provider)
	if len(allowed) == 0 {
		if requested != "" {
			return "", fmt.Errorf("provider %q has no account model; do not pass --account-model", provider)
		}
		return "", nil
	}
	if requested == "" && byCredentialRef && offersSharedSecretWithoutAccountModel(provider) {
		return "", nil
	}
	if requested == "" {
		requested = allowed[0]
		if interactive {
			names := make([]string, len(allowed))
			for i, model := range allowed {
				names[i] = string(model)
			}
			requested = contract.AccountModel(promptLine(reader, stdout, "Account model ("+strings.Join(names, ", ")+")", string(allowed[0])))
		}
	}
	if !slices.Contains(allowed, requested) {
		return "", fmt.Errorf("account model %q is not allowed for provider %q", requested, provider)
	}
	return requested, nil
}

func offersSharedSecretWithoutAccountModel(provider contract.Provider) bool {
	schema, ok := setup.SetupSchemaFor(provider)
	return ok && slices.ContainsFunc(schema.Auth, func(auth setup.SetupAuth) bool {
		return auth.CredentialSource == contract.CredentialSourceOpaqueRef && len(auth.AccountModels) == 0
	})
}

// collectSetupConfig builds the non-secret config from --set values, then
// prompts for what is missing: every field on a terminal, and otherwise only
// required fields without a default. Secret fields are never accepted here.
func collectSetupConfig(provider contract.Provider, fields []setup.SetupField, values setupValues, interactive bool, reader *bufio.Reader, stdout io.Writer) (map[string]any, error) {
	byName := map[string]setup.SetupField{}
	for _, field := range fields {
		byName[field.Name] = field
	}
	for name := range values {
		field, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("setup field %q is not defined for provider %q with this account model", name, provider)
		}
		if field.Secret {
			return nil, fmt.Errorf("secret field %q is never accepted as a flag; enter it at the prompt or on stdin, or pass --credential-ref", name)
		}
		if field.Location != setup.SetupLocationConfig {
			return nil, fmt.Errorf("setup field %q is not set with --set; use its own flags", name)
		}
	}
	config := map[string]any{}
	for _, field := range fields {
		if field.Secret || field.Location != setup.SetupLocationConfig {
			continue
		}
		raw, set := values[field.Name]
		if !set && (interactive || (field.Required && field.Default == nil)) {
			raw = promptLine(reader, stdout, field.Label+" ("+field.Name+")", defaultString(field.Default))
			set = raw != ""
		}
		if !set {
			if field.Default != nil {
				config[field.Name] = field.Default
			}
			continue
		}
		value, err := parseSetupValue(field, raw)
		if err != nil {
			return nil, err
		}
		config[field.Name] = value
	}
	return config, nil
}

func defaultString(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case []string:
		return strings.Join(v, ",")
	default:
		return fmt.Sprint(v)
	}
}

func parseSetupValue(field setup.SetupField, raw string) (any, error) {
	switch field.Type {
	case setup.SetupFieldBool:
		value, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("config field %q must be true or false", field.Name)
		}
		return value, nil
	case setup.SetupFieldStringList:
		return splitList(raw), nil
	default:
		return strings.TrimSpace(raw), nil
	}
}

func splitList(raw string) []string {
	var items []string
	for item := range strings.SplitSeq(raw, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

// validateSecretValue checks a secret against its setup field. Errors name the
// field and never include the value.
func validateSecretValue(field setup.SetupField, value string) error {
	invalid := fmt.Errorf("secret field %q is invalid", field.Name)
	if value == "" {
		return fmt.Errorf("secret field %q is required", field.Name)
	}
	if len(value) < field.MinLength || (field.MaxLength > 0 && len(value) > field.MaxLength) {
		return invalid
	}
	if field.Pattern != "" && !regexp.MustCompile(field.Pattern).MatchString(value) {
		return invalid
	}
	if field.Type == setup.SetupFieldServiceAccountJSON {
		var key struct {
			Type        string `json:"type"`
			ClientEmail string `json:"client_email"`
			PrivateKey  string `json:"private_key"`
		}
		if json.Unmarshal([]byte(value), &key) != nil || key.Type != "service_account" || key.ClientEmail == "" || key.PrivateKey == "" {
			return invalid
		}
	}
	return nil
}

// buildConnectorCreateRequest turns validated setup input into the create
// body and runs the catalog's own create check on it (contract.Metadata
// validation plus the setup schema), so an invalid connector never leaves the
// CLI.
func buildConnectorCreateRequest(provider contract.Provider, model contract.AccountModel, name string, config map[string]any, httpAPI *contract.HTTPAPI, credentialRef string, capabilityNames []string) (connectorCreateRequest, error) {
	schema, ok := setup.SetupSchemaFor(provider)
	if !ok || !slices.Contains(offeredConnectorProviders, provider) {
		return connectorCreateRequest{}, fmt.Errorf("provider %q cannot be set up", provider)
	}
	if (provider == contract.ProviderHTTPAPI) != (httpAPI != nil) {
		return connectorCreateRequest{}, errors.New("an http_api registration is required for, and only valid on, provider http_api")
	}
	source, err := credentialSourceFor(schema, model)
	if err != nil {
		return connectorCreateRequest{}, err
	}
	hasSecret := slices.ContainsFunc(schema.FieldsFor(model), func(f setup.SetupField) bool { return f.Secret })
	switch {
	case source == contract.CredentialSourceOAuth && credentialRef != "":
		return connectorCreateRequest{}, errors.New("--credential-ref applies only to a provider's secret field; OAuth connectors have none")
	case source == contract.CredentialSourceOAuth:
		// OAuth tokens are bridge-owned; the reference is unique per connector
		// and never names a secret-manager entry.
		credentialRef = "kei/oauth/" + string(provider) + "/" + uuid.NewString()
	case !hasSecret && credentialRef == "":
		return connectorCreateRequest{}, fmt.Errorf("provider %q needs --credential-ref", provider)
	}
	// An empty reference on a secret-backed connector means the CLI delivers
	// the secret and the catalog assigns the stored name.
	if credentialRef != "" {
		if err := contract.ValidateCredentialRef(credentialRef); err != nil {
			return connectorCreateRequest{}, err
		}
	}

	capabilities, err := connectorCapabilities(provider, httpAPI, capabilityNames)
	if err != nil {
		return connectorCreateRequest{}, err
	}
	scopes := make([]string, len(capabilities))
	var actions []contract.Action
	for i, capability := range capabilities {
		scopes[i] = capability.Name
		if !slices.Contains(actions, capability.Action) {
			actions = append(actions, capability.Action)
		}
	}
	if len(config) == 0 {
		config = nil
	}
	request := connectorCreateRequest{
		Name: name, Provider: provider, CredentialSource: source, CredentialRef: credentialRef,
		AccountModel: model, Scopes: scopes, Resources: []string{}, Capabilities: capabilities, Config: config,
		Policy: connectorPolicy{AllowedActions: actions, AllowedResources: []string{}}, HTTPAPI: httpAPI,
	}
	m := request.contractMetadata(uuid.NewString(), "org", "workspace", "cli")
	if m.CredentialRef == "" {
		m.CredentialRef = "assigned-by-the-catalog"
	}
	if model == contract.AccountModelShared {
		m.Subject = contract.SharedSubject(m.ID)
	}
	if err := setup.ValidateMetadata(m); err != nil {
		return connectorCreateRequest{}, err
	}
	return request, nil
}

func credentialSourceFor(schema setup.SetupSchema, model contract.AccountModel) (contract.CredentialSource, error) {
	for _, auth := range schema.Auth {
		if (model == "" && len(auth.AccountModels) == 0) || slices.Contains(auth.AccountModels, model) {
			return auth.CredentialSource, nil
		}
	}
	return "", fmt.Errorf("account model %q is not allowed for provider %q", model, schema.Provider)
}

// connectorCapabilities returns the named capabilities, or by default the
// provider's read capabilities. An http_api connector's defaults are the contract's capabilities for its allowed
// methods, reads and writes alike: the methods are the admin's explicit choice.
func connectorCapabilities(provider contract.Provider, httpAPI *contract.HTTPAPI, names []string) ([]contract.Capability, error) {
	defined := contract.CapabilitiesFor(provider)
	if len(names) > 0 {
		capabilities := make([]contract.Capability, 0, len(names))
		for _, name := range names {
			i := slices.IndexFunc(defined, func(c contract.Capability) bool { return c.Name == name })
			if i < 0 {
				return nil, fmt.Errorf("capability %q is not defined for provider %q", name, provider)
			}
			capabilities = append(capabilities, defined[i])
		}
		return capabilities, nil
	}
	var capabilities []contract.Capability
	for _, capability := range defined {
		switch {
		case provider == contract.ProviderHTTPAPI:
			if !httpAPIMethodAllowed(httpAPI, capability.Name) {
				continue
			}
		case capability.Action != contract.ActionRead:
			continue
		}
		capabilities = append(capabilities, capability)
	}
	if provider == contract.ProviderHTTPAPI {
		for _, method := range httpAPI.AllowedMethods {
			name := "http." + strings.ToLower(string(method))
			if !slices.ContainsFunc(capabilities, func(c contract.Capability) bool { return c.Name == name }) {
				return nil, fmt.Errorf("HTTP method %s has no capability in this kei's connector contract; upgrade kei", method)
			}
		}
	}
	return capabilities, nil
}

// readSecretField reads a secret without echo on a terminal, or as one line of
// stdin, and validates it against its setup field.
func readSecretField(field setup.SetupField, reader *bufio.Reader, stdin io.Reader, stdout io.Writer) (string, error) {
	secret, err := promptSecret(reader, stdin, stdout, field.Label+": ")
	if err != nil {
		return "", fmt.Errorf("read secret field %q: %w", field.Name, err)
	}
	if err := validateSecretValue(field, secret); err != nil {
		return "", err
	}
	return secret, nil
}

// catalogSourcedProvider reports whether the CLI sets a provider up from the
// catalog (HAI-493) rather than as one of its own offered providers. It is
// decided by offeredConnectorProviders, the list create uses, and not by
// setup.SetupSchemaFor: the connector contracts add setup schemas for catalog
// providers too (postgres since v0.22.0), and that must not reroute them.
func catalogSourcedProvider(provider contract.Provider) bool {
	return !slices.Contains(offeredConnectorProviders, provider)
}

// catalogSecretFieldForGet is the secret field of a provider the CLI knows
// only from the catalog. Offered providers, and any catalog lookup failure,
// report none, so get's output for them is unchanged.
func catalogSecretFieldForGet(session *connectorSession, provider contract.Provider) (setup.SetupField, bool) {
	if !catalogSourcedProvider(provider) {
		return setup.SetupField{}, false
	}
	field, err := session.catalogSecretField(provider)
	return field, err == nil
}

func describeSecretStatus(s secretStatus) string {
	if s.Set && s.DeliveredAt != nil {
		return fmt.Sprintf("%s set (generation %d, delivered %s)", s.Field, s.Generation, *s.DeliveredAt)
	}
	if s.Generation > 0 {
		return fmt.Sprintf("%s pending delivery (generation %d)", s.Field, s.Generation)
	}
	return s.Field + " not set"
}
