package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/google/uuid"
)

// botSelector is the bot a command names: by display name, by installation ID,
// or neither, which means the bot this machine is set up with.
type botSelector struct {
	name         string
	installation string
	platform     string // only these bots can be chosen; "" for any
}

// parseBotSelector parses "[NAME] [--installation ID]". An empty NAME or ID,
// such as an unset shell variable, is an error and never means this machine.
func parseBotSelector(lc leafCommand, args []string) (botSelector, int, bool) {
	var sel botSelector
	installation := installationFlag(lc.fs)
	var names []string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		names, args = args[:1], args[1:]
	}
	if rc, ok := parseLeaf(lc, args); !ok {
		return sel, rc, false
	}
	names = append(names[:len(names):len(names)], lc.fs.Args()...)
	command := lc.group + " " + lc.name
	byID := false
	lc.fs.Visit(func(f *flag.Flag) { byID = byID || f.Name == "installation" })
	switch {
	case len(names) > 1:
		fmt.Fprintln(lc.stderr, command+" accepts at most one NAME")
	case len(names) == 1 && byID:
		fmt.Fprintln(lc.stderr, command+": give NAME or --installation, not both")
	case len(names) == 1 && strings.TrimSpace(names[0]) == "":
		fmt.Fprintln(lc.stderr, command+": NAME must not be empty")
	case byID:
		id, err := uuid.Parse(*installation)
		if err != nil {
			fmt.Fprintln(lc.stderr, command+": --installation must be a UUID")
			return sel, 2, false
		}
		sel.installation = id.String()
		return sel, 0, true
	default:
		if len(names) == 1 {
			sel.name = names[0]
		}
		return sel, 0, true
	}
	return sel, 2, false
}

// find returns the installation ID of the selected bot. It never picks one bot
// out of several: it lists them and returns false.
func (sel botSelector) find(command string, session *apiSession, stderr io.Writer) (string, int, bool) {
	if sel.installation != "" {
		return sel.installation, 0, true
	}
	if sel.name == "" {
		id, err := machineInstallation(session)
		if err == nil {
			return id, 0, true
		}
		if !errors.Is(err, errNoMachineBot) {
			fmt.Fprintf(stderr, "%s: %v\n", command, err)
			return "", 1, false
		}
	}
	bots, _, err := listBotInstallations(context.Background(), session.client, session.baseURL, session.token, session.orgID, true)
	if err != nil {
		if errors.Is(err, errNotOrganizationAdmin) {
			err = errors.New("only an organization admin can look up a bot by name; run it without NAME on the machine the bot is set up on, or use --installation ID")
		}
		fmt.Fprintf(stderr, "%s: %v\n", command, err)
		return "", 1, false
	}
	var matches []botInstallation
	for _, bot := range bots {
		if (sel.name != "" && bot.DisplayName == sel.name) || (sel.name == "" && (sel.platform == "" || bot.Platform == sel.platform)) {
			matches = append(matches, bot)
		}
	}
	switch {
	case sel.name == "" && len(matches) == 0:
		fmt.Fprintf(stderr, "%s: this machine is not set up with a bot, and there is none to choose; set one up with kei connect\n", command)
	case sel.name == "":
		fmt.Fprintf(stderr, "%s: this machine is not set up with a bot. Give the NAME of one of these:\n", command)
		session.printBots(stderr, matches, false)
	case len(matches) == 0:
		safeFprintf(stderr, "%s: no bot is named %q; see kei bot list --all\n", command, sel.name)
	case len(matches) > 1:
		safeFprintf(stderr, "%s: more than one bot is named %q. Choose one with --installation ID:\n", command, sel.name)
		session.printBots(stderr, matches, true)
	default:
		return matches[0].ID, 0, true
	}
	return "", 2, false
}

var errNoMachineBot = errors.New("this machine is not set up with a bot")

// machineInstallation asks Kei which installation this machine's runtime
// credential belongs to.
func machineInstallation(session *apiSession) (string, error) {
	path, err := defaultConfigPath()
	if err != nil {
		return "", err
	}
	config, err := loadRuntimeConfig(path)
	if errors.Is(err, os.ErrNotExist) || (err == nil && config.RuntimeToken == "") {
		return "", errNoMachineBot
	}
	if err != nil {
		return "", fmt.Errorf("read this machine's setup: %w", err)
	}
	identity, err := verifyRuntimeToken(context.Background(), session.client, config.ControlPlaneURL, config.RuntimeToken)
	if err != nil {
		return "", fmt.Errorf("could not identify the bot on this machine: %w", err)
	}
	if identity.OrgID != session.orgID {
		return "", errors.New("the bot on this machine belongs to another organization than your login; run kei login for that organization")
	}
	return identity.ID, nil
}

func (s *apiSession) printBots(w io.Writer, bots []botInstallation, withID bool) {
	names := s.workspaceNames()
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for _, bot := range bots {
		var workspaces []string
		for _, id := range bot.WorkspaceIDs {
			if name := names[id]; name != "" {
				id = name
			}
			workspaces = append(workspaces, id)
		}
		row := safeSprintf("  %q\tworkspace %s", bot.DisplayName, strings.Join(workspaces, ", "))
		if len(workspaces) == 0 {
			row = safeSprintf("  %q\tno workspace", bot.DisplayName)
		}
		if withID {
			row += "\t" + terminalSafe(bot.ID)
		}
		fmt.Fprintln(tw, row)
	}
	_ = tw.Flush()
}

// workspaceNames maps workspace IDs to names. It is for messages only, so it is
// empty when the names cannot be read.
func (s *apiSession) workspaceNames() map[string]string {
	names := map[string]string{}
	workspaces, err := listWorkspaces(context.Background(), s.client, s.baseURL, s.token)
	if err != nil {
		return names
	}
	for _, w := range workspaces {
		names[w.ID] = w.Name
	}
	return names
}

// bot reads one bot and the text that names it in messages.
func (s *apiSession) bot(id string) (*runtimeInstallationStatus, string, error) {
	bot, err := getRuntimeInstallationStatus(context.Background(), s.client, s.baseURL, s.token, s.orgID, id)
	if err != nil {
		return nil, "", err
	}
	label := fmt.Sprintf("%q", bot.DisplayName)
	if name := s.workspaceNames()[bot.WorkspaceID]; name != "" {
		label += fmt.Sprintf(" in workspace %q", name)
	}
	return bot, label, nil
}

// readLine reads up to and including the next newline, one byte at a time, so
// the next question on the same input still finds its own answer.
func readLine(r io.Reader) (string, error) {
	var line []byte
	b := make([]byte, 1)
	for {
		n, err := r.Read(b)
		if n == 1 {
			if b[0] == '\n' {
				return string(line), nil
			}
			line = append(line, b[0])
		}
		if err != nil {
			return string(line), err
		}
	}
}

func isYes(answer string) bool {
	answer = strings.TrimSpace(answer)
	return strings.EqualFold(answer, "y") || strings.EqualFold(answer, "yes")
}
