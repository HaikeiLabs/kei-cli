package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/google/uuid"
)

type diagnosticsSettings struct {
	OrganizationID   string `json:"organization_id"`
	DiagnosticsMode  string `json:"diagnostics_mode"`
	DiagnosticsOptIn bool   `json:"diagnostics_opt_in"`
}

var diagnosticsGroup = commandGroup{
	name: "diagnostics",
	commands: []groupCommand{
		{name: "organization", summary: "Manage organization diagnostics eligibility"},
		{name: "agent", summary: "Manage an agent diagnostics opt-in"},
		{name: "installation", summary: "Manage a runtime installation diagnostics opt-in"},
	},
}

// usageDiagnostics holds the kei help entries for the kei diagnostics
// subcommands in this file.
var usageDiagnostics = []usageEntry{
	registerUsage(usageAreaOther, 100, "kei diagnostics organization get [--json] | set --mode enabled|opt_in [--json] [--yes]", "view or set the organization's diagnostics mode"),
	registerUsage(usageAreaOther, 110, "kei diagnostics agent --workspace WORKSPACE --agent AGENT_ID --opt-in=true|false [--json] [--yes]", "opt an agent in or out of diagnostics"),
	registerUsage(usageAreaOther, 120, "kei diagnostics installation --installation INSTALLATION_ID --opt-in=true|false [--json] [--yes]", "opt an installation in or out of diagnostics"),
}

func runDiagnosticsCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := diagnosticsGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "organization":
		return runOrganizationDiagnosticsCommand(rest, stdout, stderr, stdin, client, store)
	case "agent":
		return runAgentDiagnosticsSet(rest, stdout, stderr, stdin, client, store)
	case "installation":
		return runInstallationDiagnosticsSet(rest, stdout, stderr, stdin, client, store)
	default:
		panic("unexpected subcommand: " + sub)
	}
}

var organizationDiagnosticsGroup = commandGroup{
	name: "diagnostics organization",
	commands: []groupCommand{
		{name: "get", summary: "Get organization diagnostics mode"},
		{name: "set", summary: "Set organization diagnostics mode"},
	},
}

func runOrganizationDiagnosticsCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := organizationDiagnosticsGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "get":
		return runOrganizationDiagnosticsGet(rest, stdout, stderr, client, store)
	case "set":
		return runOrganizationDiagnosticsSet(rest, stdout, stderr, stdin, client, store)
	default:
		panic("unexpected subcommand: " + sub)
	}
}

func runOrganizationDiagnosticsGet(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("diagnostics", "organization get", "Get organization diagnostics mode", stdout, stderr)
	jsonOutput := jsonFlag(lc.fs)
	if rc, ok := parseLeaf(lc, args); !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "diagnostics organization get takes no positional arguments")
		return 2
	}
	session, ok := openOrgSession("diagnostics organization get", workspaceSelection{}, stderr, client, store)
	if !ok {
		return 1
	}
	_, payload, err := session.do(http.MethodGet, session.orgPath("/diagnostics-settings"), nil, nil)
	if err != nil {
		fmt.Fprintf(stderr, "diagnostics organization get: %v\n", err)
		return 1
	}
	if *jsonOutput {
		_, _ = stdout.Write(payload)
		return 0
	}
	var settings diagnosticsSettings
	if err := json.Unmarshal(payload, &settings); err != nil {
		fmt.Fprintf(stderr, "diagnostics organization get: decode response: %v\n", err)
		return 1
	}
	safeFprintf(stdout, "Organization diagnostics mode: %s\n", settings.DiagnosticsMode)
	if settings.DiagnosticsMode == "enabled" {
		fmt.Fprintln(stdout, "All configured agents and runtime installations are eligible unless locally opted out.")
	} else {
		fmt.Fprintln(stdout, "Only explicitly opted-in agents and runtime installations are eligible.")
	}
	return 0
}

func runOrganizationDiagnosticsSet(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("diagnostics", "organization set", "Set organization diagnostics mode", stdout, stderr)
	mode := lc.fs.String("mode", "", "diagnostics mode: enabled or opt_in")
	jsonOutput := jsonFlag(lc.fs)
	yes := yesFlag(lc.fs)
	if rc, ok := parseLeaf(lc, args); !ok {
		return rc
	}
	if lc.fs.NArg() != 0 || (*mode != "enabled" && *mode != "opt_in") {
		fmt.Fprintln(stderr, "diagnostics organization set requires --mode enabled|opt_in")
		return 2
	}
	confirmation := "Set organization diagnostics mode to " + *mode + "? Pass --yes to confirm without prompting."
	if *mode == "enabled" {
		confirmation += " This makes all configured agents and installations eligible, but never overrides the local diagnostics opt-out."
	} else {
		confirmation += " Existing explicit agent and installation opt-ins remain eligible."
	}
	if !confirmWrite(stdin, stderr, *yes, confirmation) {
		return 2
	}
	session, ok := openOrgSession("diagnostics organization set", workspaceSelection{}, stderr, client, store)
	if !ok {
		return 1
	}
	request := map[string]any{
		"diagnostics_mode": *mode,
		"update_mask":      map[string][]string{"paths": {"diagnostics_mode"}},
	}
	_, payload, err := session.do(http.MethodPatch, session.orgPath("/diagnostics-settings"), nil, request)
	if err != nil {
		fmt.Fprintf(stderr, "diagnostics organization set: %v\n", err)
		return 1
	}
	if *jsonOutput {
		_, _ = stdout.Write(payload)
		return 0
	}
	var settings diagnosticsSettings
	if err := json.Unmarshal(payload, &settings); err != nil {
		fmt.Fprintf(stderr, "diagnostics organization set: decode response: %v\n", err)
		return 1
	}
	safeFprintf(stdout, "Organization diagnostics mode set to %s.\n", settings.DiagnosticsMode)
	return 0
}

func runAgentDiagnosticsSet(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("diagnostics", "agent", "Set an agent diagnostics opt-in", stdout, stderr)
	workspace := lc.fs.String("workspace", "", "Kei workspace name or ID")
	agentID := lc.fs.String("agent", "", "Kei agent ID")
	optIn := lc.fs.Bool("opt-in", false, "set the agent's explicit diagnostics opt-in")
	jsonOutput := jsonFlag(lc.fs)
	yes := yesFlag(lc.fs)
	if rc, ok := parseLeaf(lc, args); !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "diagnostics agent takes no positional arguments")
		return 2
	}
	if !requireFlags(lc.fs, stderr, "workspace", "agent", "opt-in") {
		return 2
	}
	if _, err := uuid.Parse(*agentID); err != nil {
		fmt.Fprintln(stderr, "diagnostics agent: --agent must be a UUID")
		return 2
	}
	return setDiagnosticsOptIn("diagnostics agent", "agent", *agentID, workspaceSelection{value: *workspace}, *optIn, *jsonOutput, *yes, stdin, stdout, stderr, client, store)
}

func runInstallationDiagnosticsSet(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("diagnostics", "installation", "Set a runtime installation diagnostics opt-in", stdout, stderr)
	installationID := lc.fs.String("installation", "", "Kei runtime installation ID")
	optIn := lc.fs.Bool("opt-in", false, "set the installation's explicit diagnostics opt-in")
	jsonOutput := jsonFlag(lc.fs)
	yes := yesFlag(lc.fs)
	if rc, ok := parseLeaf(lc, args); !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "diagnostics installation takes no positional arguments")
		return 2
	}
	if !requireFlags(lc.fs, stderr, "installation", "opt-in") {
		return 2
	}
	if _, err := uuid.Parse(*installationID); err != nil {
		fmt.Fprintln(stderr, "diagnostics installation: --installation must be a UUID")
		return 2
	}
	return setDiagnosticsOptIn("diagnostics installation", "installation", *installationID, workspaceSelection{}, *optIn, *jsonOutput, *yes, stdin, stdout, stderr, client, store)
}

func setDiagnosticsOptIn(command, resource, id string, selection workspaceSelection, optIn, jsonOutput, yes bool, stdin io.Reader, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	if !confirmWrite(stdin, stderr, yes, fmt.Sprintf("Set %s %s diagnostics opt-in to %t? Pass --yes to confirm without prompting.", resource, id, optIn)) {
		return 2
	}
	session, ok := openOrgSession(command, selection, stderr, client, store)
	if !ok {
		return 1
	}
	path := ""
	query := url.Values{}
	if resource == "agent" {
		path = session.orgPath("/workspaces/" + url.PathEscape(session.workspaceID) + "/agents/" + url.PathEscape(id) + "/diagnostics-settings")
		query.Set("update_mask", "diagnostics_opt_in")
	} else {
		path = session.orgPath("/runtime-installations/" + url.PathEscape(id) + "/diagnostics-settings")
		query.Set("update_mask", "diagnostics_opt_in")
	}
	_, payload, err := session.do(http.MethodPatch, path, query, map[string]bool{"diagnostics_opt_in": optIn})
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", command, err)
		return 1
	}
	if jsonOutput {
		_, _ = stdout.Write(payload)
		return 0
	}
	var settings diagnosticsSettings
	if err := json.Unmarshal(payload, &settings); err != nil {
		fmt.Fprintf(stderr, "%s: decode response: %v\n", command, err)
		return 1
	}
	state := "disabled"
	if settings.DiagnosticsOptIn {
		state = "enabled"
	}
	fmt.Fprintf(stdout, "%s %s diagnostics opt-in %s.\n", resource, id, state)
	return 0
}
