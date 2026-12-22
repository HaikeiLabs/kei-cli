package app

import (
	"fmt"
	"io"
	"sort"
)

// usageEntry is one kei help line: a command's usage and a one-line
// description. Command files register their entries next to the command's
// code with registerUsage; this file only groups and orders what was
// registered, so adding a command never edits a shared line.
type usageEntry struct {
	area    string // which kei help area the entry prints under
	order   int    // position within the area; ties break on usage text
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

// The kei help areas and their print order. A new command slots into an
// existing area; adding an area is a deliberate change to this list.
const (
	usageAreaLogin      = "Login and setup"
	usageAreaRuntimes   = "Runtimes"
	usageAreaWorkspaces = "Workspaces and groups"
	usageAreaPolicies   = "Policies"
	usageAreaConnectors = "Connectors"
	usageAreaAudit      = "Audit"
	usageAreaOther      = "Other"
)

// usageAreaTitles is the area print order.
var usageAreaTitles = []string{
	usageAreaLogin,
	usageAreaRuntimes,
	usageAreaWorkspaces,
	usageAreaPolicies,
	usageAreaConnectors,
	usageAreaAudit,
	usageAreaOther,
}

// usageAreaNotes prints an optional note under an area's entries.
var usageAreaNotes = map[string]string{
	usageAreaRuntimes: agentFlowHelp,
	usageAreaAudit:    "  See https://github.com/HaikeiLabs/kei/blob/main/docs/adr/030-audit-args-encryption.md",
}

// usageRegistry holds every registered entry. registerUsage appends during
// package initialization; usageAreas sorts and groups the registry for
// printing.
var usageRegistry []usageEntry

// registerUsage registers one kei help entry for the command's file and
// returns it, so a command file can write
//
//	var usageConnectors = registerUsage(usageAreaConnectors, 10, "kei connectors ...", "manage connectors")
//
// or collect several entries in a []usageEntry of registerUsage calls.
// Entries print sorted by area, then order, then usage text, so two files
// can register entries in any initialization order and the output stays
// deterministic.
func registerUsage(area string, order int, usage, summary string) usageEntry {
	usageRegistry = append(usageRegistry, usageEntry{area: area, order: order, usage: usage, summary: summary})
	return usageEntry{usage: usage, summary: summary}
}

// usageHelp is the kei help entry for kei help itself, registered from its
// own file like every other entry.
var usageHelp = registerUsage(usageAreaOther, 170, "kei help", "print this help")

// sortUsageEntries sorts entries the way one area prints them: by order,
// then usage text.
func sortUsageEntries(entries []usageEntry) {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].order != entries[j].order {
			return entries[i].order < entries[j].order
		}
		return entries[i].usage < entries[j].usage
	})
}

// usageAreas groups the registered entries by area, in area print order,
// then entry order, then usage text.
func usageAreas() []usageArea {
	byArea := make(map[string][]usageEntry, len(usageAreaTitles))
	for _, e := range usageRegistry {
		byArea[e.area] = append(byArea[e.area], e)
	}
	areas := make([]usageArea, 0, len(usageAreaTitles))
	for _, title := range usageAreaTitles {
		entries := byArea[title]
		if len(entries) == 0 {
			continue
		}
		sortUsageEntries(entries)
		areas = append(areas, usageArea{title: title, entries: entries, note: usageAreaNotes[title]})
	}
	return areas
}

// usageEntryText renders one entry's help line, newline included.
func usageEntryText(e usageEntry) string {
	if e.summary != "" {
		return fmt.Sprintf("  %s — %s\n", e.usage, e.summary)
	}
	return fmt.Sprintf("  %s\n", e.usage)
}

// PrintUsage writes kei help, grouped by area, to w.
func PrintUsage(w io.Writer) {
	fmt.Fprintln(w, "Kei CLI")
	fmt.Fprintln(w, "\nUsage: kei <command> [flags]")
	for _, area := range usageAreas() {
		fmt.Fprintf(w, "\n%s:\n", area.title)
		for _, entry := range area.entries {
			fmt.Fprint(w, usageEntryText(entry))
		}
		if area.note != "" {
			fmt.Fprintln(w, area.note)
		}
	}
	fmt.Fprintln(w, "\nRun \"kei <command> -h\" for a command's flags.")
}
