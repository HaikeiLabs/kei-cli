package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

// HAI-1456 (G7, AIP parity audit): kei policy update, explain and file.

const policyUpdateSummary = `Update a standing rule

Sends only the fields you change: --allow or --deny replaces the rule's
target and effect, --enabled turns it on or off. POLICY is an ID or name.

Examples:
  kei policy update deny-env --deny 'path:*.env' --workspace Main
  kei policy update allow-git --enabled false --workspace Main`

// runPolicyUpdate is PATCH .../policies/{id} with an update_mask naming only
// the changed fields. The catalog accepts "target" and "effect" (not
// "action") in the mask; the body carries the effect as "action".
func runPolicyUpdate(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("policy", "update", policyUpdateSummary, stdout, stderr).WithArgs("POLICY")
	workspace := workspaceFlag(lc.fs)
	allow := lc.fs.String("allow", "", "new target, permitted")
	deny := lc.fs.String("deny", "", "new target, denied")
	enabledText := lc.fs.String("enabled", "", "true or false: turn the rule on or off")
	jsonOutput := jsonFlag(lc.fs)
	yesFlag(lc.fs) // accepted for symmetry with create; update has no prompt to skip
	args = reorderInterspersedArgs(lc.fs, args)
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 1 {
		fmt.Fprintln(stderr, `policy update requires one POLICY (ID or name), e.g. kei policy update deny-env --enabled false --workspace Main`)
		return 2
	}
	id := lc.fs.Arg(0)
	set := map[string]bool{}
	lc.fs.Visit(func(f *flag.Flag) { set[f.Name] = true })

	request := updatePolicyRequest{}
	var mask []string
	switch {
	case set["allow"] && set["deny"]:
		fmt.Fprintln(stderr, "policy update: pass at most one of --allow or --deny")
		return 2
	case set["allow"] || set["deny"]:
		target, effect := *allow, "permit"
		if set["deny"] {
			target, effect = *deny, "deny"
		}
		if target == "" {
			fmt.Fprintf(stderr, "policy update: --%s needs a target\n", map[bool]string{true: "deny", false: "allow"}[set["deny"]])
			return 2
		}
		request.Target = typedTarget(target)
		request.Action = &effect
		mask = append(mask, "target", "effect")
	}
	if set["enabled"] {
		var enabled bool
		switch strings.ToLower(*enabledText) {
		case "true":
			enabled = true
		case "false":
			enabled = false
		default:
			fmt.Fprintf(stderr, "policy update: --enabled must be true or false, got %q\n", *enabledText)
			return 2
		}
		request.Enabled = &enabled
		mask = append(mask, "enabled")
	}
	if len(mask) == 0 {
		fmt.Fprintln(stderr, "policy update requires at least one of --allow, --deny or --enabled")
		return 2
	}
	ws, ok := requirePoliciesWorkspace("update", *workspace, stderr)
	if !ok {
		return 2
	}
	session, ok := openPolicySession("update", ws, stderr, client, store)
	if !ok {
		return 1
	}
	resolvedID, err := resolvePolicyID(session, id)
	if err != nil {
		fmt.Fprintf(stderr, "policy update: %v\n", err)
		return 1
	}
	payload, err := session.do(http.MethodPatch, "/"+url.PathEscape(resolvedID), request, url.Values{"update_mask": {strings.Join(mask, ",")}})
	if err != nil {
		fmt.Fprintf(stderr, "policy update: %v\n", err)
		printPolicyHTTPHint(stderr, err, "kei policy list --workspace WORKSPACE shows the workspace's policies")
		return 1
	}
	if *jsonOutput {
		writeIndentedJSON(stdout, payload)
		return 0
	}
	var updated policy
	if err := json.Unmarshal(payload, &updated); err != nil {
		fmt.Fprintf(stderr, "policy update: decode response: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Updated policy %s (%s).\n", updated.ID, updated.Name)
	if target := updated.dstDisplay(); target != "" {
		fmt.Fprintf(stdout, "Target:  %s (%s)\n", target, updated.effectDisplay())
	}
	fmt.Fprintf(stdout, "Enabled: %t\n", updated.Enabled)
	return 0
}

const policyExplainSummary = `Explain which rule decides a call, and which rules it outranked

Evaluates the workspace's enabled policies for one principal and target and
prints the decision, the deciding rule and the rules it outranked. Use
kei policy test for a call with agent, connector or tool-argument context.

Examples:
  kei policy explain --as group:Engineering 'path:*.env' --workspace Main
  kei policy explain --as autogroup:member shell:git --workspace Main --json`

// policyDecision is the response of policies:test and policies:explain.
type policyDecision struct {
	Decision   string   `json:"decision"`
	DecidedBy  string   `json:"decided_by"`
	Outranked  []string `json:"outranked,omitempty"`
	ReasonCode *string  `json:"reason_code"`
	Hint       *string  `json:"hint"`
	// Shell targets: the construct the shell parser refused, and the
	// per-stage decisions of a joined line (failing_stage is 1-based).
	SyntaxCode   *string `json:"syntax_code,omitempty"`
	FailingStage *int    `json:"failing_stage,omitempty"`
	Stages       []struct {
		Index      int     `json:"index"`
		Command    string  `json:"command"`
		Decision   string  `json:"decision"`
		DecidedBy  string  `json:"decided_by,omitempty"`
		ReasonCode *string `json:"reason_code,omitempty"`
	} `json:"stages,omitempty"`
}

func printPolicyDecision(w io.Writer, d policyDecision) {
	fmt.Fprintf(w, "Decision: %s\n", d.Decision)
	if d.DecidedBy == "" {
		fmt.Fprintln(w, "Deciding rule: (none)")
	} else {
		fmt.Fprintf(w, "Deciding rule: %s\n", d.DecidedBy)
	}
	if len(d.Outranked) > 0 {
		fmt.Fprintln(w, "Outranked:")
		for _, rule := range d.Outranked {
			fmt.Fprintf(w, "  %s\n", rule)
		}
	}
	if d.ReasonCode != nil && *d.ReasonCode != "" {
		fmt.Fprintf(w, "Reason code: %s\n", *d.ReasonCode)
	}
	if d.SyntaxCode != nil && *d.SyntaxCode != "" {
		fmt.Fprintf(w, "Shell syntax: %s\n", *d.SyntaxCode)
	}
	if d.FailingStage != nil {
		fmt.Fprintf(w, "Failing stage: %d\n", *d.FailingStage)
	}
	if len(d.Stages) > 0 {
		fmt.Fprintln(w, "Stages:")
		for _, s := range d.Stages {
			line := fmt.Sprintf("  %d  %-8s  %s", s.Index, s.Decision, s.Command)
			if s.DecidedBy != "" {
				line += "  (" + s.DecidedBy + ")"
			}
			fmt.Fprintln(w, line)
		}
	}
	if d.Hint != nil && *d.Hint != "" {
		fmt.Fprintln(w, "Hint:")
		fmt.Fprintln(w, *d.Hint)
	}
}

// runPolicyExplain is POST .../policies:explain with {principal, target}.
func runPolicyExplain(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("policy", "explain", policyExplainSummary, stdout, stderr).WithArgs("TARGET")
	workspace := workspaceFlag(lc.fs)
	as := lc.fs.String("as", "", "principal to evaluate: user:ID, sp:ID, agent:ID, group:NAME, autogroup:member or autogroup:admin")
	jsonOutput := jsonFlag(lc.fs)
	args = reorderInterspersedArgs(lc.fs, args)
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if *as == "" || lc.fs.NArg() != 1 {
		fmt.Fprintln(stderr, `policy explain requires --as <who> and one target, e.g. kei policy explain --as autogroup:member "shell:git"`)
		return 2
	}
	ws, ok := requirePoliciesWorkspace("explain", *workspace, stderr)
	if !ok {
		return 2
	}
	session, ok := openPolicySession("explain", ws, stderr, client, store)
	if !ok {
		return 1
	}
	endpoint := session.baseURL + session.orgPath(":explain")
	payload, err := session.request(http.MethodPost, endpoint, map[string]string{"principal": *as, "target": lc.fs.Arg(0)})
	if err != nil {
		fmt.Fprintf(stderr, "policy explain: %v\n", err)
		printPolicyHTTPHint(stderr, err, "")
		return 1
	}
	if *jsonOutput {
		writeIndentedJSON(stdout, payload)
		return 0
	}
	var decision policyDecision
	if err := json.Unmarshal(payload, &decision); err != nil {
		fmt.Fprintf(stderr, "policy explain: decode response: %v\n", err)
		return 1
	}
	printPolicyDecision(stdout, decision)
	return 0
}

const policyFileSummary = `Print the workspace's policies as one HuJSON policy file

The file is read-only output: review it, diff it or keep it in version
control. Needs an org owner or admin.

Examples:
  kei policy file --workspace Main
  kei policy file --workspace Main --out policy.hujson`

// runPolicyFile is GET .../workspaces/{ws}/policy-file; the body is HuJSON
// and is written verbatim.
func runPolicyFile(args []string, stdout, stderr io.Writer, client *http.Client, store credentialStore) int {
	lc := newCommandFlags("policy", "file", policyFileSummary, stdout, stderr)
	workspace := workspaceFlag(lc.fs)
	out := lc.fs.String("out", "", "write the file here instead of stdout")
	args = reorderInterspersedArgs(lc.fs, args)
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "policy file accepts no positional arguments")
		return 2
	}
	ws, ok := requirePoliciesWorkspace("file", *workspace, stderr)
	if !ok {
		return 2
	}
	session, ok := openPolicySession("file", ws, stderr, client, store)
	if !ok {
		return 1
	}
	endpoint := session.baseURL + "/api/v1/organizations/" + url.PathEscape(session.orgID) +
		"/workspaces/" + url.PathEscape(session.workspaceID) + "/policy-file"
	payload, err := session.request(http.MethodGet, endpoint, nil)
	if err != nil {
		fmt.Fprintf(stderr, "policy file: %v\n", err)
		printPolicyHTTPHint(stderr, err, "")
		return 1
	}
	if *out == "" {
		_, _ = stdout.Write(payload)
		return 0
	}
	if err := os.WriteFile(*out, payload, 0o600); err != nil {
		fmt.Fprintf(stderr, "policy file: %v\n", err)
		return 1
	}
	fmt.Fprintf(stderr, "Wrote policy file to %s\n", *out)
	return 0
}

// policyHTTPError is a non-2xx policy API response. Its text keeps the
// "message (HTTP status)" form the policy commands have always printed.
type policyHTTPError struct {
	Status  int
	Message string
}

func (e *policyHTTPError) Error() string {
	return fmt.Sprintf("%s (HTTP %d)", e.Message, e.Status)
}

// printPolicyHTTPHint adds a next step for the 4xx answers a person can act
// on: 403 (role) and, when notFound is set, 404. A 401 is already reported
// as an expired login by the client transport.
func printPolicyHTTPHint(stderr io.Writer, err error, notFound string) {
	var httpErr *policyHTTPError
	if !errors.As(err, &httpErr) {
		return
	}
	switch httpErr.Status {
	case http.StatusForbidden:
		fmt.Fprintln(stderr, "Hint: this needs an organization owner or admin; run kei login as one")
	case http.StatusNotFound:
		if notFound != "" {
			fmt.Fprintf(stderr, "Hint: %s\n", notFound)
		}
	}
}

func writeIndentedJSON(w io.Writer, payload []byte) {
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, payload, "", "  "); err != nil {
		_, _ = w.Write(payload)
		return
	}
	pretty.WriteByte('\n')
	_, _ = pretty.WriteTo(w)
}
