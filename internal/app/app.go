package app

import (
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
	"time"

	"github.com/HaikeiLabs/kei-cli/internal/docs"
	"github.com/google/uuid"
	"github.com/pkg/browser"
	"github.com/zalando/go-keyring"
)

const defaultKeiWebURL = "https://api.haikeilabs.com"
const defaultRuntimeControlPlaneURL = "https://runtime.haikeilabs.com"

const (
	keychainService       = "kei"
	legacyKeychainService = "kei-cli"
)

type credentialStore interface {
	Save(serverURL, token string) error
	Load(serverURL string) (string, error)
	Delete(serverURL string) (bool, error)
}

type osKeychainStore struct{}

func (osKeychainStore) Save(serverURL, token string) error {
	return keyring.Set(keychainService, keychainAccount(serverURL), token)
}

func (osKeychainStore) Load(serverURL string) (string, error) {
	token, err := keyring.Get(keychainService, keychainAccount(serverURL))
	if err == nil {
		return token, nil
	}
	// Existing installations used kei-cli. A successful login writes the
	// token under the canonical service above.
	return keyring.Get(legacyKeychainService, keychainAccount(serverURL))
}

func (osKeychainStore) Delete(serverURL string) (bool, error) {
	account := keychainAccount(serverURL)
	removed := false
	for _, service := range []string{keychainService, legacyKeychainService} {
		err := keyring.Delete(service, account)
		if err == nil {
			removed = true
			continue
		}
		if !errors.Is(err, keyring.ErrNotFound) {
			return removed, fmt.Errorf("delete %s keychain entry: %w", service, err)
		}
	}
	return removed, nil
}

type deviceAuthorizationStartResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri,omitempty"`
	VerificationURIComplete string `json:"verification_uri_complete,omitempty"`
	ExpiresIn               int    `json:"expires_in,omitempty"`
	Interval                int    `json:"interval,omitempty"`
}

type deviceAuthorizationExchangeRequest struct {
	DeviceCode string `json:"device_code"`
}

type deviceAuthorizationExchangeResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
}

type aipError struct {
	Detail aipErrorDetail `json:"error"`
}

func (e *aipError) Error() string {
	return fmt.Sprintf("%s: %s", e.Detail.Reason, e.Detail.Message)
}

func (e *aipError) UnmarshalJSON(data []byte) error {
	// Try AIP-193 wrapped first: {"error":{"code":N,"message":"M","details":[{"@type":"...","reason":"R"}]}}
	var wrapped struct {
		Error struct {
			Code    int    `json:"code"`
			Reason  string `json:"reason"`
			Message string `json:"message"`
			Details []struct {
				Type   string `json:"@type"`
				Reason string `json:"reason"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &wrapped); err == nil && wrapped.Error.Message != "" {
		reason := ""
		for _, d := range wrapped.Error.Details {
			if strings.HasSuffix(d.Type, "google.rpc.ErrorInfo") && d.Reason != "" {
				reason = d.Reason
				break
			}
		}
		if reason == "" && len(wrapped.Error.Details) > 0 {
			reason = wrapped.Error.Details[0].Reason
		}
		if reason == "" {
			reason = wrapped.Error.Reason
		}
		e.Detail = aipErrorDetail{
			Code:    wrapped.Error.Code,
			Reason:  reason,
			Message: wrapped.Error.Message,
		}
		return nil
	}

	return fmt.Errorf("unrecognized error body: %s", string(data))
}

type aipErrorDetail struct {
	Code    int    `json:"code"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// Main dispatches CLI commands and returns the process exit code.
func Main(version, command string, args []string, stdout, stderr io.Writer, stdin io.Reader) int {
	finishUpdateNotice := startUpdateNotice(command, args, stdout, stderr, version)
	code := dispatch(version, command, args, stdout, stderr, stdin)
	finishUpdateNotice()
	return code
}

// dispatch runs one command and returns its exit code.
func dispatch(version, command string, args []string, stdout, stderr io.Writer, stdin io.Reader) int {
	commandPath := dispatchedCommandPath(command, args)
	newClient := func(timeout time.Duration) *http.Client {
		return newHTTPClient(version, commandPath, timeout)
	}
	switch command {
	case "":
		PrintUsage(stdout)
		return 0
	case "setup":
		return runSetupCommand(args, stdout, stderr, stdin, newClient(15*time.Second))
	case "connect":
		return runConnectCommand(args, stdout, stderr, stdin, newClient(30*time.Second), &tokenStore{stderr: stderr}, defaultConnectSteps())
	case "login":
		return runLoginCommand(version, args, stdout, stderr, newClient(15*time.Second), &tokenStore{stderr: stderr})
	case "logout":
		return runLogoutCommand(args, stdout, stderr, &tokenStore{stderr: stderr})
	case "feedback":
		return runFeedbackCommand(args, stdout, stderr, stdin, newClient(30*time.Second), &tokenStore{stderr: stderr}, version)
	case "bot":
		return runBotCommand(args, stdout, stderr, stdin, newClient(15*time.Second), &tokenStore{stderr: stderr})
	case "runtime":
		return runRuntimeCommand(args, stdout, stderr, newClient(15*time.Second), &tokenStore{stderr: stderr})
	case "service":
		// "kei service" is a hidden alias for "kei runtime service"
		return runRuntimeCommand(append([]string{"service"}, args...), stdout, stderr, newClient(30*time.Second), &tokenStore{stderr: stderr})
	case "model-profiles":
		return runModelProfilesCommand(args, stdout, stderr, stdin, newClient(30*time.Second), &tokenStore{stderr: stderr})
	case "credential-store":
		return runCredentialStoreCommand(args, stdout, stderr, newClient(30*time.Second), &tokenStore{stderr: stderr})
	case "directory-sync":
		return runDirectorySyncCommand(args, stdout, stderr, stdin, newClient(30*time.Second), &tokenStore{stderr: stderr})
	case "diagnostics":
		return runDiagnosticsCommand(args, stdout, stderr, stdin, newClient(30*time.Second), &tokenStore{stderr: stderr})
	case "overview":
		return runOverviewCommand(args, stdout, stderr, newClient(30*time.Second), &tokenStore{stderr: stderr})
	case "workspaces":
		return runWorkspaceCommand(args, stdout, stderr, stdin, newClient(30*time.Second), &tokenStore{stderr: stderr})
	case "users":
		return runUsersCommand(args, stdout, stderr, stdin, newClient(30*time.Second), &tokenStore{stderr: stderr})
	case "service-principals":
		return runServicePrincipalsCommand(args, stdout, stderr, stdin, newClient(30*time.Second), &tokenStore{stderr: stderr})
	case "agents":
		return runAgentsCommand(args, stdout, stderr, stdin, newClient(30*time.Second), &tokenStore{stderr: stderr})
	case "groups":
		return runGroupsCommand(args, stdout, stderr, stdin, newClient(30*time.Second), &tokenStore{stderr: stderr})
	case "connectors":
		return runConnectorsCommand(args, stdout, stderr, stdin, newClient(30*time.Second), &tokenStore{stderr: stderr})
	case "connector-bindings":
		return runConnectorBindingsCommand(args, stdout, stderr, stdin, newClient(30*time.Second), &tokenStore{stderr: stderr})
	case "policy":
		return runPolicyCommand(args, stdout, stderr, stdin, newClient(30*time.Second), &tokenStore{stderr: stderr})
	case "policies":
		return runPoliciesCommand(args, stdout, stderr, stdin, newClient(30*time.Second), &tokenStore{stderr: stderr})
	case "harness":
		return runHarnessCommand(args, stdout, stderr, newClient(30*time.Second), &tokenStore{stderr: stderr})
	case "access":
		return runAccessCommand(args, stdout, stderr, stdin, newClient(30*time.Second), &tokenStore{stderr: stderr})
	case "skills":
		return runSkillsCommand(args, stdout, stderr, newClient(30*time.Second))
	case "audit":
		return runAuditCommand(args, stdout, stderr, stdin, newClient(15*time.Second), &tokenStore{stderr: stderr})
	case "docs":
		return runDocsCommand(args, stdout, stderr, docs.DefaultBaseURL)
	case "doctor":
		return runDoctorCommand(args, stdout, stderr)
	case "upgrade":
		return runUpgradeCommand(args, stdout, stderr, nil, os.Executable, os.Getenv)
	case "version", "--version", "-v":
		printVersion(stdout, version)
		return 0
	case "help", "--help", "-h":
		PrintUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command %q\n", command)
		PrintUsage(stderr)
		return 2
	}
}

func PrintUsage(w io.Writer) {
	fmt.Fprintln(w, "Kei CLI")
	fmt.Fprintln(w, "\nUsage:\n  kei setup [--config PATH] [--control-plane-url URL] [--runtime-token TOKEN]\n  kei connect HARNESS [--workspace NAME] [--yes] (one-command harness setup)\n  kei runtime bootstrap [--config PATH] [--proxy-path PATH]\n  kei login [--no-browser] [--install-skills]\n  kei logout\n  kei upgrade [--version VERSION]\n  kei runtime update [inspect] [--json] (inspect desired, current and latest proxy versions)\n  kei bot list [--json] [--all]\n  kei bot init --platform cli|teams|discord|slack|whatsapp|openwebui --name NAME [--agent ID] [--workspace WORKSPACE]\n  kei bot credential --installation ID --workspace WORKSPACE [--rotate]\n  kei bot agents list|add|remove --installation ID [--agent ID] [--default]\n  kei bot status [NAME|--installation ID]\n  kei bot connections enable|disable [NAME|--installation ID] (let a cli bot use your own connected accounts; default: the bot on this machine)\n  kei bot update --installation ID --name NAME\n  kei bot delete INSTALLATION --yes\n  kei bot bind --installation ID\n  kei bot revoke|disable INSTALLATION [--workspace WORKSPACE] [--json] [--yes]\n  kei workspaces list [--json] | create --name NAME [--json] [--yes]\n  kei overview [--workspace NAME|ID] [--json] (workspace dashboard: runtimes, agents running now, trusted agents, gaps)\n  kei users list [--json] | get USER [--json] | create --email EMAIL [--name NAME] [--yes] | update USER [--email EMAIL] [--name NAME] [--yes] | resolve --email EMAIL [--json]\n  kei service-principals list [--json] | get NAME [--json] | create --name NAME [--description TEXT] [--yes] | update NAME [--description TEXT] [--disabled|--enabled] [--yes] | delete NAME --yes | bind NAME --installation ID --agent ID --workspace WORKSPACE [--yes] | unbind [NAME|--binding-id ID] --workspace WORKSPACE [--installation ID --agent ID] [--yes] | bindings list --workspace WORKSPACE [--json]\n  kei agents list [--workspace WORKSPACE] [--json] | create --name NAME [--description TEXT] [--workspace WORKSPACE] [--yes] [--json]\n  kei agents move AGENT --to-workspace WORKSPACE [--group NAME=move|copy|leave]... [--installation ID=move_all|detach]... [--dry-run] [--yes] [--json]\n  kei agents delete AGENT [--workspace WORKSPACE] [--yes] [--json]\n  kei users identities list USER [--json]\n  kei users remote-identities list USER [--json]\n  kei groups list --workspace WORKSPACE [--json] | create --name NAME --workspace WORKSPACE [--description TEXT] [--json] [--yes] | delete GROUP --workspace WORKSPACE [--yes] [--force]\n  kei groups update GROUP [--name NAME] [--description TEXT] --workspace WORKSPACE [--json]\n  kei groups children list|add|remove PARENT [CHILD] --workspace WORKSPACE [--json] [--yes]\n  kei groups members list GROUP [--workspace WORKSPACE] [--service-principals] [--json] | add GROUP USER [--workspace WORKSPACE] [--yes] | remove GROUP USER [--workspace WORKSPACE] [--yes] | add|remove GROUP --agent NAME [--workspace WORKSPACE] [--yes] | add|remove GROUP --service-principal NAME --workspace WORKSPACE [--yes]\n  kei connectors create --workspace WORKSPACE [--allow-group GROUP]... [--capabilities A,B] [--yes] | test NAME [--workspace WORKSPACE] | list|get|connect|reconnect|delete --workspace WORKSPACE | update CONNECTOR_ID --workspace WORKSPACE [--capabilities A,B|--add-capabilities A,B|--remove-capabilities A,B] --yes\n  kei connectors manifests list|show CONNECTOR_ID [MANIFEST_ID] --workspace WORKSPACE [--json] | approve CONNECTOR_ID MANIFEST_ID --workspace WORKSPACE [--yes] (alias: tools)\n  kei connector-bindings list [--workspace WORKSPACE] [--agent AGENT_ID] [--page-size N] [--page-token TOKEN] [--json] | get BINDING_ID [--workspace WORKSPACE] [--json] | create --agent AGENT_ID --connector CONNECTOR_ID [--capabilities A,B] --workspace WORKSPACE [--json] | delete BINDING_ID --workspace WORKSPACE --yes (bindings are wiring only, never a permission gate)\n  kei access grant create --principal PRINCIPAL --target TARGET --ttl DURATION [--reason TEXT] [--workspace WORKSPACE] [--json]\n  kei access grant list [--workspace WORKSPACE] [--json]\n  kei access grant get GRANT_ID [--workspace WORKSPACE] [--json]\n  kei access grant revoke GRANT_ID --workspace WORKSPACE --yes\n  kei policy list|get|create|update|delete|test|explain|file|migration-report --workspace WORKSPACE (get/update/delete accept ID or name; create: --group GROUP --allow|--deny TARGET; update POLICY [--allow|--deny TARGET] [--enabled true|false] [--json]; test|explain: --as WHO TARGET; file [--out FILE]; migration-report: read-only dry run)\n  kei policies list|get|create|update|delete|import --workspace WORKSPACE (deprecated alias: use kei policy)\n  kei model-profiles list [--workspace WORKSPACE] [--json]\n  kei model-profiles get|create|update|delete|set-default [--workspace WORKSPACE] (PROFILE is an ID or name; API keys are read from stdin)\n  kei model-profiles assign PROFILE --workspace WORKSPACE --agent AGENT_ID\n  kei model-profiles assignment --workspace WORKSPACE --agent AGENT_ID [--json]\n  kei model-profiles unassign PROFILE --workspace WORKSPACE --agent AGENT_ID\n  kei model-profiles set-agent-default PROFILE --workspace WORKSPACE --agent AGENT_ID\n  kei model-profiles readiness PROFILE --workspace WORKSPACE\n  kei model-profiles test --endpoint URL | test PROFILE [--workspace WORKSPACE] (validates the endpoint like the console; no provider call)\n  kei credential-store get|put|update | status [--workspace WORKSPACE] [--agent AGENT_ID] [--json]\n  kei directory-sync get [--json] | set [--tenant-id G] [--client-id G] [--app-id G|--group-id G] [--dry-run=true|false] [--create-users=true|false] [--revoke=true|false] [--yes] | enable|disable [--yes] | report [--limit N] [--json]\n  kei diagnostics organization get [--json] | set --mode enabled|opt_in [--json] [--yes]\n  kei diagnostics agent --workspace WORKSPACE --agent AGENT_ID --opt-in=true|false [--json] [--yes]\n  kei diagnostics installation --installation INSTALLATION_ID --opt-in=true|false [--json] [--yes]\n  kei --version")
	fmt.Fprintln(w, "  kei audit query [--workspace WORKSPACE] [--decision allow|deny] [--from TIME] [--to TIME] [--resource R] [--user USER] [--group G] [--agent AGENT] [--origin interactive|automation] [--limit N] [--offset N] [--json]")
	fmt.Fprintln(w, "  kei audit export --workspace WORKSPACE [--format json|csv] [--from TIME] [--to TIME] [--wait [--out FILE]] [--json]")
	fmt.Fprintln(w, "  kei audit keys create [--identity-out PATH] [--name NAME] [--force]")
	fmt.Fprintln(w, "  kei audit keys list")
	fmt.Fprintln(w, "  kei audit keys disable KEY")
	fmt.Fprintln(w, "  kei audit decrypt --record ID --identity PATH (--out FILE | --stdout)")
	fmt.Fprintln(w, "  See https://github.com/HaikeiLabs/kei/blob/main/docs/adr/030-audit-args-encryption.md")
	fmt.Fprintln(w, "  kei harness add|list|remove|sync [--installation ID] [--harness kind] [--dry-run | --check [--json]] [--install-skills]")
	fmt.Fprintln(w, "  kei skills status (compares installed Haikei skills with the folders in HaikeiLabs/skills)")
	fmt.Fprintln(w, "  kei skills update (updates the stale Haikei skills with npx skills update -g)")
	fmt.Fprintln(w, "  kei skills add (installs the Haikei skills for the detected agents with npx skills add HaikeiLabs/skills -g)")
	fmt.Fprintln(w, "  kei skills install [--harness KIND] [--dry-run] (installs the org skills the policy bundle permits, read through kei-proxy; also run by kei harness sync)")
	fmt.Fprintln(w, "  kei harness sync --harness openwebui --url BASE_URL (read-only; admin token from OPENWEBUI_ADMIN_TOKEN; exit 1 on drift)")
	fmt.Fprintln(w, "  kei docs [--base-url URL] (list docs pages)")
	fmt.Fprintln(w, "  kei docs <slug> (print a docs page)")
	fmt.Fprintln(w, "  kei doctor (checks the runtime service, heartbeat, harness hooks and policy bundle; exit 1 on any FAIL)")
	fmt.Fprintln(w, "  kei runtime heartbeat")
	fmt.Fprintln(w, "  kei runtime service install [--config PATH]")
	fmt.Fprintln(w, "  kei runtime service uninstall")
	fmt.Fprintln(w, "  kei runtime service status")
	fmt.Fprintln(w, "  kei feedback --description TEXT [--file PATH] [--screenshot PATH] [--session PATH] [--export claude|claude-desktop|codex|opencode] [--yes] (--session: repeatable file paths, or one session ID with --export; --export claude-desktop takes --file ZIP_OR_CONVERSATIONS_JSON and --session UUID_OR_NAME; transcripts are redacted before upload)")
	fmt.Fprintln(w, "  kei connectors update CONNECTOR_ID --workspace WORKSPACE [--capabilities A,B|--add-capabilities A,B|--remove-capabilities A,B] --yes (change declared operations, not policy grants)")
	fmt.Fprintln(w, "  kei connectors connect CONNECTOR_ID --workspace WORKSPACE [--no-browser] (connect a per-user OAuth connector)")
	fmt.Fprintln(w, "  kei connectors templates [--json] (list connector template IDs, kinds and labels)")
}

func printVersion(w io.Writer, version string) {
	fmt.Fprintf(w, "kei %s\n", version)
}

func runLoginCommand(version string, args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	flags := flag.NewFlagSet("login", flag.ContinueOnError)
	flags.SetOutput(stderr)
	noBrowser := flags.Bool("no-browser", false, "print the approval URL without opening a browser")
	installSkills := flags.Bool("install-skills", false, "check the Haikei skills after login and offer to update them now")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(stderr, "login accepts no positional arguments")
		return 2
	}
	openBrowser := browser.OpenURL
	if *noBrowser {
		openBrowser = func(string) error { return nil }
	}
	if err := login(context.Background(), keiWebURL(), version, stdout, client, store, time.Sleep, openBrowser); err != nil {
		fmt.Fprintf(stderr, "login failed: %v\n", err)
		return 1
	}
	writeLoginUpdateSummary(context.Background(), stdout, version)
	maybePromptSkillsUpdate(skillsPromptStdin, isTerminalReader(skillsPromptStdin), stdout, stderr, client, *installSkills)
	return 0
}

var botGroup = commandGroup{
	name: "bot",
	commands: []groupCommand{
		{name: "list", summary: "List runtime bots"},
		{name: "init", summary: "Initialize a new bot"},
		{name: "agents", summary: "Manage bot agents"},
		{name: "status", summary: "Show bot status"},
		{name: "update", summary: "Update bot fields"},
		{name: "delete", summary: "Delete a bot"},
		{name: "revoke", summary: "Revoke a runtime installation"},
		{name: "disable", summary: "Disable a runtime installation"},
		{name: "credential", summary: "Manage bot credentials"},
		{name: "bind", summary: "Bind a bot"},
		{name: "connections", summary: "Let a cli bot use your own connected accounts, or stop it"},
	},
}

func runBotCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := botGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "list":
		return runBotListCommand(rest, stdout, stderr, client, store)
	case "init":
		return runBotInitCommand(rest, stdout, stderr, client, store)
	case "agents":
		return runBotAgentsCommand(rest, stdout, stderr, client, store)
	case "status":
		return runBotStatusCommand(rest, stdout, stderr, client, store)
	case "update":
		return runBotUpdateCommand(rest, stdout, stderr, client, store)
	case "delete":
		return runBotDeleteCommand(rest, stdout, stderr, stdin, client, store)
	case "revoke", "disable":
		return runBotLifecycleCommand(sub, rest, stdout, stderr, stdin, client, store)
	case "credential":
		return runBotCredentialCommand(rest, stdout, stderr, client, store)
	case "bind":
		return runBotBindCommand(rest, stdout, stderr, client, store)
	case "connections":
		return runBotConnections(rest, stdout, stderr, stdin, isTerminalReader(stdin), client, store)
	default:
		// dispatch already validated the subcommand, so this is unreachable.
		panic("unexpected subcommand: " + sub)
	}
}

var accessGroup = commandGroup{
	name: "access",
	commands: []groupCommand{
		{name: "grant", summary: "Manage time-bound access grants"},
	},
}

func runAccessCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := accessGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "grant":
		return runAccessGrantCommand(rest, stdout, stderr, stdin, client, store)
	default:
		panic("unexpected subcommand: " + sub)
	}
}

func runBotCredentialCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("bot", "credential", "Manage bot credentials", stdout, stderr)
	installation := installationFlag(lc.fs)
	workspace := workspaceFlag(lc.fs)
	rotate := lc.fs.Bool("rotate", false, "rotate an existing runtime credential")
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 || *installation == "" {
		fmt.Fprintln(stderr, "bot credential requires --installation ID")
		return 2
	}
	if _, err := uuid.Parse(*installation); err != nil {
		fmt.Fprintln(stderr, "bot credential: --installation must be a UUID")
		return 2
	}
	baseURL, err := normalizedKeiWebURL(keiWebURL())
	if err != nil {
		fmt.Fprintf(stderr, "bot credential: %v\n", err)
		return 2
	}
	sel, err := selectWorkspace(*workspace, baseURL)
	if err != nil {
		fmt.Fprintf(stderr, "bot credential: %v\n", err)
		return 2
	}
	if sel.fromIDEnv {
		fmt.Fprintln(stderr, deprecationNote)
	}
	cliToken, err := store.Load(baseURL)
	if err != nil {
		fmt.Fprintln(stderr, "bot credential: not logged in; run kei login first")
		return 1
	}
	wid, err := resolveWorkspaceSelection(context.Background(), client, baseURL, cliToken, sel)
	if err != nil {
		fmt.Fprintf(stderr, "bot credential: %v\n", err)
		return 1
	}
	if writerIsTerminal(stdout) {
		fmt.Fprintln(stderr, "refusing to write a runtime credential to an interactive terminal; pipe stdout to another command")
		return 2
	}
	action := "credential"
	if *rotate {
		action = "rotate"
	}
	runtimeToken, status, err := requestRuntimeCredentialAction(context.Background(), client, baseURL, cliToken, *installation, wid, action)
	if err != nil {
		fmt.Fprintf(stderr, "bot credential failed: %v\n", err)
		return 1
	}
	if status == http.StatusConflict {
		fmt.Fprintln(stderr, "bot credential already exists; use --rotate to replace it")
		return 1
	}
	if status != http.StatusOK {
		fmt.Fprintf(stderr, "bot credential returned %d\n", status)
		return 1
	}
	fmt.Fprintln(stdout, runtimeToken)
	return 0
}

func writerIsTerminal(w io.Writer) bool {
	file, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func runBotInitCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("bot", "init", "Initialize a new bot", stdout, stderr)
	platform := lc.fs.String("platform", "", "runtime platform (cli, teams, discord, slack, whatsapp, or openwebui)")
	agentID := lc.fs.String("agent", "", "Kei agent ID")
	displayName := lc.fs.String("name", "", "installation name")
	workspace := workspaceFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 || *displayName == "" || !validRuntimePlatform(*platform) {
		fmt.Fprintln(stderr, "bot init requires --platform cli|teams|discord|slack|whatsapp|openwebui and --name NAME")
		return 2
	}
	wid := *workspace
	if wid != "" {
		baseURL, err := normalizedKeiWebURL(keiWebURL())
		if err != nil {
			fmt.Fprintf(stderr, "bot init: %v\n", err)
			return 2
		}
		cliToken, err := store.Load(baseURL)
		if err != nil {
			fmt.Fprintln(stderr, "bot init: not logged in; run kei login first")
			return 1
		}
		ws, err := resolveWorkspaceByName(context.Background(), client, baseURL, cliToken, wid)
		if err != nil {
			fmt.Fprintf(stderr, "bot init: %v\n", err)
			return 1
		}
		wid = ws.ID
	}
	installation, err := createBotInstallation(context.Background(), keiWebURL(), *agentID, *platform, *displayName, wid, io.Discard, client, store)
	if err != nil {
		fmt.Fprintf(stderr, "bot init failed: %v\n", err)
		return 1
	}
	command := "kei bot credential --installation " + installation.ID
	if *workspace != "" {
		workspaceArg := *workspace
		if strings.ContainsAny(workspaceArg, " \t\n'\"$`\\;|&<>()*?![]{}") {
			workspaceArg = wid
		}
		command += " --workspace " + workspaceArg
	}
	next := "This installation has no agent yet. Next: " + command + " | <your secret manager>  (creates its default agent)"
	if *agentID != "" {
		next = "Next: " + command + " | <your secret manager>"
	}
	if *jsonOutput {
		_ = json.NewEncoder(stdout).Encode(map[string]string{"installation_id": installation.ID, "next_step": next})
	} else {
		fmt.Fprintf(stdout, "installation ID: %s\n%s\n", installation.ID, next)
	}
	return 0
}

func validRuntimePlatform(platform string) bool {
	return platform == "cli" || platform == "teams" || platform == "discord" || platform == "slack" || platform == "whatsapp" || platform == "openwebui"
}

type createRuntimeInstallationRequest struct {
	AgentID     string `json:"agent_id,omitempty"`
	Platform    string `json:"platform"`
	DisplayName string `json:"display_name"`
	WorkspaceID string `json:"workspace_id,omitempty"`
}

type createRuntimeInstallationResponse struct {
	ID            string `json:"id"`
	Platform      string `json:"platform"`
	DisplayName   string `json:"display_name"`
	Status        string `json:"status"`
	BindingStatus string `json:"binding_status"`
}

// initBot creates public installation metadata only. Runtime credentials are
// not handled by this CLI.
func initBot(ctx context.Context, apiURL, agentID, platform, displayName, workspaceID string, stdout io.Writer, client *http.Client, store credentialStore) error {
	_, err := createBotInstallation(ctx, apiURL, agentID, platform, displayName, workspaceID, stdout, client, store)
	return err
}

func createBotInstallation(ctx context.Context, apiURL, agentID, platform, displayName, workspaceID string, stdout io.Writer, client *http.Client, store credentialStore) (*createRuntimeInstallationResponse, error) {
	return createBotInstallationWithOptions(ctx, apiURL, agentID, platform, displayName, workspaceID, stdout, client, store)
}

func createBotInstallationWithOptions(ctx context.Context, apiURL, agentID, platform, displayName, workspaceID string, stdout io.Writer, client *http.Client, store credentialStore) (*createRuntimeInstallationResponse, error) {
	baseURL, err := normalizedKeiWebURL(apiURL)
	if err != nil {
		return nil, err
	}
	token, err := store.Load(baseURL)
	if err != nil {
		return nil, errors.New("not logged in; run kei login first")
	}
	orgID, err := organizationIDFromCLIToken(token)
	if err != nil {
		return nil, fmt.Errorf("determine organization from login: %w", err)
	}
	body, err := json.Marshal(createRuntimeInstallationRequest{AgentID: agentID, Platform: platform, DisplayName: displayName, WorkspaceID: workspaceID})
	if err != nil {
		return nil, fmt.Errorf("encode installation request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/organizations/"+url.PathEscape(orgID)+"/runtime-installations", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build installation request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	statusCode, body, err := doRequest(client, req, 4<<10) // TODO(HAI-362): explicit oversize error, AIP pagination, request_id on creates
	if err != nil {
		return nil, fmt.Errorf("create installation: %w", err)
	}
	if statusCode != http.StatusOK && statusCode != http.StatusCreated {
		return nil, fmt.Errorf("create installation returned %d", statusCode)
	}
	var installation createRuntimeInstallationResponse
	if err := json.Unmarshal(body, &installation); err != nil {
		return nil, fmt.Errorf("decode installation response: %w", err)
	}
	if installation.ID == "" {
		return nil, errors.New("installation response is incomplete")
	}
	fmt.Fprintf(stdout, "Created pending %s installation %q (%s).\n", platform, displayName, installation.ID)
	return &installation, nil
}

func login(ctx context.Context, apiURL, version string, stdout io.Writer, client *http.Client, store credentialStore, sleep func(time.Duration), openBrowser func(string) error) error {
	baseURL, err := normalizedKeiWebURL(apiURL)
	if err != nil {
		return err
	}

	start, err := startDeviceAuthorization(ctx, client, baseURL, version)
	if err != nil {
		return err
	}

	verificationURL := start.VerificationURIComplete
	if verificationURL == "" {
		verificationURL = start.VerificationURI + "?user_code=" + url.QueryEscape(start.UserCode)
	}

	fmt.Fprintln(stdout, "Open this URL in a browser and approve the CLI:")
	fmt.Fprintln(stdout, verificationURL)
	fmt.Fprintf(stdout, "Verification code: %s\n", start.UserCode)
	if err := openBrowser(verificationURL); err != nil {
		fmt.Fprintf(stdout, "Could not open a browser automatically; use the URL above. (%v)\n", err)
	}

	interval := time.Duration(start.Interval) * time.Second
	if interval < time.Second {
		interval = time.Second
	}
	deadline := time.Now().Add(time.Duration(start.ExpiresIn) * time.Second)

	for time.Now().Before(deadline) {
		sleep(interval)

		exch, err := exchangeDeviceAuthorization(ctx, client, baseURL, start.DeviceCode)
		if err != nil {
			var ae *aipError
			if errors.As(err, &ae) {
				switch ae.Detail.Reason {
				case "AUTHORIZATION_PENDING":
					continue
				case "SLOW_DOWN":
					interval += 5 * time.Second
					continue
				case "ACCESS_DENIED":
					return errors.New("device approval was denied")
				case "EXPIRED_TOKEN":
					return errors.New("device approval expired")
				default:
					return fmt.Errorf("device authorization error: %s", ae.Detail.Message)
				}
			}
			return err
		}

		if exch.AccessToken == "" {
			return errors.New("approved login response is incomplete")
		}
		if err := store.Save(baseURL, exch.AccessToken); err != nil {
			return fmt.Errorf("save CLI token in OS keychain: %w", err)
		}
		orgID, _ := organizationIDFromCLIToken(exch.AccessToken)
		if orgID != "" {
			orgName, err := getOrganizationName(ctx, client, baseURL, exch.AccessToken, orgID)
			if err != nil {
				// Fall back to the org ID and warn on stderr.
				fmt.Fprintf(os.Stderr, "warning: could not fetch organization name: %v\n", err)
				fmt.Fprintf(stdout, "Logged in to Kei for organization %s.\n", orgID)
				return nil
			}
			workspaces, wsErr := listWorkspaces(ctx, client, baseURL, exch.AccessToken)
			if wsName := pickDefaultWorkspaceName(workspaces, wsErr); wsName != "" {
				fmt.Fprintf(stdout, "Logged in to Kei for organization %s.\nWorkspace: %s\n", orgName, wsName)
			} else {
				fmt.Fprintf(stdout, "Logged in to Kei for organization %s.\n", orgName)
			}
		} else {
			fmt.Fprintln(stdout, "Logged in to Kei.")
		}
		return nil
	}
	return errors.New("device approval expired")
}

// startDeviceAuthorization posts to the AIP device-authorization endpoint and
// returns the start response.
func startDeviceAuthorization(ctx context.Context, client *http.Client, baseURL, version string) (*deviceAuthorizationStartResponse, error) {
	body, err := json.Marshal(map[string]any{
		"client": map[string]any{
			"name":    "kei",
			"version": version,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("encode device authorization start: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/deviceAuthorizations", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build device authorization start: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	status, respBody, err := doRequest(client, req, 4<<10)
	if err != nil {
		return nil, fmt.Errorf("start device authorization: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return nil, &httpStatusError{StatusCode: status, body: respBody}
	}
	var start deviceAuthorizationStartResponse
	if err := json.Unmarshal(respBody, &start); err != nil {
		return nil, fmt.Errorf("decode device authorization start: %w", err)
	}
	if start.DeviceCode == "" || start.UserCode == "" || start.ExpiresIn <= 0 {
		return nil, errors.New("device authorization start response is incomplete")
	}
	return &start, nil
}

// exchangeDeviceAuthorization polls the AIP exchange endpoint. An AIP error
// body is returned as *aipError so the caller can react to specific reason
// codes.
func exchangeDeviceAuthorization(ctx context.Context, client *http.Client, baseURL, deviceCode string) (*deviceAuthorizationExchangeResponse, error) {
	body, err := json.Marshal(deviceAuthorizationExchangeRequest{DeviceCode: deviceCode})
	if err != nil {
		return nil, fmt.Errorf("encode device authorization exchange: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/deviceAuthorizations:exchange", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build device authorization exchange: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	status, respBody, err := doRequest(client, req, 4<<10)
	if err != nil {
		return nil, fmt.Errorf("exchange device authorization: %w", err)
	}
	if status == http.StatusOK {
		var exch deviceAuthorizationExchangeResponse
		if err := json.Unmarshal(respBody, &exch); err != nil {
			return nil, fmt.Errorf("decode device authorization exchange: %w", err)
		}
		return &exch, nil
	}
	// Try to parse an AIP error body.
	var ae aipError
	if json.Unmarshal(respBody, &ae) == nil && ae.Detail.Reason != "" {
		return nil, &ae
	}
	return nil, &httpStatusError{StatusCode: status, body: respBody}
}

// httpStatusError records an unexpected HTTP status code.
type httpStatusError struct {
	StatusCode int
	body       []byte
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("HTTP %d", e.StatusCode)
}

func keiWebURL() string {
	if value := os.Getenv("KEI_WEB_URL"); value != "" {
		return value
	}
	return defaultKeiWebURL
}

func consoleWebHost(apiURL string) (string, error) {
	u, err := url.Parse(apiURL)
	if err != nil {
		return apiURL, err
	}
	if strings.HasPrefix(u.Hostname(), "api.") {
		u.Host = strings.Replace(u.Host, "api.", "app.", 1)
	}
	return u.String(), nil
}

func normalizedKeiWebURL(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return "", errors.New("KEI_WEB_URL must be an absolute http(s) URL")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("KEI_WEB_URL must not include a query or fragment")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

func keychainAccount(serverURL string) string {
	parsed, err := url.Parse(serverURL)
	if err != nil || parsed.Host == "" {
		return serverURL
	}
	return parsed.Host
}

func hostname() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		return "kei"
	}
	return "kei@" + host
}

// isJSONResponse checks whether an HTTP response has a JSON content type.
func isJSONResponse(resp *http.Response) bool {
	ct := resp.Header.Get("Content-Type")
	return strings.Contains(ct, "application/json") || strings.Contains(ct, "application/problem+json")
}

// isHTMLBody checks whether a response body looks like HTML (starts with '<').
func isHTMLBody(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	trimmed := bytes.TrimLeft(body, " \t\r\n")
	return len(trimmed) > 0 && trimmed[0] == '<'
}

// checkHTMLFallthrough returns a user-facing error when an API endpoint
// returns HTML instead of JSON, which indicates the route is not wired to
// AIP in the console yet.
func checkHTMLFallthrough(resp *http.Response, body []byte) error {
	if !isJSONResponse(resp) && isHTMLBody(body) {
		urlStr := "<unknown>"
		if resp.Request != nil && resp.Request.URL != nil {
			urlStr = resp.Request.URL.String()
		}
		return fmt.Errorf("endpoint %s returned HTML (status %d); this API is not available yet, check kei-policy-catalog for AIP migration status", urlStr, resp.StatusCode)
	}
	return nil
}

// doRequest performs an HTTP request and reads the response body (up to
// maxBody bytes). The cap exists for bounded memory: error bodies only feed
// user-facing messages and needn't be large.
//
// Known risk: io.LimitReader truncates silently, so a 2xx body over maxBody
// produces truncated JSON that fails to parse. For non-GET requests the server
// may have already applied the change even if the response is discarded.
// TODO(HAI-362): explicit oversize error, AIP pagination, request_id on creates.
func doRequest(client *http.Client, req *http.Request, maxBody int64) (int, []byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return resp.StatusCode, body, fmt.Errorf("read response: %w", err)
	}
	if err := checkHTMLFallthrough(resp, body); err != nil {
		return resp.StatusCode, body, err
	}
	return resp.StatusCode, body, nil
}
