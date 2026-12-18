package app

import (
	"fmt"
	"io"
)

// usageEntry is one kei help line: a command's usage and a one-line
// description. Entries are defined next to their command's code; this file
// only fixes the area grouping and the order entries print in.
type usageEntry struct {
	usage   string // full usage, starting with "kei <command>"
	summary string // one-line description
}

// usageArea groups entries under one heading in kei help.
type usageArea struct {
	title   string
	entries []usageEntry
	// note is an optional line printed under the entries, as-is. Empty means
	// no note.
	note string
}

// concatUsage concatenates per-file help entries into one area's list.
func concatUsage(lists ...[]usageEntry) []usageEntry {
	var all []usageEntry
	for _, list := range lists {
		all = append(all, list...)
	}
	return all
}

// usageAreas is the whole kei help content. Each command file defines its
// own entries (usage<Command> vars next to the command's code); this list
// only references them, so a new command in an existing file never edits a
// shared usage string again.
var usageAreas = []usageArea{
	{title: "Login and setup", entries: concatUsage(usageLogin, usageSetup, usageConnect, usageLogout, usageUpgrade, usageHarness, usageHarnessOpenWebUI, usageSkills)},
	{title: "Runtimes", entries: concatUsage(usageRuntime, usageRuntimeUpdate, usageRuntimeService, usageDoctor, usageBotList, usageBotInit, usageBotCredential, usageBotAgents, usageBotStatus, usageBotConnections, usageBotUpdate, usageBotDelete, usageBotBind, usageBotRevoke)},
	{title: "Workspaces and groups", entries: concatUsage(usageWorkspaces, usageOverview, usageUsers, usageServicePrincipals, usageAgentsListCreate, usageAgentsMove, usageAgentsDelete, usageGroups, usageGroupsUpdate, usageGroupsChildren, usageGroupsMembers, usageDirectorySync)},
	{title: "Policies", entries: concatUsage(usagePolicy, usagePolicies, usageAccessGrant)},
	{title: "Connectors", entries: concatUsage(usageConnectors, usageConnectorsConnect, usageConnectorsUpdate, usageConnectorsTemplates, usageConnectorsManifests, usageConnectorBindings)},
	{title: "Audit", entries: concatUsage(usageAuditQuery, usageAuditExport, usageAuditKeys, usageAuditDecrypt), note: "  See https://github.com/HaikeiLabs/kei/blob/main/docs/adr/030-audit-args-encryption.md"},
	{title: "Other", entries: concatUsage(usageModelProfiles, usageCredentialStore, usageDiagnostics, usageFeedback, usageDocs, usageVersion, usageHelp)},
}

// usageHelp is the kei help entry for kei help itself.
var usageHelp = []usageEntry{
	{usage: "kei help", summary: "print this help"},
}

// PrintUsage writes kei help, grouped by area, to w.
func PrintUsage(w io.Writer) {
	fmt.Fprintln(w, "Kei CLI")
	fmt.Fprintln(w, "\nUsage: kei <command> [flags]")
	for _, area := range usageAreas {
		fmt.Fprintf(w, "\n%s:\n", area.title)
		for _, entry := range area.entries {
			if entry.summary != "" {
				fmt.Fprintf(w, "  %s — %s\n", entry.usage, entry.summary)
			} else {
				fmt.Fprintf(w, "  %s\n", entry.usage)
			}
		}
		if area.note != "" {
			fmt.Fprintln(w, area.note)
		}
	}
	fmt.Fprintln(w, "\nRun \"kei <command> -h\" for a command's flags.")
}
