package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/google/uuid"
	"golang.org/x/term"
)

// Model profiles are AIP resources in kei-policy-catalog, reached through the
// console's /api/v1 proxy with the CLI bearer:
//
//	organizations/{org}/model-profiles[/{profile_id}]                          org-level profiles
//	organizations/{org}/model-profiles:setDefault                              org default
//	organizations/{org}/workspaces/{ws}/model-profiles[/{profile_id}]          workspace profiles
//	organizations/{org}/workspaces/{ws}/model-profiles/{profile_id}/readiness  provider readiness
//	organizations/{org}/workspaces/{ws}/agents/{agent_id}/model-profile-assignments agent assignments
//	organizations/{org}/credential-store/recipients                            sealing keys
//
// The organization comes from the CLI token; --workspace takes a name or ID.

type modelProfile struct {
	ProfileID                     string   `json:"profile_id"`
	OrgID                         string   `json:"org_id"`
	AgentID                       string   `json:"agent_id,omitempty"`
	AssignedAgentID               string   `json:"assigned_agent_id,omitempty"`
	AssignedAgentIDs              []string `json:"assigned_agent_ids,omitempty"`
	IsWorkspaceDefault            bool     `json:"is_workspace_default"`
	CredentialStoreInstallationID string   `json:"credential_store_installation_id"`
	DisplayName                   string   `json:"display_name"`
	Endpoint                      string   `json:"endpoint"`
	DefaultModel                  string   `json:"default_model"`
	AuthType                      string   `json:"auth_type"`
	CredentialSource              string   `json:"credential_source,omitempty"`
	Status                        string   `json:"status"`
	Version                       int      `json:"version"`
	Generation                    int      `json:"generation"`
	GenerationStatus              string   `json:"generation_status"`
	CreatedAt                     string   `json:"created_at"`
	UpdatedAt                     string   `json:"updated_at"`
}

// createModelProfileRequest is the catalog's create body. An API key travels
// only as KMP1 envelopes sealed to runtime credential-sync keys (Recipients),
// or not at all: SecretRef names a secret the customer already wrote to the
// credential store, and Kei stores only that reference. Exactly one is set.
type createModelProfileRequest struct {
	DisplayName                   string            `json:"display_name"`
	Endpoint                      string            `json:"endpoint"`
	DefaultModel                  string            `json:"default_model"`
	AuthType                      string            `json:"auth_type"`
	AgentID                       string            `json:"agent_id,omitempty"`
	IsWorkspaceDefault            bool              `json:"is_workspace_default,omitempty"`
	CredentialStoreInstallationID string            `json:"credential_store_installation_id,omitempty"`
	Recipients                    []sealedRecipient `json:"recipients,omitempty"`
	SecretRef                     string            `json:"secret_ref,omitempty"`
}

// updateModelProfileRequest is the catalog's PUT body: only supplied fields
// change.
type updateModelProfileRequest struct {
	DisplayName        *string           `json:"display_name,omitempty"`
	Endpoint           *string           `json:"endpoint,omitempty"`
	DefaultModel       *string           `json:"default_model,omitempty"`
	AuthType           *string           `json:"auth_type,omitempty"`
	Recipients         []sealedRecipient `json:"recipients,omitempty"`
	SecretRef          *string           `json:"secret_ref,omitempty"`
	IsWorkspaceDefault *bool             `json:"is_workspace_default,omitempty"`
}

// profileIDRequest is the body of POST model-profiles:setDefault and of PUT
// …/agents/{agent_id}/model-profiles.
type profileIDRequest struct {
	ProfileID string `json:"profile_id"`
}

// modelProfileTestOK is the console's Test-button message
// (kei-console modelProfileTestHandler, POST /api/model-profiles/test).
const modelProfileTestOK = "Configuration is valid; provider credentials will be verified by credential sync."

// modelProfileEndpointRule is the console's and catalog's error sentence for
// an endpoint that fails validateModelProfileEndpoint.
const modelProfileEndpointRule = "endpoint must be an https URL without embedded credentials, query, or fragment"

// validateModelProfileEndpoint applies the console's (and catalog's)
// validateModelProfileEndpoint rules: the URL must parse, have a host, and
// carry no userinfo, query, or fragment, and its scheme must be https. Those
// services also allow http outside production/staging; the CLI only talks to
// the production console, so it treats every endpoint as production. The
// error names the rule that failed and never echoes the URL, whose userinfo
// or query may hold a secret.
func validateModelProfileEndpoint(raw string) error {
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return fmt.Errorf("%s: it is not a valid URL", modelProfileEndpointRule)
	case u.Host == "":
		return fmt.Errorf("%s: it has no host; use a full https:// URL", modelProfileEndpointRule)
	case u.User != nil:
		return fmt.Errorf("%s: it has embedded credentials (user info); send API keys with --auth-type api_key", modelProfileEndpointRule)
	case u.RawQuery != "":
		return fmt.Errorf("%s: it has a query string", modelProfileEndpointRule)
	case u.Fragment != "":
		return fmt.Errorf("%s: it has a fragment", modelProfileEndpointRule)
	case u.Scheme != "https":
		return fmt.Errorf("%s: scheme %q is not https", modelProfileEndpointRule, u.Scheme)
	}
	return nil
}

// secretRefFormats names the reference forms --secret-ref accepts, one per
// credential store backend.
const secretRefFormats = "aws-secrets-manager://REGION/NAME, https://VAULT.vault.azure.net/secrets/NAME[/VERSION], or projects/PROJECT/secrets/NAME[/versions/VERSION]"

// validateSecretRef is a light shape check of --secret-ref: one of the
// backend forms, no whitespace. The catalog is authoritative: it checks the
// reference against the resolved credential store's backend. The error never
// echoes the value, in case a key was pasted by mistake.
func validateSecretRef(ref string) error {
	if ref == "" || len(ref) > 1024 || strings.ContainsAny(ref, " \t\r\n") {
		return fmt.Errorf("--secret-ref must be a secret reference: %s", secretRefFormats)
	}
	switch {
	case strings.HasPrefix(ref, "aws-secrets-manager://"):
	case strings.HasPrefix(ref, "https://") && strings.Contains(ref, ".vault.azure.net/secrets/"):
	case strings.HasPrefix(ref, "projects/") && strings.Contains(ref, "/secrets/"):
	default:
		return fmt.Errorf("--secret-ref must be a secret reference: %s", secretRefFormats)
	}
	return nil
}

// rejectPipedKey fails when stdin carries data alongside --secret-ref: a
// reference profile reads no key, so a piped key is a mistake and must not be
// silently dropped. A terminal is never read.
func rejectPipedKey(stdin io.Reader) error {
	if stdin == nil {
		return nil
	}
	if file, ok := stdin.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		return nil
	}
	line, err := bufio.NewReader(io.LimitReader(stdin, 64<<10)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil
	}
	if strings.TrimSpace(line) != "" {
		return errors.New("--secret-ref reads no API key; do not pipe a key on stdin")
	}
	return nil
}

// withSecretRefHint adds the --secret-ref alternative to a credential store
// error that asks for a credential-sync runtime.
func withSecretRefHint(err error) error {
	var notReady *credentialStoreNotReadyError
	if errors.As(err, &notReady) && notReady.readiness.hasReason(readinessNoSyncRuntime) {
		return fmt.Errorf("%w; or, without credential sync, write the key to your credential store yourself and pass --secret-ref", err)
	}
	return err
}

var modelProfilesGroup = commandGroup{
	name: "model-profiles",
	commands: []groupCommand{
		{name: "list", summary: "List model profiles"},
		{name: "get", summary: "Get a model profile by ID"},
		{name: "create", summary: "Create a model profile"},
		{name: "update", summary: "Update a model profile"},
		{name: "delete", summary: "Delete a model profile"},
		{name: "set-default", summary: "Set the default model profile"},
		{name: "assign", summary: "Assign a model profile to an agent"},
		{name: "unassign", summary: "Unassign a model profile from an agent"},
		{name: "assignment", summary: "List model profile assignments"},
		{name: "set-agent-default", summary: "Set an agent's default model profile"},
		{name: "readiness", summary: "Check model profile readiness"},
		{name: "test", summary: "Test a model profile"},
	},
}

func runModelProfilesCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := modelProfilesGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "list":
		return runModelProfilesList(rest, stdout, stderr, client, store)
	case "get":
		return runModelProfilesGet(rest, stdout, stderr, client, store)
	case "create":
		return runModelProfilesCreate(rest, stdout, stderr, stdin, client, store)
	case "update":
		return runModelProfilesUpdate(rest, stdout, stderr, stdin, client, store)
	case "delete":
		return runModelProfilesDelete(rest, stdout, stderr, client, store)
	case "set-default":
		return runModelProfilesSetDefault(rest, stdout, stderr, client, store)
	case "assign":
		return runModelProfilesAssign(rest, stdout, stderr, client, store)
	case "unassign":
		return runModelProfilesUnassign(rest, stdout, stderr, client, store)
	case "assignment":
		return runModelProfilesAssignment(rest, stdout, stderr, client, store)
	case "set-agent-default":
		return runModelProfilesSetAgentDefault(rest, stdout, stderr, client, store)
	case "readiness":
		return runModelProfilesReadiness(rest, stdout, stderr, client, store)
	case "test":
		return runModelProfilesTest(rest, stdout, stderr, client, store)
	default:
		panic("unexpected subcommand: " + sub)
	}
}

func loadCLIWebTokenAndBaseURL(store credentialStore, stderr io.Writer) (string, string, bool) {
	baseURL, err := normalizedKeiWebURL(keiWebURL())
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return "", "", false
	}
	token, err := store.Load(baseURL)
	if err != nil {
		fmt.Fprintln(stderr, "not logged in; run kei login first")
		return "", "", false
	}
	return baseURL, token, true
}

// orgSession is a logged-in CLI call against the organization bound to the
// CLI token, optionally scoped to one workspace.
type orgSession struct {
	client      *http.Client
	baseURL     string
	token       string
	orgID       string
	workspaceID string
}

// openOrgSession loads the CLI token, reads its organization, and resolves
// the selected workspace (a name, or a UUID from the deprecated
// KEI_WORKSPACE_ID) when one is given. An empty selection stays
// organization-level.
func openOrgSession(command string, sel workspaceSelection, stderr io.Writer, client *http.Client, store credentialStore) (*orgSession, bool) {
	baseURL, token, ok := loadCLIWebTokenAndBaseURL(store, stderr)
	if !ok {
		return nil, false
	}
	orgID, err := organizationIDFromCLIToken(token)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v; run kei login again\n", command, err)
		return nil, false
	}
	session := &orgSession{client: client, baseURL: baseURL, token: token, orgID: orgID}
	if sel.value != "" {
		workspaceID, err := resolveWorkspaceSelection(context.Background(), client, baseURL, token, sel)
		if err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", command, err)
			return nil, false
		}
		session.workspaceID = workspaceID
	}
	return session, true
}

// orgPath is /api/v1/organizations/{org}<suffix>.
func (s *orgSession) orgPath(suffix string) string {
	return "/api/v1/organizations/" + url.PathEscape(s.orgID) + suffix
}

// profilesPath is the model-profiles collection for the session's scope: the
// workspace collection when a workspace is set, otherwise the org collection.
func (s *orgSession) profilesPath() string {
	if s.workspaceID != "" {
		return s.orgPath("/workspaces/" + url.PathEscape(s.workspaceID) + "/model-profiles")
	}
	return s.orgPath("/model-profiles")
}

func (s *orgSession) profilePath(profileID string) string {
	return s.profilesPath() + "/" + url.PathEscape(profileID)
}

func (s *orgSession) agentProfilePath(agentID string) string {
	return s.orgPath("/workspaces/" + url.PathEscape(s.workspaceID) + "/agents/" + url.PathEscape(agentID) + "/model-profile-assignments")
}

func (s *orgSession) agentProfileAssignmentPath(agentID, profileID string) string {
	return s.agentProfilePath(agentID) + "/" + url.PathEscape(profileID)
}

// do sends one request and returns the status and body of a 2xx response, or
// an error carrying the server's message and status. HTML from the console's
// SPA fallthrough (a route the console does not proxy) is an error with
// status 0, since no API answered.
func (s *orgSession) do(method, path string, query url.Values, body any) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	endpoint := s.baseURL + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(context.Background(), method, endpoint, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	status, payload, err := doRequest(s.client, req, 4<<20)
	if err != nil {
		return 0, nil, err
	}
	if status < 200 || status > 299 {
		return status, nil, fmt.Errorf("%s (HTTP %d)", connectorErrorMessage(payload), status)
	}
	return status, payload, nil
}

// sealForProfile lists the credential-sync keys that may receive a key for a
// profile in scope and seals apiKey to each, after the scope's credential
// store readiness check. It returns the credential store the profile belongs
// to. With apiKey empty it only resolves the store.
func (s *orgSession) sealForProfile(agentID, apiKey string) (string, []sealedRecipient, error) {
	if apiKey != "" {
		if err := s.preflightCredentialStore(agentID); err != nil {
			return "", nil, err
		}
	}
	query := url.Values{}
	if s.workspaceID != "" {
		query.Set("workspace_id", s.workspaceID)
		if agentID != "" {
			query.Set("agent_id", agentID)
		}
	}
	_, payload, err := s.do(http.MethodGet, s.orgPath("/credential-store/recipients"), query, nil)
	if err != nil {
		return "", nil, fmt.Errorf("list credential delivery recipients: %w", err)
	}
	var recipients credentialRecipients
	if err := json.Unmarshal(payload, &recipients); err != nil {
		return "", nil, fmt.Errorf("decode credential delivery recipients: %w", err)
	}
	if apiKey == "" {
		if recipients.CredentialStoreInstallationID == "" {
			return "", nil, recipientsNotReady(recipients)
		}
		return recipients.CredentialStoreInstallationID, nil, nil
	}
	if err := recipientsNotReady(recipients); err != nil {
		return "", nil, err
	}
	sealed := make([]sealedRecipient, 0, len(recipients.Recipients))
	for _, recipient := range recipients.Recipients {
		payload, err := sealConnectorSecret(apiKey, recipient)
		if err != nil {
			return "", nil, fmt.Errorf("seal API key for runtime %s: %w", recipient.RuntimeInstallationID, err)
		}
		sealed = append(sealed, sealedRecipient{RuntimeInstallationID: recipient.RuntimeInstallationID, KeyID: recipient.KeyID, SealedPayload: payload})
	}
	return recipients.CredentialStoreInstallationID, sealed, nil
}

// resolveProfileID returns id when it is a UUID; otherwise it lists the
// session's scope and matches exactly one non-revoked profile by display name.
func (s *orgSession) resolveProfileID(id string) (string, error) {
	if _, err := uuid.Parse(id); err == nil {
		return id, nil
	}
	_, payload, err := s.do(http.MethodGet, s.profilesPath(), nil, nil)
	if err != nil {
		return "", fmt.Errorf("resolve model profile: %w", err)
	}
	var profiles []modelProfile
	if err := json.Unmarshal(payload, &profiles); err != nil {
		return "", fmt.Errorf("decode model profiles: %w", err)
	}
	var matches []modelProfile
	for _, profile := range profiles {
		if profile.DisplayName == id && profile.Status != "revoked" {
			matches = append(matches, profile)
		}
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("no model profile found with name %q", id)
	case 1:
		return matches[0].ProfileID, nil
	default:
		return "", fmt.Errorf("multiple model profiles found with name %q; use ID instead", id)
	}
}

// readAPIKey reads a provider API key without echo from a terminal, or as the
// first line of piped stdin. The key is never a flag, and never printed.
func readAPIKey(stdin io.Reader, stderr io.Writer) (string, error) {
	if stdin == nil {
		return "", errors.New("no API key on stdin")
	}
	var key string
	if file, ok := stdin.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		fmt.Fprint(stderr, "API key: ")
		raw, err := term.ReadPassword(int(file.Fd()))
		fmt.Fprintln(stderr)
		if err != nil {
			return "", fmt.Errorf("read API key: %w", err)
		}
		key = string(raw)
	} else {
		line, err := bufio.NewReader(io.LimitReader(stdin, 64<<10)).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("read API key: %w", err)
		}
		key = line
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", errors.New("no API key on stdin; pipe it in or enter it at the prompt")
	}
	return key, nil
}

func validProfileAuthType(authType string) bool {
	return authType == "none" || authType == "api_key"
}

func writeProfileResult(command string, stdout, stderr io.Writer, payload []byte, err error) int {
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles %s: %v\n", command, err)
		return 1
	}
	_, _ = stdout.Write(payload)
	return 0
}

func runModelProfilesList(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("model-profiles", "list", "List model profiles", stdout, stderr)
	workspace := workspaceFlagHelp(lc.fs, "workspace name; omit for organization-level profiles")
	jsonOutput := jsonFlag(lc.fs)
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "model-profiles list takes no positional arguments")
		return 2
	}
	session, ok := openOrgSession("model-profiles list", workspaceSelection{value: *workspace}, stderr, client, store)
	if !ok {
		return 1
	}
	_, payload, err := session.do(http.MethodGet, session.profilesPath(), nil, nil)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles list: %v\n", err)
		return 1
	}
	if *jsonOutput {
		_, _ = stdout.Write(payload)
		return 0
	}
	var profiles []modelProfile
	if err := json.Unmarshal(payload, &profiles); err != nil {
		fmt.Fprintf(stderr, "model-profiles list: decode response: %v\n", err)
		return 1
	}
	if len(profiles) == 0 {
		fmt.Fprintln(stdout, "No model profiles found.")
		return 0
	}
	table := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "NAME\tID\tMODEL\tAUTH\tCREDENTIAL\tSTATUS\tDEFAULT\tENDPOINT")
	for _, p := range profiles {
		defaultProfile := "no"
		if p.IsWorkspaceDefault {
			defaultProfile = "yes"
		}
		source := p.CredentialSource
		if source == "" {
			source = "-"
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", p.DisplayName, p.ProfileID, p.DefaultModel, p.AuthType, source, p.Status, defaultProfile, p.Endpoint)
	}
	_ = table.Flush()
	return 0
}

func runModelProfilesGet(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("model-profiles", "get", "Get a model profile by ID", stdout, stderr).WithArgs("PROFILE")
	workspace := workspaceFlagHelp(lc.fs, "workspace name; omit for organization-level profiles")
	for _, a := range args {
		if a == "-h" || a == "--help" {
			lc.printUsage(lc.stdout)
			return 0
		}
	}
	id, err := parsePolicyFlags(lc.fs, args)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles get: %v\n", err)
		return 2
	}
	if id == "" {
		fmt.Fprintln(stderr, "model-profiles get requires a profile ID or name")
		return 2
	}
	session, ok := openOrgSession("model-profiles get", workspaceSelection{value: *workspace}, stderr, client, store)
	if !ok {
		return 1
	}
	profileID, err := session.resolveProfileID(id)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles get: %v\n", err)
		return 1
	}
	_, payload, err := session.do(http.MethodGet, session.profilePath(profileID), nil, nil)
	return writeProfileResult("get", stdout, stderr, payload, err)
}

func runModelProfilesCreate(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("model-profiles", "create", "Create a model profile", stdout, stderr)
	workspace := workspaceFlagHelp(lc.fs, "workspace name; omit for organization-level profiles")
	displayName := lc.fs.String("display-name", "", "model profile display name")
	endpoint := lc.fs.String("endpoint", "", "model API endpoint URL (https)")
	authType := lc.fs.String("auth-type", "", "none or api_key (api_key reads the key from stdin unless --secret-ref is given)")
	defaultModel := lc.fs.String("default-model", "", "default model identifier")
	secretRef := lc.fs.String("secret-ref", "", "api_key only: reference to a secret already in your credential store; reads no key and needs no credential sync")
	agentID := lc.fs.String("agent", "", "assign the workspace profile to this agent ID")
	workspaceDefault := lc.fs.Bool("workspace-default", false, "make this the workspace's default profile")
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "model-profiles create takes no positional arguments")
		return 2
	}
	if !requireFlags(lc.fs, stderr, "display-name", "endpoint", "auth-type", "default-model") {
		return 2
	}
	if err := validateModelProfileEndpoint(*endpoint); err != nil {
		fmt.Fprintf(stderr, "model-profiles create: %v\n", err)
		return 1
	}
	if !validProfileAuthType(*authType) {
		fmt.Fprintln(stderr, "--auth-type must be none or api_key")
		return 2
	}
	if (*agentID != "" || *workspaceDefault) && *workspace == "" {
		fmt.Fprintln(stderr, "--agent and --workspace-default require --workspace")
		return 2
	}
	if *agentID != "" {
		if _, err := uuid.Parse(*agentID); err != nil {
			fmt.Fprintln(stderr, "agent ID must be a UUID")
			return 2
		}
	}
	if *secretRef != "" {
		if *authType != "api_key" {
			fmt.Fprintln(stderr, "--secret-ref requires --auth-type api_key")
			return 2
		}
		if err := validateSecretRef(*secretRef); err != nil {
			fmt.Fprintf(stderr, "model-profiles create: %v\n", err)
			return 2
		}
		if err := rejectPipedKey(stdin); err != nil {
			fmt.Fprintf(stderr, "model-profiles create: %v\n", err)
			return 2
		}
	}
	if *authType == "api_key" && *secretRef == "" && *workspace != "" && *agentID == "" && !*workspaceDefault {
		fmt.Fprintln(stderr, "an api_key workspace profile needs --agent or --workspace-default so the key has a runtime to go to")
		return 2
	}
	apiKey := ""
	if *authType == "api_key" && *secretRef == "" {
		var err error
		if apiKey, err = readAPIKey(stdin, stderr); err != nil {
			fmt.Fprintf(stderr, "model-profiles create: %v\n", err)
			return 2
		}
	}
	session, ok := openOrgSession("model-profiles create", workspaceSelection{value: *workspace}, stderr, client, store)
	if !ok {
		return 1
	}
	var storeID string
	var recipients []sealedRecipient
	if *authType == "api_key" {
		// With --secret-ref, apiKey is empty: this only resolves the store
		// the reference must belong to; nothing is sealed or delivered.
		var err error
		storeID, recipients, err = session.sealForProfile(*agentID, apiKey)
		if err != nil {
			fmt.Fprintf(stderr, "model-profiles create: %v\n", withSecretRefHint(err))
			return 1
		}
	}
	_, payload, err := session.do(http.MethodPost, session.profilesPath(), nil, createModelProfileRequest{
		DisplayName:                   *displayName,
		Endpoint:                      *endpoint,
		DefaultModel:                  *defaultModel,
		AuthType:                      *authType,
		AgentID:                       *agentID,
		IsWorkspaceDefault:            *workspaceDefault,
		CredentialStoreInstallationID: storeID,
		Recipients:                    recipients,
		SecretRef:                     *secretRef,
	})
	return writeProfileResult("create", stdout, stderr, payload, err)
}

func runModelProfilesUpdate(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("model-profiles", "update", "Update a model profile", stdout, stderr).WithArgs("PROFILE")
	workspace := workspaceFlagHelp(lc.fs, "workspace name; omit for organization-level profiles")
	lc.fs.String("display-name", "", "model profile display name")
	lc.fs.String("endpoint", "", "model API endpoint URL (https)")
	authType := lc.fs.String("auth-type", "", "none or api_key (switching to api_key reads the key from stdin)")
	lc.fs.String("default-model", "", "default model identifier")
	rotateKey := lc.fs.Bool("rotate-key", false, "read a replacement API key from stdin")
	lc.fs.String("secret-ref", "", "point the api_key profile at a secret already in your credential store; reads no key and needs no credential sync")
	for _, a := range args {
		if a == "-h" || a == "--help" {
			lc.printUsage(lc.stdout)
			return 0
		}
	}
	id, err := parsePolicyFlags(lc.fs, args)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles update: %v\n", err)
		return 2
	}
	if id == "" {
		fmt.Fprintln(stderr, "model-profiles update requires a profile ID or name")
		return 2
	}
	var req updateModelProfileRequest
	lc.fs.Visit(func(f *flag.Flag) {
		value := f.Value.String()
		switch f.Name {
		case "display-name":
			req.DisplayName = &value
		case "endpoint":
			req.Endpoint = &value
		case "auth-type":
			req.AuthType = &value
		case "default-model":
			req.DefaultModel = &value
		case "secret-ref":
			req.SecretRef = &value
		}
	})
	if req.AuthType != nil && !validProfileAuthType(*authType) {
		fmt.Fprintln(stderr, "--auth-type must be none or api_key")
		return 2
	}
	if *rotateKey && req.AuthType != nil && *authType == "none" {
		fmt.Fprintln(stderr, "--rotate-key cannot be combined with --auth-type none")
		return 2
	}
	if req.SecretRef != nil {
		switch {
		case *rotateKey:
			fmt.Fprintln(stderr, "--secret-ref cannot be combined with --rotate-key")
			return 2
		case req.AuthType != nil && *authType == "none":
			fmt.Fprintln(stderr, "--secret-ref cannot be combined with --auth-type none")
			return 2
		}
		if err := validateSecretRef(*req.SecretRef); err != nil {
			fmt.Fprintf(stderr, "model-profiles update: %v\n", err)
			return 2
		}
		if err := rejectPipedKey(stdin); err != nil {
			fmt.Fprintf(stderr, "model-profiles update: %v\n", err)
			return 2
		}
	}
	needsKey := *rotateKey || (req.AuthType != nil && *authType == "api_key" && req.SecretRef == nil)
	if req.DisplayName == nil && req.Endpoint == nil && req.AuthType == nil && req.DefaultModel == nil && req.SecretRef == nil && !needsKey {
		fmt.Fprintln(stderr, "model-profiles update requires at least one of --display-name, --endpoint, --auth-type, --default-model, --rotate-key, or --secret-ref")
		return 2
	}
	if req.Endpoint != nil {
		if err := validateModelProfileEndpoint(*req.Endpoint); err != nil {
			fmt.Fprintf(stderr, "model-profiles update: %v\n", err)
			return 1
		}
	}
	apiKey := ""
	if needsKey {
		if apiKey, err = readAPIKey(stdin, stderr); err != nil {
			fmt.Fprintf(stderr, "model-profiles update: %v\n", err)
			return 2
		}
	}
	session, ok := openOrgSession("model-profiles update", workspaceSelection{value: *workspace}, stderr, client, store)
	if !ok {
		return 1
	}
	profileID, err := session.resolveProfileID(id)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles update: %v\n", err)
		return 1
	}
	if needsKey {
		// Seal only to the runtimes in the profile's current scope: its
		// assigned agent's runtimes, else the workspace's.
		agentID := ""
		if session.workspaceID != "" {
			_, payload, err := session.do(http.MethodGet, session.profilePath(profileID), nil, nil)
			if err != nil {
				fmt.Fprintf(stderr, "model-profiles update: %v\n", err)
				return 1
			}
			var current modelProfile
			if err := json.Unmarshal(payload, &current); err != nil {
				fmt.Fprintf(stderr, "model-profiles update: decode model profile: %v\n", err)
				return 1
			}
			if !current.IsWorkspaceDefault {
				agentID = current.AssignedAgentID
			}
		}
		if _, req.Recipients, err = session.sealForProfile(agentID, apiKey); err != nil {
			fmt.Fprintf(stderr, "model-profiles update: %v\n", withSecretRefHint(err))
			return 1
		}
	}
	if req.SecretRef != nil {
		// Fail early when the scope has no credential store for the
		// reference; the catalog checks the reference against its backend.
		if _, _, err := session.sealForProfile("", ""); err != nil {
			fmt.Fprintf(stderr, "model-profiles update: %v\n", err)
			return 1
		}
	}
	_, payload, err := session.do(http.MethodPut, session.profilePath(profileID), nil, req)
	return writeProfileResult("update", stdout, stderr, payload, err)
}

func runModelProfilesDelete(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("model-profiles", "delete", "Delete a model profile", stdout, stderr).WithArgs("PROFILE")
	workspace := workspaceFlagHelp(lc.fs, "workspace name; omit for organization-level profiles")
	yes := yesFlag(lc.fs)
	for _, a := range args {
		if a == "-h" || a == "--help" {
			lc.printUsage(lc.stdout)
			return 0
		}
	}
	id, err := parsePolicyFlags(lc.fs, args)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles delete: %v\n", err)
		return 2
	}
	if id == "" {
		fmt.Fprintln(stderr, "model-profiles delete requires a profile ID or name")
		return 2
	}
	if !*yes {
		fmt.Fprintln(stderr, "model-profiles delete requires --yes to confirm")
		return 2
	}
	session, ok := openOrgSession("model-profiles delete", workspaceSelection{value: *workspace}, stderr, client, store)
	if !ok {
		return 1
	}
	profileID, err := session.resolveProfileID(id)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles delete: %v\n", err)
		return 1
	}
	if _, _, err := session.do(http.MethodDelete, session.profilePath(profileID), nil, nil); err != nil {
		fmt.Fprintf(stderr, "model-profiles delete: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, "Model profile deleted.")
	return 0
}

// runModelProfilesSetDefault sets the organization default (POST
// model-profiles:setDefault) or, with --workspace, the workspace default.
func runModelProfilesSetDefault(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("model-profiles", "set-default", "Set the default model profile", stdout, stderr).WithArgs("PROFILE")
	workspace := workspaceFlagHelp(lc.fs, "workspace name; omit for organization-level profiles")
	for _, a := range args {
		if a == "-h" || a == "--help" {
			lc.printUsage(lc.stdout)
			return 0
		}
	}
	id, err := parsePolicyFlags(lc.fs, args)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles set-default: %v\n", err)
		return 2
	}
	if id == "" {
		fmt.Fprintln(stderr, "model-profiles set-default requires a profile ID or name")
		return 2
	}
	session, ok := openOrgSession("model-profiles set-default", workspaceSelection{value: *workspace}, stderr, client, store)
	if !ok {
		return 1
	}
	profileID, err := session.resolveProfileID(id)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles set-default: %v\n", err)
		return 1
	}
	var payload []byte
	if session.workspaceID != "" {
		isDefault := true
		_, payload, err = session.do(http.MethodPut, session.profilePath(profileID), nil, updateModelProfileRequest{IsWorkspaceDefault: &isDefault})
	} else {
		_, payload, err = session.do(http.MethodPost, session.orgPath("/model-profiles:setDefault"), nil, profileIDRequest{ProfileID: profileID})
	}
	return writeProfileResult("set-default", stdout, stderr, payload, err)
}

func runModelProfilesAssign(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("model-profiles", "assign", "Assign a model profile to an agent", stdout, stderr).WithArgs("PROFILE")
	workspace := workspaceFlagHelp(lc.fs, "workspace name; omit for organization-level profiles")
	agentID := lc.fs.String("agent", "", "agent ID to assign the profile to")
	for _, a := range args {
		if a == "-h" || a == "--help" {
			lc.printUsage(lc.stdout)
			return 0
		}
	}
	id, err := parsePolicyFlags(lc.fs, args)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles assign: %v\n", err)
		return 2
	}
	if id == "" {
		fmt.Fprintln(stderr, "model-profiles assign requires a profile ID or name")
		return 2
	}
	if !requireFlags(lc.fs, stderr, "agent", "workspace") {
		return 2
	}
	if _, err := uuid.Parse(*agentID); err != nil {
		fmt.Fprintln(stderr, "agent ID must be a UUID")
		return 2
	}
	ws, err := selectWorkspace(*workspace, keiWebURL())
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles assign: %v\n", err)
		return 2
	}
	if ws.fromIDEnv {
		fmt.Fprintln(stderr, deprecationNote)
	}
	session, ok := openOrgSession("model-profiles assign", ws, stderr, client, store)
	if !ok {
		return 1
	}
	profileID, err := session.resolveProfileID(id)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles assign: %v\n", err)
		return 1
	}
	_, payload, err := session.do(http.MethodPost, session.agentProfilePath(*agentID), nil, map[string]string{"model_profile_id": profileID})
	return writeProfileResult("assign", stdout, stderr, payload, err)
}

func runModelProfilesUnassign(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("model-profiles", "unassign", "Unassign a model profile from an agent", stdout, stderr).WithArgs("PROFILE")
	workspace := workspaceFlagHelp(lc.fs, "workspace name; omit for organization-level profiles")
	agentID := lc.fs.String("agent", "", "agent ID whose profile assignment to remove")
	for _, a := range args {
		if a == "-h" || a == "--help" {
			lc.printUsage(lc.stdout)
			return 0
		}
	}
	profileArg, err := parsePolicyFlags(lc.fs, args)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles unassign: %v\n", err)
		return 2
	}
	if profileArg == "" {
		fmt.Fprintln(stderr, "model-profiles unassign requires PROFILE to avoid removing an ambiguous assignment")
		return 2
	}
	if !requireFlags(lc.fs, stderr, "agent", "workspace") {
		return 2
	}
	if _, err := uuid.Parse(*agentID); err != nil {
		fmt.Fprintln(stderr, "agent ID must be a UUID")
		return 2
	}
	ws, err := selectWorkspace(*workspace, keiWebURL())
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles unassign: %v\n", err)
		return 2
	}
	if ws.fromIDEnv {
		fmt.Fprintln(stderr, deprecationNote)
	}
	session, ok := openOrgSession("model-profiles unassign", ws, stderr, client, store)
	if !ok {
		return 1
	}
	profileID, err := session.resolveProfileID(profileArg)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles unassign: %v\n", err)
		return 1
	}
	if _, _, err := session.do(http.MethodDelete, session.agentProfileAssignmentPath(*agentID, profileID), nil, nil); err != nil {
		fmt.Fprintf(stderr, "model-profiles unassign: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, "Model profile assignment removed.")
	return 0
}

func runModelProfilesAssignment(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("model-profiles", "assignment", "Show model profile assignment", stdout, stderr)
	workspace := workspaceFlagHelp(lc.fs, "workspace name; omit for organization-level profiles")
	agentID := lc.fs.String("agent", "", "agent ID whose profile assignment to show")
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "model-profiles assignment takes no positional arguments")
		return 2
	}
	if !requireFlags(lc.fs, stderr, "agent", "workspace") {
		return 2
	}
	if _, err := uuid.Parse(*agentID); err != nil {
		fmt.Fprintln(stderr, "agent ID must be a UUID")
		return 2
	}
	ws, err := selectWorkspace(*workspace, keiWebURL())
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles assignment: %v\n", err)
		return 2
	}
	if ws.fromIDEnv {
		fmt.Fprintln(stderr, deprecationNote)
	}
	session, ok := openOrgSession("model-profiles assignment", ws, stderr, client, store)
	if !ok {
		return 1
	}
	_, payload, err := session.do(http.MethodGet, session.agentProfilePath(*agentID), nil, nil)
	return writeProfileResult("assignment", stdout, stderr, payload, err)
}

func runModelProfilesSetAgentDefault(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("model-profiles", "set-agent-default", "Set an agent's default model profile", stdout, stderr).WithArgs("PROFILE")
	workspace := workspaceFlagHelp(lc.fs, "workspace name; required for agent assignments")
	agentID := lc.fs.String("agent", "", "agent ID")
	id, err := parsePolicyFlags(lc.fs, args)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles set-agent-default: %v\n", err)
		return 2
	}
	if id == "" {
		fmt.Fprintln(stderr, "model-profiles set-agent-default requires PROFILE")
		return 2
	}
	if !requireFlags(lc.fs, stderr, "agent", "workspace") {
		return 2
	}
	if _, err := uuid.Parse(*agentID); err != nil {
		fmt.Fprintln(stderr, "agent ID must be a UUID")
		return 2
	}
	ws, err := selectWorkspace(*workspace, keiWebURL())
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles set-agent-default: %v\n", err)
		return 2
	}
	session, ok := openOrgSession("model-profiles set-agent-default", ws, stderr, client, store)
	if !ok {
		return 1
	}
	profileID, err := session.resolveProfileID(id)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles set-agent-default: %v\n", err)
		return 1
	}
	_, payload, err := session.do(http.MethodPost, session.agentProfileAssignmentPath(*agentID, profileID)+":setDefault", nil, nil)
	return writeProfileResult("set-agent-default", stdout, stderr, payload, err)
}

func runModelProfilesReadiness(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("model-profiles", "readiness", "Check model profile readiness", stdout, stderr).WithArgs("PROFILE")
	workspace := workspaceFlagHelp(lc.fs, "workspace name; omit for organization-level profiles")
	for _, a := range args {
		if a == "-h" || a == "--help" {
			lc.printUsage(lc.stdout)
			return 0
		}
	}
	id, err := parsePolicyFlags(lc.fs, args)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles readiness: %v\n", err)
		return 2
	}
	if id == "" {
		fmt.Fprintln(stderr, "model-profiles readiness requires a profile ID or name")
		return 2
	}
	if !requireFlags(lc.fs, stderr, "workspace") {
		return 2
	}
	ws, err := selectWorkspace(*workspace, keiWebURL())
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles readiness: %v\n", err)
		return 2
	}
	if ws.fromIDEnv {
		fmt.Fprintln(stderr, deprecationNote)
	}
	session, ok := openOrgSession("model-profiles readiness", ws, stderr, client, store)
	if !ok {
		return 1
	}
	profileID, err := session.resolveProfileID(id)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles readiness: %v\n", err)
		return 1
	}
	_, payload, err := session.do(http.MethodGet, session.profilePath(profileID)+"/readiness", nil, nil)
	return writeProfileResult("readiness", stdout, stderr, payload, err)
}

// runModelProfilesTest is the console's model-profile Test button: it checks
// the endpoint with the console's rules and does not contact the provider.
// With --endpoint it makes no request at all. With PROFILE it reads the
// profile and checks its stored endpoint; provider reachability is what
// readiness reports.
func runModelProfilesTest(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("model-profiles", "test", "Test a model profile", stdout, stderr).WithArgs("PROFILE")
	workspace := workspaceFlagHelp(lc.fs, "workspace name; omit for organization-level profiles")
	endpoint := lc.fs.String("endpoint", "", "model API endpoint URL to validate (https)")
	for _, a := range args {
		if a == "-h" || a == "--help" {
			lc.printUsage(lc.stdout)
			return 0
		}
	}
	id, err := parsePolicyFlags(lc.fs, args)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles test: %v\n", err)
		return 2
	}
	switch {
	case id != "" && *endpoint != "":
		fmt.Fprintln(stderr, "model-profiles test takes PROFILE or --endpoint, not both")
		return 2
	case id == "" && *endpoint == "":
		fmt.Fprintln(stderr, "model-profiles test requires --endpoint URL or a profile ID or name")
		return 2
	case id == "" && *workspace != "":
		fmt.Fprintln(stderr, "--workspace applies only when testing a stored profile")
		return 2
	}
	if id == "" {
		if err := validateModelProfileEndpoint(*endpoint); err != nil {
			fmt.Fprintf(stderr, "model-profiles test: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, modelProfileTestOK)
		return 0
	}
	session, ok := openOrgSession("model-profiles test", workspaceSelection{value: *workspace}, stderr, client, store)
	if !ok {
		return 1
	}
	profileID, err := session.resolveProfileID(id)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles test: %v\n", err)
		return 1
	}
	_, payload, err := session.do(http.MethodGet, session.profilePath(profileID), nil, nil)
	if err != nil {
		fmt.Fprintf(stderr, "model-profiles test: %v\n", err)
		return 1
	}
	var profile modelProfile
	if err := json.Unmarshal(payload, &profile); err != nil {
		fmt.Fprintf(stderr, "model-profiles test: decode model profile: %v\n", err)
		return 1
	}
	if err := validateModelProfileEndpoint(profile.Endpoint); err != nil {
		fmt.Fprintf(stderr, "model-profiles test: %v\n", err)
		return 1
	}
	readinessWorkspace := *workspace
	if readinessWorkspace == "" {
		readinessWorkspace = "WORKSPACE"
	}
	fmt.Fprintln(stdout, modelProfileTestOK)
	fmt.Fprintf(stdout, "To check that runtimes can reach the provider: kei model-profiles readiness %s --workspace %s\n", id, readinessWorkspace)
	return 0
}
