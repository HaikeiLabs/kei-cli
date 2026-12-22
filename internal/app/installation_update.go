package app

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

// usageBotUpdate is the kei help entry for kei bot update.
var usageBotUpdate = registerUsage(usageAreaRuntimes, 140, "kei bot update --installation ID --name NAME", "rename a runtime installation")

func runBotUpdateCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	flags := flag.NewFlagSet("bot update", flag.ContinueOnError)
	flags.SetOutput(stderr)
	installationID := flags.String("installation", "", "Kei installation ID")
	name := flags.String("name", "", "new installation name")
	ephemeral := flags.Bool("ephemeral", false, "mark a job-scoped runtime, such as a CI runner, that runs only during jobs; --ephemeral=false clears it")
	// The installation may also come first, as in "bot update ID --ephemeral".
	var positional string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		positional, args = args[0], args[1:]
	}
	if err := flags.Parse(args); err != nil {
		return 2
	}
	set := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if positional != "" {
		if *installationID != "" && *installationID != positional {
			fmt.Fprintln(stderr, "bot update: give the installation once, as INSTALLATION or --installation")
			return 2
		}
		*installationID = positional
	}
	displayName := strings.TrimSpace(*name)
	if flags.NArg() != 0 || *installationID == "" || (!set["name"] && !set["ephemeral"]) || (set["name"] && displayName == "") {
		fmt.Fprintln(stderr, "bot update requires INSTALLATION (or --installation ID) and --name NAME, --ephemeral[=false], or both")
		return 2
	}
	if _, err := uuid.Parse(*installationID); err != nil {
		fmt.Fprintln(stderr, "bot update: --installation must be a UUID")
		return 2
	}
	if len([]rune(displayName)) > 255 {
		fmt.Fprintln(stderr, "bot update: --name must be 255 characters or fewer")
		return 2
	}
	fields := map[string]any{}
	var mask []string
	if set["name"] {
		fields["display_name"] = displayName
		mask = append(mask, "display_name")
	}
	if set["ephemeral"] {
		fields["ephemeral"] = *ephemeral
		mask = append(mask, "ephemeral")
	}
	baseURL, token, ok := loadCLIWebToken(store, stderr)
	if !ok {
		return 1
	}
	orgID, err := organizationIDFromCLIToken(token)
	if err != nil {
		fmt.Fprintf(stderr, "bot update: %v\n", err)
		return 1
	}
	body, err := json.Marshal(fields)
	if err != nil {
		fmt.Fprintf(stderr, "bot update: encode request: %v\n", err)
		return 1
	}
	endpoint := baseURL + "/api/v1/organizations/" + url.PathEscape(orgID) + "/runtime-installations/" + url.PathEscape(*installationID) + "?update_mask=" + url.QueryEscape(strings.Join(mask, ","))
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPatch, endpoint, bytes.NewReader(body))
	if err != nil {
		fmt.Fprintf(stderr, "bot update: build request: %v\n", err)
		return 1
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	status, response, err := doRequest(client, req)
	if err != nil {
		fmt.Fprintf(stderr, "bot update: request: %v\n", err)
		return 1
	}
	switch status {
	case http.StatusOK:
		if set["name"] {
			fmt.Fprintf(stdout, "Renamed runtime installation %s to %q.\n", *installationID, displayName)
		}
		if set["ephemeral"] {
			if *ephemeral {
				fmt.Fprintf(stdout, "Runtime installation %s is now ephemeral: it is expected to run only during jobs.\n", *installationID)
			} else {
				fmt.Fprintf(stdout, "Runtime installation %s is not ephemeral.\n", *installationID)
			}
		}
		return 0
	case http.StatusNotFound:
		fmt.Fprintln(stderr, "bot update: runtime installation not found")
	case http.StatusConflict:
		fmt.Fprintln(stderr, "bot update: another installation already uses that name")
	default:
		fmt.Fprintf(stderr, "bot update returned %d", status)
		if len(response) > 0 {
			fmt.Fprintf(stderr, ": %s", terminalSafe(strings.TrimSpace(string(response))))
		}
		fmt.Fprintln(stderr)
	}
	return 1
}
