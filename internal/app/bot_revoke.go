package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

// usageBotRevoke is the kei help entry for kei bot revoke|disable.
var usageBotRevoke = registerUsage(usageAreaRuntimes, 170, "kei bot revoke|disable INSTALLATION [--workspace WORKSPACE] [--json] [--yes]", "revoke or disable a runtime installation")

func runBotLifecycleCommand(action string, args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("bot", action, strings.Title(action)+" a runtime installation", stdout, stderr).WithArgs("[INSTALLATION]")
	installation := installationFlag(lc.fs)
	workspaceFlagHelp(lc.fs, "Accepted for consistency; this action applies to the entire organization-scoped installation")
	yes := yesFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	if helpRequested(args) {
		lc.printUsage(stdout)
		return 0
	}
	var positional string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		positional = args[0]
		args = args[1:]
	}
	if rc, ok := parseLeaf(lc, args); !ok {
		return rc
	}
	if len(lc.fs.Args()) > 0 {
		if positional != "" || len(lc.fs.Args()) != 1 {
			fmt.Fprintf(stderr, "bot %s: give one installation ID\n", action)
			return 2
		}
		positional = lc.fs.Args()[0]
	}
	if positional != "" && *installation != "" {
		fmt.Fprintf(stderr, "bot %s: give INSTALLATION or --installation, not both\n", action)
		return 2
	}
	id := positional
	if id == "" {
		id = *installation
	}
	if _, err := uuid.Parse(id); err != nil {
		fmt.Fprintf(stderr, "bot %s: installation must be a UUID\n", action)
		return 2
	}
	if !confirmWrite(stdin, stderr, *yes, fmt.Sprintf("%s runtime installation %s? Its token stops working immediately. Pass --yes to confirm without prompting.", strings.Title(action), id)) {
		return 2
	}
	baseURL, token, ok := loadCLIWebToken(store, stderr)
	if !ok {
		return 1
	}
	orgID, err := organizationIDFromCLIToken(token)
	if err != nil {
		fmt.Fprintf(stderr, "bot %s: %v\n", action, err)
		return 1
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, baseURL+"/api/v1/organizations/"+url.PathEscape(orgID)+"/runtime-installations/"+url.PathEscape(id)+":"+action, nil)
	if err != nil {
		fmt.Fprintf(stderr, "bot %s: %v\n", action, err)
		return 1
	}
	req.Header.Set("Authorization", "Bearer "+token)
	status, body, err := doRequest(client, req, 4<<10)
	if err != nil {
		fmt.Fprintf(stderr, "bot %s: request: %v\n", action, err)
		return 1
	}
	switch status {
	case http.StatusNotFound:
		fmt.Fprintf(stderr, "bot %s: runtime installation not found or not visible in this organization\n", action)
		return 1
	case http.StatusForbidden:
		fmt.Fprintf(stderr, "bot %s: organization admin access required (HTTP 403)\n", action)
		return 1
	case http.StatusOK, http.StatusNoContent:
	default:
		fmt.Fprintf(stderr, "bot %s: %s (HTTP %d)\n", action, apiErrorMessage(body), status)
		return 1
	}
	state := "revoked"
	if action == "disable" {
		state = "disabled"
	}
	if *jsonOutput {
		_ = json.NewEncoder(stdout).Encode(map[string]string{"installation_id": id, "status": state, "message": "The runtime's token stops working immediately."})
		return 0
	}
	fmt.Fprintf(stdout, "Runtime installation %s %s. The runtime's token stops working immediately.\n", id, state)
	return 0
}
