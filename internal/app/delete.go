package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/google/uuid"
)

// usageBotDelete is the kei help entry for kei bot delete.
var usageBotDelete = registerUsage(usageAreaRuntimes, 150, "kei bot delete INSTALLATION --yes", "delete a runtime installation")

func runBotDeleteCommand(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("bot", "delete", "Delete a runtime installation", stdout, stderr).WithArgs("INSTALLATION")
	yes := yesFlag(lc.fs)
	jsonOutput := jsonFlag(lc.fs)
	if helpRequested(args) {
		lc.printUsage(lc.stdout)
		return 0
	}
	pos, err := parsePositionals(lc.fs, args, 1)
	if err != nil {
		fmt.Fprintln(stderr, "bot delete requires an installation ID")
		return 2
	}
	if _, err := uuid.Parse(pos[0]); err != nil {
		fmt.Fprintln(stderr, "bot delete: INSTALLATION must be a UUID")
		return 2
	}
	if !confirmWrite(stdin, stderr, *yes, fmt.Sprintf("Delete runtime installation %s? This permanently removes it; revoke its credential first. Pass --yes to confirm without prompting.", pos[0])) {
		return 2
	}
	baseURL, token, ok := loadCLIWebToken(store, stderr)
	if !ok {
		return 1
	}
	orgID, err := organizationIDFromCLIToken(token)
	if err != nil {
		fmt.Fprintf(stderr, "bot delete: %v\n", err)
		return 1
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodDelete, baseURL+"/api/v1/organizations/"+url.PathEscape(orgID)+"/runtime-installations/"+url.PathEscape(pos[0]), nil)
	if err != nil {
		fmt.Fprintf(stderr, "bot delete: build request: %v\n", err)
		return 1
	}
	req.Header.Set("Authorization", "Bearer "+token)
	statusCode, body, err := doRequest(client, req) // TODO(HAI-362): AIP pagination, request_id on creates
	if err != nil {
		fmt.Fprintf(stderr, "bot delete: request: %v\n", err)
		return 1
	}
	if statusCode != http.StatusOK && statusCode != http.StatusNoContent {
		fmt.Fprintf(stderr, "bot delete: %s (HTTP %d)\n", apiErrorMessage(body), statusCode)
		if statusCode == http.StatusConflict {
			fmt.Fprintf(stderr, "Revoke its credential first; this stops the installation at once: kei bot revoke %s\n", pos[0])
		}
		return 1
	}
	if *jsonOutput {
		if len(body) > 0 {
			_, _ = stdout.Write(body)
			if body[len(body)-1] != '\n' {
				fmt.Fprintln(stdout)
			}
		}
		return 0
	}
	fmt.Fprintf(stdout, "Deleted runtime installation %s.\n", pos[0])
	return 0
}
