package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// ownerConnections says whether an installation may use its owner's own
// connected accounts, and who turned that on.
type ownerConnections struct {
	Enabled    bool   `json:"enabled"`
	EnabledBy  string `json:"enabled_by,omitempty"`
	EnableTime string `json:"enable_time,omitempty"`
}

const (
	enableConnectionsCommand  = "kei bot connections enable"
	disableConnectionsCommand = "kei bot connections disable"

	ownerOnlyHint = "Only the bot's owner, who created or last rotated its credential, can turn this on. If that is someone else, ask them to run: " + enableConnectionsCommand
)

var botConnectionsGroup = commandGroup{
	name: "bot connections",
	commands: []groupCommand{
		{name: "enable", summary: "Let a cli bot use your own connected accounts"},
		{name: "disable", summary: "Stop a cli bot from using its owner's connected accounts"},
	},
	description: `Both take the bot's NAME, as kei bot list shows it. Without NAME they use the bot
this machine is set up with.

This is off for every new credential. Only the bot's owner, who created or last
rotated its credential, can turn it on. The owner or an admin can turn it off.
An owner with a linked chat account is not affected by it.`,
}

// runBotConnections turns the owner's connections on or off. Turning them on
// is the owner's own decision: it needs an answer at a terminal and has no
// --yes, so a script or an agent does not make it by accident.
// usageBotConnections is the kei help entry for kei bot connections.
var usageBotConnections = registerUsage(usageAreaRuntimes, 130, "kei bot connections enable|disable [NAME|--installation ID]", "let a cli bot use your own connected accounts; default: the bot on this machine")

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
	sel, code, ok := parseBotSelector(newCommandFlags("bot", "connections "+sub, summary, stdout, stderr).WithArgs("[NAME]"), rest)
	if !ok {
		return code
	}
	session, ok := openAPISession(command, stderr, client, store)
	if !ok {
		return 1
	}
	sel.platform = "cli"
	id, code, ok := sel.find(command, session, stderr)
	if !ok {
		return code
	}
	bot, label, err := session.bot(id)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", command, err)
		return 1
	}
	if bot.Platform != "cli" {
		fmt.Fprintf(stderr, "%s: %s is a %s bot; this setting is only for cli bots\n", command, label, bot.Platform)
		return 1
	}
	if !enable {
		if _, err := session.setOwnerConnections(id, false); err != nil {
			fmt.Fprintf(stderr, "%s: %s: %v\n", command, label, err)
			return 1
		}
		fmt.Fprintf(stdout, "Turned off. Kei no longer gives the bot %s access to its owner's connected accounts. A running agent can keep using access it already has for about a minute, and a provider token it already holds until that expires.\n", label)
		return 0
	}
	if bot.OwnerConnections == nil {
		fmt.Fprintf(stderr, "%s: %s has no credential yet, or this Kei server does not support this setting\n", command, label)
		return 1
	}
	if bot.OwnerConnections.Enabled {
		fmt.Fprintf(stdout, "The bot %s can already use its owner's connected accounts.\n", label)
		return 0
	}
	if !interactive {
		fmt.Fprintf(stderr, "%s: this needs your own answer for %s; run it yourself in a terminal\n", command, label)
		return 2
	}
	if !askOwnerConnections(stdin, stderr, label) {
		fmt.Fprintln(stderr, "Nothing changed.")
		return 1
	}
	if status, err := session.setOwnerConnections(id, true); err != nil {
		fmt.Fprintf(stderr, "%s: %s: %v\n", command, label, err)
		if status == http.StatusForbidden {
			fmt.Fprintln(stderr, ownerOnlyHint)
		}
		return 1
	}
	printOwnerConnectionsOn(stdout, label)
	return 0
}

// askOwnerConnections says what turning it on allows and reads the answer. Only
// a typed yes and Enter allow it; the end of the input does not.
func askOwnerConnections(stdin io.Reader, stderr io.Writer, label string) bool {
	fmt.Fprintf(stderr, `
This lets the agent on the bot %s use YOUR connected accounts
(for example your email) in that workspace.
Only turn this on if you are the only person who uses this agent: everyone who
uses it, or has its credential, can use your accounts too.
Rotating the credential turns it off again.
Allow this? [y/N] `, label)
	answer, err := readLine(stdin)
	if err != nil {
		fmt.Fprintln(stderr)
		return false
	}
	return isYes(answer)
}

func printOwnerConnectionsOn(stdout io.Writer, label string) {
	fmt.Fprintf(stdout, "The bot %s can now use your connected accounts. To turn it off: %s\n", label, disableConnectionsCommand)
}

// setOwnerConnections makes the change and checks that the server confirms it.
func (s *apiSession) setOwnerConnections(id string, enable bool) (int, error) {
	method := ":disableOwnerConnections"
	if enable {
		method = ":enableOwnerConnections"
	}
	status, payload, err := s.do(http.MethodPost, "/api/v1/organizations/"+url.PathEscape(s.orgID)+"/runtime-installations/"+url.PathEscape(id)+method, nil, nil)
	if err != nil {
		return status, err
	}
	var got struct {
		OwnerConnections *ownerConnections `json:"owner_connections"`
	}
	if json.Unmarshal(payload, &got) != nil || got.OwnerConnections == nil || got.OwnerConnections.Enabled != enable {
		return status, errors.New("the server did not confirm the change; check it with kei bot status")
	}
	return status, nil
}

// connectOwnerConnections asks, after setup worked, whether the new agent may
// use the person's own connected accounts. It never fails kei connect, and
// --yes never answers it.
func connectOwnerConnections(f *connectFlow) {
	session, ok := openAPISession("connect", f.stderr, f.client, f.store)
	if !ok {
		return
	}
	unknown := func(err error) {
		fmt.Fprintf(f.stderr, "Setup is done, but Kei could not check whether this agent may use your connected accounts: %v\nTo turn it on later: %s\n", err, enableConnectionsCommand)
	}
	id, err := machineInstallation(session)
	if err != nil {
		unknown(err)
		return
	}
	bot, label, err := session.bot(id)
	if err != nil {
		unknown(err)
		return
	}
	switch {
	case bot.OwnerConnections == nil:
		fmt.Fprintln(f.stderr, "Setup is done. This Kei server does not support letting the agent use your own connected accounts this way.")
	case bot.OwnerConnections.Enabled:
		fmt.Fprintf(f.stdout, "The bot %s can already use its owner's connected accounts. To turn it off: %s\n", label, disableConnectionsCommand)
	case f.yes || !f.interactive:
		fmt.Fprintf(f.stdout, "This agent can't use your own connected accounts. To allow it, run this yourself in a terminal: %s\n", enableConnectionsCommand)
	case !askOwnerConnections(f.stdin, f.stderr, label):
		fmt.Fprintf(f.stdout, "This agent can't use your own connected accounts. To allow it later: %s\n", enableConnectionsCommand)
	default:
		status, err := session.setOwnerConnections(id, true)
		if err == nil {
			printOwnerConnectionsOn(f.stdout, label)
			return
		}
		fmt.Fprintf(f.stderr, "Setup is done, but Kei did not confirm that the agent may use your connected accounts: %v\n", err)
		if status == http.StatusForbidden {
			fmt.Fprintln(f.stderr, ownerOnlyHint)
			return
		}
		fmt.Fprintf(f.stderr, "It is probably still off. Try again with: %s\n", enableConnectionsCommand)
	}
}
