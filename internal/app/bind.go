package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/google/uuid"
)

// runBotBindCommand activates an installation after its deployed runtime has
// reported a heartbeat. Binding is intentionally explicit and authenticated
// with the operator's Keychain-backed CLI session.
// usageBotBind is the kei help entry for kei bot bind.
var usageBotBind = registerUsage(usageAreaRuntimes, 160, "kei bot bind --installation ID", "activate an installation after its runtime reports a heartbeat")

func runBotBindCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("bot", "bind", "Bind a runtime installation", stdout, stderr)
	installationID := lc.fs.String("installation", "", "installation ID")
	if rc, ok := parseLeaf(lc, args); !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "bot bind accepts no positional arguments")
		return 2
	}
	if !requireFlags(lc.fs, stderr, "installation") {
		return 2
	}
	if _, err := uuid.Parse(*installationID); err != nil {
		fmt.Fprintln(stderr, "bot bind: --installation must be a UUID")
		return 2
	}
	baseURL, token, ok := loadCLIWebToken(store, stderr)
	if !ok {
		return 1
	}
	orgID, err := organizationIDFromCLIToken(token)
	if err != nil {
		fmt.Fprintf(stderr, "bot bind: %v\n", err)
		return 1
	}
	status, err := getRuntimeInstallationStatus(context.Background(), client, baseURL, token, orgID, *installationID)
	if err != nil {
		fmt.Fprintf(stderr, "bot bind: %v\n", err)
		return 1
	}
	if status.Status == "pending" {
		if status.AgentID == "" {
			workspace := status.WorkspaceID
			if workspace == "" {
				workspace = "W"
			}
			fmt.Fprintf(stderr, "bot bind: no agent yet: run kei bot credential --installation %s --workspace %s\n", *installationID, workspace)
			return 1
		}
		if status.LastHeartbeatAt == nil {
			fmt.Fprintln(stderr, "bot bind: no heartbeat yet: start kei-proxy with that credential, then rerun bind")
			return 1
		}
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, baseURL+"/api/v1/organizations/"+url.PathEscape(orgID)+"/runtime-installations/"+url.PathEscape(*installationID)+":bind", nil)
	if err != nil {
		fmt.Fprintf(stderr, "bot bind: %v\n", err)
		return 1
	}
	req.Header.Set("Authorization", "Bearer "+token)
	statusCode, _, err := doRequest(client, req, 4<<10) // TODO(HAI-362): explicit oversize error, AIP pagination, request_id on creates
	if err != nil {
		fmt.Fprintf(stderr, "bot bind failed: %v\n", err)
		return 1
	}
	if statusCode == http.StatusNotFound {
		fmt.Fprintln(stderr, "bot bind failed: installation not found or not visible in this org")
		return 1
	}
	if statusCode != http.StatusNoContent {
		fmt.Fprintf(stderr, "bot bind failed: returned status %d\n", statusCode)
		return 1
	}
	fmt.Fprintf(stdout, "Bound runtime installation %s.\n", *installationID)
	return 0
}
