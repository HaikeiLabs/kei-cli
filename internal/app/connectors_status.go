package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/HaikeiLabs/kei-connector-contracts/contract"
)

// usageConnectorsStatus is the kei help entry for kei connectors enable and
// disable.
var usageConnectorsStatus = registerUsage(usageAreaConnectors, 35, "kei connectors enable|disable CONNECTOR --workspace WORKSPACE [--yes] [--json]", "turn a connector on or off (status active or suspended; org admin)")

// connectorStatusChange is one of the two status changes the CLI offers.
type connectorStatusChange struct {
	command string          // enable or disable
	status  contract.Status // the status the catalog is asked to set
	past    string          // enabled or disabled, for the result line
	confirm bool            // ask before sending
}

var (
	connectorEnable  = connectorStatusChange{command: "enable", status: contract.StatusActive, past: "enabled"}
	connectorDisable = connectorStatusChange{command: "disable", status: contract.StatusSuspended, past: "disabled", confirm: true}
)

// runConnectorsSetStatus changes a connector's status with the catalog's AIP
// field update: PATCH /api/v1/data-connectors/{id}?update_mask=status with a
// body carrying only status. The catalog lets organization owners and
// admins do this and answers with the updated connector.
func runConnectorsSetStatus(change connectorStatusChange, args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	summary := "Enable a suspended connector"
	if change.confirm {
		summary = "Disable (suspend) a connector"
	}
	lc := newCommandFlags("connectors", change.command, summary, stdout, stderr).WithArgs("CONNECTOR")
	workspace := workspaceFlag(lc.fs)
	yes := yesFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	arg, rc, ok := parseConnectorLeaf(lc, args)
	if !ok {
		return rc
	}
	ws, ok := requireConnectorWorkspace(change.command, *workspace, stderr)
	if !ok || !requireConnectorArg(change.command, arg, stderr) {
		return 2
	}
	session, ok := openConnectorSession(change.command, ws, stderr, client, store)
	if !ok {
		return 1
	}
	id, ok := resolveConnectorArg(change.command, session, arg, stderr)
	if !ok {
		return 1
	}
	if change.confirm && !confirmWrite(stdin, stderr, *yes, fmt.Sprintf("Disable connector %s? Every agent and user call through it is denied until it is enabled again. Pass --yes to confirm without prompting.", id)) {
		return 2
	}

	body := struct {
		Status contract.Status `json:"status"`
	}{Status: change.status}
	query := url.Values{"update_mask": {"status"}}
	payload, err := session.doPathWithQuery(http.MethodPatch, "/api/v1/data-connectors/"+url.PathEscape(id), query, body)
	if err != nil {
		fmt.Fprintf(stderr, "connectors %s: %s\n", change.command, terminalSafe(err.Error()))
		return 1
	}
	if *jsonOutput {
		_, _ = stdout.Write(payload)
		return 0
	}
	var updated connector
	if err := json.Unmarshal(payload, &updated); err != nil {
		updated = connector{}
	}
	status := updated.Status
	if status == "" {
		status = string(change.status)
	}
	label := updated.DisplayName
	if label == "" {
		label = updated.Name
	}
	if label != "" {
		label = " (" + label + ")"
	}
	fmt.Fprintf(stdout, "Connector %s%s %s; status is now %s.\n", id, terminalSafe(label), change.past, terminalSafe(status))
	return 0
}
