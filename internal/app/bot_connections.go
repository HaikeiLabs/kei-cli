package app

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

// ownerConnections says whether an installation may use its owner's own
// connected accounts, and who turned that on.
type ownerConnections struct {
	Enabled    bool   `json:"enabled"`
	EnabledBy  string `json:"enabled_by,omitempty"`
	EnableTime string `json:"enable_time,omitempty"`
}

const ownerConnectionsWarning = `This lets the agent on installation %s use YOUR connected accounts
(for example your email) in its workspace.
Anyone who has its credential can use them too.
Only you, the installation's owner, can turn this on. Rotating the credential turns it off.
`

var botConnectionsGroup = commandGroup{
	name: "bot connections",
	commands: []groupCommand{
		{name: "enable", summary: "Let a cli bot use your own connected accounts"},
		{name: "disable", summary: "Stop a cli bot from using its owner's connected accounts"},
	},
	description: `This is off for every new credential. Only the bot's owner, who created or last
rotated its credential, can turn it on. The owner or an admin can turn it off.
An owner with a linked chat account is not affected by it.`,
}

// runBotConnections turns the owner's connections on or off. Turning them on
// is the owner's own decision: it needs an answer at a terminal and has no
// --yes, so a script or an agent does not make it by accident.
func runBotConnections(args []string, stdout, stderr io.Writer, stdin io.Reader, interactive bool, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := botConnectionsGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	enable := sub == "enable"
	command, summary := "bot connections "+sub, botConnectionsGroup.commands[1].summary
	if enable {
		summary = botConnectionsGroup.commands[0].summary
	}
	lc := newCommandFlags("bot", "connections "+sub, summary, stdout, stderr)
	installation := installationFlag(lc.fs)
	if rc, ok := parseLeaf(lc, rest); !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, command+" accepts no positional arguments")
		return 2
	}
	if !requireFlags(lc.fs, stderr, "installation") {
		return 2
	}
	id, err := uuid.Parse(*installation)
	if err != nil {
		fmt.Fprintln(stderr, command+": --installation must be a UUID")
		return 2
	}
	session, ok := openAPISession(command, stderr, client, store)
	if !ok {
		return 1
	}
	if enable {
		fmt.Fprintf(stderr, ownerConnectionsWarning, id)
		if !interactive {
			fmt.Fprintln(stderr, command+" needs your answer; run it yourself in a terminal")
			return 2
		}
		fmt.Fprint(stderr, "Allow this? [y/N] ")
		answer, _ := bufio.NewReader(stdin).ReadString('\n')
		if answer = strings.TrimSpace(answer); !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes") {
			fmt.Fprintln(stderr, "nothing changed")
			return 1
		}
	}
	_, payload, err := session.do(http.MethodPost, "/api/v1/organizations/"+url.PathEscape(session.orgID)+"/runtime-installations/"+id.String()+":"+sub+"OwnerConnections", nil, nil)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", command, err)
		return 1
	}
	var got struct {
		OwnerConnections *ownerConnections `json:"owner_connections"`
	}
	if json.Unmarshal(payload, &got) != nil || got.OwnerConnections == nil || got.OwnerConnections.Enabled != enable {
		fmt.Fprintf(stderr, "%s: unexpected answer; check kei bot status --installation %s\n", command, id)
		return 1
	}
	if enable {
		fmt.Fprintf(stdout, "Installation %s can now use your connected accounts. Turn it off with: kei bot connections disable --installation %s\n", id, id)
	} else {
		fmt.Fprintf(stdout, "Installation %s can no longer use its owner's connected accounts.\n", id)
	}
	return 0
}
