package app

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"text/tabwriter"
)

// usageGroupsUpdate is the kei help entry for kei groups update.
var usageGroupsUpdate = registerUsage(usageAreaWorkspaces, 110, "kei groups update GROUP [--name NAME] [--description TEXT] --workspace WORKSPACE [--json]", "update a group's name or description")

// usageGroupsChildren is the kei help entry for kei groups children.
var usageGroupsChildren = registerUsage(usageAreaWorkspaces, 120, "kei groups children list|add|remove PARENT [CHILD] --workspace WORKSPACE [--json] [--yes]", "manage nested groups")

func runGroupsUpdate(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("groups", "update", "Update a group", stdout, stderr).WithArgs("GROUP")
	name := lc.fs.String("name", "", "new group name")
	description := lc.fs.String("description", "", "new group description")
	workspace := workspaceFlag(lc.fs)
	jsonOut := jsonFlag(lc.fs)
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
			lc.printUsage(stdout)
			return 0
		}
	}
	pos, err := parsePositionals(lc.fs, args, 1)
	if err != nil {
		fmt.Fprintln(stderr, "groups update requires a group name or ID")
		return 2
	}
	hasName, hasDescription := false, false
	lc.fs.Visit(func(f *flag.Flag) {
		if f.Name == "name" {
			hasName = true
		}
		if f.Name == "description" {
			hasDescription = true
		}
	})
	if !hasName && !hasDescription {
		fmt.Fprintln(stderr, "groups update requires --name or --description")
		return 2
	}
	if hasName && *name == "" {
		fmt.Fprintln(stderr, "--name must not be empty")
		return 2
	}
	if !requireFlags(lc.fs, stderr, "workspace") {
		return 2
	}
	session, ok := openAPISession("groups update", stderr, client, store)
	if !ok {
		return 1
	}
	ws, ok := resolveGroupsWorkspace("update", *workspace, session, stderr, true)
	if !ok {
		return 1
	}
	id, _, err := resolveGroupByNameOrID(session, ws, pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "groups update: %v\n", err)
		return 1
	}
	_, data, err := session.do(http.MethodGet, "/api/v1/groups", groupsQuery(session, ws), nil)
	if err != nil {
		fmt.Fprintf(stderr, "groups update: %v\n", err)
		return 1
	}
	var groups []catalogGroup
	if err = json.Unmarshal(data, &groups); err != nil {
		fmt.Fprintf(stderr, "groups update: %v\n", err)
		return 1
	}
	var group *catalogGroup
	for i := range groups {
		if groups[i].ID == id {
			group = &groups[i]
			break
		}
	}
	if group == nil {
		fmt.Fprintf(stderr, "groups update: group %q not found\n", pos[0])
		return 1
	}
	if hasName {
		group.Name = *name
	}
	if hasDescription {
		group.Description = *description
	}
	_, data, err = session.do(http.MethodPut, "/api/v1/groups/"+url.PathEscape(id), groupsQuery(session, ws), map[string]string{"name": group.Name, "description": group.Description})
	if err != nil {
		fmt.Fprintf(stderr, "groups update: %v\n", err)
		return 1
	}
	if *jsonOut {
		_, _ = stdout.Write(data)
	} else {
		fmt.Fprintf(stdout, "Updated group %s.\n", id)
	}
	return 0
}

var groupsChildrenGroup = commandGroup{name: "groups children", commands: []groupCommand{{name: "list", summary: "List child groups"}, {name: "add", summary: "Add a child group"}, {name: "remove", summary: "Remove a child group"}}}

func runGroupsChildren(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := groupsChildrenGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	lc := newCommandFlags("groups", "children "+sub, "Manage child groups", stdout, stderr).WithArgs("PARENT [CHILD]")
	workspace := workspaceFlag(lc.fs)
	jsonOut := jsonFlag(lc.fs)
	yes := yesFlag(lc.fs)
	for _, arg := range rest {
		if arg == "-h" || arg == "--help" {
			lc.printUsage(stdout)
			return 0
		}
	}
	n := 2
	if sub == "list" {
		n = 1
	}
	pos, err := parsePositionals(lc.fs, rest, n)
	if err != nil {
		fmt.Fprintf(stderr, "groups children %s requires %d group argument(s)\n", sub, n)
		return 2
	}
	if !requireFlags(lc.fs, stderr, "workspace") {
		return 2
	}
	if sub != "list" && !confirmWrite(stdin, stderr, *yes, "Change child group membership?") {
		return 2
	}
	session, ok := openAPISession("groups children "+sub, stderr, client, store)
	if !ok {
		return 1
	}
	ws, ok := resolveGroupsWorkspace("children "+sub, *workspace, session, stderr, true)
	if !ok {
		return 1
	}
	resolve := func(arg string) (string, error) {
		if isUUID(arg) {
			return arg, nil
		}
		id, _, err := resolveGroupByNameOrID(session, ws, arg)
		return id, err
	}
	parent, err := resolve(pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "groups children %s: %v\n", sub, err)
		return 1
	}
	path := "/api/v1/groups/" + url.PathEscape(parent) + "/children"
	method := http.MethodGet
	var body any
	if n == 2 {
		child, e := resolve(pos[1])
		if e != nil {
			fmt.Fprintf(stderr, "groups children %s: %v\n", sub, e)
			return 1
		}
		if sub == "add" {
			method = http.MethodPost
			body = map[string]string{"child_group_id": child}
		} else {
			method = http.MethodDelete
			path += "/" + url.PathEscape(child)
		}
	}
	_, data, err := session.do(method, path, groupsQuery(session, ws), body)
	if err != nil {
		fmt.Fprintf(stderr, "groups children %s: %v\n", sub, err)
		return 1
	}
	if *jsonOut {
		_, _ = stdout.Write(data)
		return 0
	}
	if sub != "list" {
		fmt.Fprintf(stdout, "Child group %s.\n", map[string]string{"add": "added", "remove": "removed"}[sub])
		return 0
	}
	var children []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err = json.Unmarshal(data, &children); err != nil {
		fmt.Fprintf(stderr, "groups children list: %v\n", err)
		return 1
	}
	table := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "ID\tNAME")
	for _, child := range children {
		fmt.Fprintf(table, "%s\t%s\n", child.ID, child.Name)
	}
	_ = table.Flush()
	return 0
}
