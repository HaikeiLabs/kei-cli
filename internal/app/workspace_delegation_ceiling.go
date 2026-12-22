package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	workspaceDelegationCeilingField = "max_authority_duration_seconds"
	workspaceDelegationCeilingFlag  = "max-authority-duration-seconds"
)

type workspaceDelegationCeiling struct {
	MaxAuthorityDurationSeconds int64 `json:"max_authority_duration_seconds"`
	IsDefault                   bool  `json:"is_default"`
}

type patchWorkspaceDelegationCeilingRequest struct {
	MaxAuthorityDurationSeconds int64     `json:"max_authority_duration_seconds"`
	UpdateMask                  fieldMask `json:"update_mask"`
}

func workspaceDelegationCeilingPath(session *orgSession) string {
	return session.orgPath("/workspaces/" + url.PathEscape(session.workspaceID) + "/delegation-authority-ceilings")
}

var workspaceDelegationCeilingGroup = commandGroup{
	name: "workspaces delegation-ceiling",
	commands: []groupCommand{
		{name: "get", summary: "Get the workspace delegation authority ceiling"},
		{name: "update", summary: "Set the ceiling for newly issued delegations"},
	},
}

func runWorkspaceDelegationCeilingCommand(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	sub, rest, code, handled := workspaceDelegationCeilingGroup.dispatch(args, stdout, stderr)
	if handled {
		return code
	}
	switch sub {
	case "get":
		return runWorkspaceDelegationCeilingGet(rest, stdout, stderr, client, store)
	case "update":
		return runWorkspaceDelegationCeilingUpdate(rest, stdout, stderr, client, store)
	default:
		panic("unexpected subcommand: " + sub)
	}
}

func runWorkspaceDelegationCeilingGet(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("workspaces", "delegation-ceiling get", "Get the workspace delegation authority ceiling", stdout, stderr)
	workspace := workspaceFlagHelp(lc.fs, "workspace name (default: the current or organization's default workspace)")
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "workspaces delegation-ceiling get takes no positional arguments")
		return 2
	}
	sel, err := selectWorkspace(*workspace, keiWebURL())
	if err != nil {
		fmt.Fprintf(stderr, "workspaces delegation-ceiling get: %v\n", err)
		return 1
	}
	if sel.fromIDEnv {
		fmt.Fprintln(stderr, deprecationNote)
	}
	session, ok := openOrgSession("workspaces delegation-ceiling get", sel, stderr, client, store)
	if !ok {
		return 1
	}
	_, payload, err := session.do(http.MethodGet, workspaceDelegationCeilingPath(session), nil, nil)
	if err != nil {
		fmt.Fprintf(stderr, "workspaces delegation-ceiling get: %v\n", err)
		return 1
	}
	ceiling, err := decodeWorkspaceDelegationCeiling(payload)
	if err != nil {
		fmt.Fprintf(stderr, "workspaces delegation-ceiling get: %v\n", err)
		return 1
	}
	writeWorkspaceDelegationCeiling(stdout, ceiling)
	return 0
}

func runWorkspaceDelegationCeilingUpdate(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("workspaces", "delegation-ceiling update", "Set the ceiling for newly issued delegations", stdout, stderr)
	workspace := workspaceFlagHelp(lc.fs, "workspace name (default: the current or organization's default workspace)")
	seconds := lc.fs.String(workspaceDelegationCeilingFlag, "", "positive integer seconds; limits the point-in-time authority snapshot for new delegations")
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "workspaces delegation-ceiling update takes no positional arguments")
		return 2
	}
	if !requireFlags(lc.fs, stderr, workspaceDelegationCeilingFlag) {
		return 2
	}
	value, err := workspaceDelegationCeilingUpdateValue(*seconds)
	if err != nil {
		fmt.Fprintf(stderr, "workspaces delegation-ceiling update: --%s %s\n", workspaceDelegationCeilingFlag, err)
		return 2
	}
	sel, err := selectWorkspace(*workspace, keiWebURL())
	if err != nil {
		fmt.Fprintf(stderr, "workspaces delegation-ceiling update: %v\n", err)
		return 1
	}
	if sel.fromIDEnv {
		fmt.Fprintln(stderr, deprecationNote)
	}
	session, ok := openOrgSession("workspaces delegation-ceiling update", sel, stderr, client, store)
	if !ok {
		return 1
	}
	request := patchWorkspaceDelegationCeilingRequest{
		MaxAuthorityDurationSeconds: value,
		UpdateMask:                  fieldMask{Paths: []string{workspaceDelegationCeilingField}},
	}
	_, payload, err := session.do(http.MethodPatch, workspaceDelegationCeilingPath(session), nil, request)
	if err != nil {
		fmt.Fprintf(stderr, "workspaces delegation-ceiling update: %v\n", err)
		warnCeilingUpdateOutcome(stderr, session.workspaceID)
		return 1
	}
	ceiling, err := decodeWorkspaceDelegationCeiling(payload)
	if err != nil {
		fmt.Fprintf(stderr, "workspaces delegation-ceiling update: %v\n", err)
		warnCeilingUpdateOutcome(stderr, session.workspaceID)
		return 1
	}
	writeWorkspaceDelegationCeiling(stdout, ceiling)
	return 0
}

func warnCeilingUpdateOutcome(stderr io.Writer, workspaceID string) {
	fmt.Fprintf(stderr, "The PATCH may have succeeded despite this error; verify before retrying: kei workspaces delegation-ceiling get --workspace %s\n", shellQuoteArgument(terminalSafe(workspaceID)))
}

func decodeWorkspaceDelegationCeiling(payload []byte) (workspaceDelegationCeiling, error) {
	var response struct {
		MaxAuthorityDurationSeconds *int64 `json:"max_authority_duration_seconds"`
		IsDefault                   *bool  `json:"is_default"`
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&response); err != nil {
		return workspaceDelegationCeiling{}, fmt.Errorf("invalid response: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return workspaceDelegationCeiling{}, fmt.Errorf("invalid response: trailing JSON")
	}
	if response.MaxAuthorityDurationSeconds == nil || response.IsDefault == nil {
		return workspaceDelegationCeiling{}, fmt.Errorf("invalid response: max_authority_duration_seconds and is_default are required")
	}
	seconds := *response.MaxAuthorityDurationSeconds
	if seconds <= 0 || seconds > math.MaxInt64/int64(time.Second) {
		return workspaceDelegationCeiling{}, fmt.Errorf("invalid response: %s must be positive integer seconds representable as a time.Duration", workspaceDelegationCeilingField)
	}
	return workspaceDelegationCeiling{MaxAuthorityDurationSeconds: seconds, IsDefault: *response.IsDefault}, nil
}

func writeWorkspaceDelegationCeiling(w io.Writer, ceiling workspaceDelegationCeiling) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(ceiling)
}

// workspaceDelegationCeilingUpdateValue parses only base-10 integer seconds;
// it intentionally does not accept implicit duration units such as "1h".
func workspaceDelegationCeilingUpdateValue(raw string) (int64, error) {
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 || value > math.MaxInt64/int64(time.Second) {
		return 0, fmt.Errorf("must be positive integer seconds representable as a time.Duration")
	}
	return value, nil
}
