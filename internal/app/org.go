package app

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"text/tabwriter"
)

// organization is what kei org shows. Its name is read only: the API has no
// conforming route to change it.
type organization struct {
	ID                    string  `json:"id"`
	Name                  string  `json:"name"`
	CreatedAt             string  `json:"created_at"`
	DesiredRuntimeRelease *string `json:"desired_runtime_release"`
	RuntimeUpdateMode     string  `json:"runtime_update_mode"`
}

func (o organization) label() string { return terminalSafe(o.Name + " (" + o.ID + ")") }

func (o organization) release() string {
	if o.DesiredRuntimeRelease == nil || *o.DesiredRuntimeRelease == "" {
		return "none"
	}
	return terminalSafe(*o.DesiredRuntimeRelease)
}

type organizationSettings struct {
	AuditEscrowEnabled bool `json:"audit_escrow_enabled"`
}

func (s organizationSettings) escrow() string {
	if s.AuditEscrowEnabled {
		return "on"
	}
	return "off"
}

var orgGroup = commandGroup{
	name: "org",
	commands: []groupCommand{
		{name: "get", summary: "Show your organization"},
		{name: "update", summary: "Change the runtime update policy of your organization"},
		{name: "settings", summary: "Show or change organization settings"},
	},
}

var orgSettingsGroup = commandGroup{
	name: "org settings",
	commands: []groupCommand{
		{name: "get", summary: "Show the organization's settings"},
		{name: "update", summary: "Change the organization's settings"},
	},
}

// usageOrg holds the kei help entries for kei org.
var usageOrg = []usageEntry{
	registerUsage(usageAreaWorkspaces, 5, "kei org get [--json] | update [--runtime-update-mode report|notify] [--desired-runtime-release VERSION|none] [--json] [--yes]", "show your organization or change its runtime update policy"),
	registerUsage(usageAreaWorkspaces, 6, "kei org settings get [--json] | update --audit-escrow on|off [--json] [--yes]", "show or change organization settings"),
}

func runOrgCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := orgGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "get":
		return runOrgGet(rest, stdout, stderr, client, store)
	case "update":
		return runOrgUpdate(rest, stdout, stderr, stdin, client, store)
	case "settings":
		return runOrgSettings(rest, stdout, stderr, stdin, client, store)
	default:
		panic("unexpected subcommand: " + sub)
	}
}

func runOrgSettings(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := orgSettingsGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "get":
		return runOrgSettingsGet(rest, stdout, stderr, client, store)
	case "update":
		return runOrgSettingsUpdate(rest, stdout, stderr, stdin, client, store)
	default:
		panic("unexpected subcommand: " + sub)
	}
}

// orgRequest reads or patches the organization (suffix "") or its settings
// ("/settings") and decodes the answer into out. The mask goes in the query:
// the settings route reads a mask in the body only by consuming the body.
func orgRequest(session *apiSession, method, suffix string, mask []string, body, out any) ([]byte, error) {
	query := url.Values{}
	if len(mask) > 0 {
		query.Set("update_mask", strings.Join(mask, ","))
	}
	_, payload, err := session.do(method, "/api/v1/organizations/"+url.PathEscape(session.orgID)+suffix, query, body)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(payload, out); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return payload, nil
}

// parseOrgLeaf parses the flags of a command without positional arguments.
func parseOrgLeaf(lc leafCommand, args []string) (int, bool) {
	if rc, ok := parseLeaf(lc, args); !ok {
		return rc, false
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintf(lc.stderr, "%s %s takes no positional arguments\n", lc.group, lc.name)
		return 2, false
	}
	return 0, true
}

func orgFailed(command string, err error, stderr io.Writer) int {
	fmt.Fprintf(stderr, "%s: %s\n", command, terminalSafe(err.Error()))
	return 1
}

func runOrgGet(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	const command = "org get"
	lc := newCommandFlags("org", "get", "Show your organization", stdout, stderr)
	jsonOutput := jsonFlag(lc.fs)
	if rc, ok := parseOrgLeaf(lc, args); !ok {
		return rc
	}
	session, ok := openAPISession(command, stderr, client, store)
	if !ok {
		return 1
	}
	var org organization
	payload, err := orgRequest(session, http.MethodGet, "", nil, nil, &org)
	if err != nil {
		return orgFailed(command, err, stderr)
	}
	if *jsonOutput {
		return writeIndentedJSON(stdout, stderr, command, payload)
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "ID:\t%s\nName:\t%s\nCreated:\t%s\nDesired runtime release:\t%s\nRuntime update mode:\t%s\n",
		terminalSafe(org.ID), terminalSafe(org.Name), terminalSafe(org.CreatedAt), org.release(), terminalSafe(org.RuntimeUpdateMode))
	_ = tw.Flush()
	return 0
}

func runOrgUpdate(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	const command = "org update"
	lc := newCommandFlags("org", "update", "Change the runtime update policy of your organization", stdout, stderr)
	mode := lc.fs.String("runtime-update-mode", "", "report: show outdated runtimes to admins; notify: also show a notice to people on those runtimes")
	release := lc.fs.String("desired-runtime-release", "", "oldest kei-proxy version that counts as up to date, or none")
	yes := yesFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	if rc, ok := parseOrgLeaf(lc, args); !ok {
		return rc
	}
	given := map[string]bool{}
	lc.fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	setMode, setRelease := given["runtime-update-mode"], given["desired-runtime-release"]
	switch {
	case !setMode && !setRelease:
		fmt.Fprintf(stderr, "%s: give --runtime-update-mode, --desired-runtime-release or both\n", command)
		return 2
	case setMode && *mode != "report" && *mode != "notify":
		fmt.Fprintf(stderr, "%s: --runtime-update-mode must be report or notify\n", command)
		return 2
	case setRelease && strings.TrimSpace(*release) == "":
		fmt.Fprintf(stderr, "%s: --desired-runtime-release needs a version, or none to require no version\n", command)
		return 2
	}
	session, ok := openAPISession(command, stderr, client, store)
	if !ok {
		return 1
	}
	var org organization
	if _, err := orgRequest(session, http.MethodGet, "", nil, nil, &org); err != nil {
		return orgFailed(command, err, stderr)
	}
	body := map[string]any{}
	var mask, changes []string
	if setRelease {
		body["desired_runtime_release"] = nil
		if *release != "none" {
			body["desired_runtime_release"] = *release
		}
		mask = append(mask, "desired_runtime_release")
		changes = append(changes, fmt.Sprintf("the desired runtime release from %s to %s", org.release(), terminalSafe(*release)))
	}
	if setMode {
		body["runtime_update_mode"] = *mode
		mask = append(mask, "runtime_update_mode")
		changes = append(changes, fmt.Sprintf("the runtime update mode from %s to %s", terminalSafe(org.RuntimeUpdateMode), *mode))
	}
	if !confirmWrite(stdin, stderr, *yes, fmt.Sprintf("Change %s for organization %s? This applies to every runtime of the organization. It installs nothing. Pass --yes to confirm without prompting.", strings.Join(changes, " and "), org.label())) {
		return 2
	}
	updated := org
	payload, err := orgRequest(session, http.MethodPatch, "", mask, body, &updated)
	if err != nil {
		return orgFailed(command, err, stderr)
	}
	if *jsonOutput {
		return writeIndentedJSON(stdout, stderr, command, payload)
	}
	fmt.Fprintf(stdout, "Updated organization %s: desired runtime release %s, runtime update mode %s.\n", org.label(), updated.release(), terminalSafe(updated.RuntimeUpdateMode))
	return 0
}

func runOrgSettingsGet(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	const command = "org settings get"
	lc := newCommandFlags("org settings", "get", "Show the organization's settings", stdout, stderr)
	jsonOutput := jsonFlag(lc.fs)
	if rc, ok := parseOrgLeaf(lc, args); !ok {
		return rc
	}
	session, ok := openAPISession(command, stderr, client, store)
	if !ok {
		return 1
	}
	var settings organizationSettings
	payload, err := orgRequest(session, http.MethodGet, "/settings", nil, nil, &settings)
	if err != nil {
		return orgFailed(command, err, stderr)
	}
	if *jsonOutput {
		return writeIndentedJSON(stdout, stderr, command, payload)
	}
	safeFprintf(stdout, "Audit escrow: %s\n", settings.escrow())
	return 0
}

func runOrgSettingsUpdate(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	const command = "org settings update"
	lc := newCommandFlags("org settings", "update", "Change the organization's settings", stdout, stderr)
	escrow := lc.fs.String("audit-escrow", "", "on: Kei may hold a key that decrypts the tool-call arguments in audit records; off: only your own keys do (required)")
	yes := yesFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	if rc, ok := parseOrgLeaf(lc, args); !ok {
		return rc
	}
	if *escrow != "on" && *escrow != "off" {
		fmt.Fprintf(stderr, "%s: --audit-escrow must be on or off\n", command)
		return 2
	}
	session, ok := openAPISession(command, stderr, client, store)
	if !ok {
		return 1
	}
	var org organization
	if _, err := orgRequest(session, http.MethodGet, "", nil, nil, &org); err != nil {
		return orgFailed(command, err, stderr)
	}
	var settings organizationSettings
	payload, err := orgRequest(session, http.MethodGet, "/settings", nil, nil, &settings)
	if err != nil {
		return orgFailed(command, err, stderr)
	}
	state := "already"
	if settings.escrow() != *escrow {
		effect := "This lets Kei add a key that Kei holds to new audit records, so that Kei can decrypt the tool-call arguments in them, not only you."
		if *escrow == "off" {
			effect = "Kei's key is no longer added to new audit records, so only your own keys can decrypt the tool-call arguments in them. Records already encrypted for Kei's key do not change."
		}
		if !confirmWrite(stdin, stderr, *yes, fmt.Sprintf("Turn %s audit escrow for organization %s? %s This applies to every workspace, and to the calls of every user and agent. Pass --yes to confirm without prompting.", *escrow, org.label(), effect)) {
			return 2
		}
		payload, err = orgRequest(session, http.MethodPatch, "/settings", []string{"audit_escrow_enabled"}, map[string]bool{"audit_escrow_enabled": *escrow == "on"}, &settings)
		if err != nil {
			return orgFailed(command, err, stderr)
		}
		state = "now"
	}
	if *jsonOutput {
		return writeIndentedJSON(stdout, stderr, command, payload)
	}
	safeFprintf(stdout, "Audit escrow is %s %s for organization %s.\n", state, settings.escrow(), org.label())
	return 0
}
