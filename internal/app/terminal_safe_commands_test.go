package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type commandRunner func(args []string, stdout, stderr io.Writer, stdin io.Reader, client *http.Client, store credentialStore) int

func withoutStdin(run func([]string, io.Writer, io.Writer, *http.Client, credentialStore) int) commandRunner {
	return func(args []string, stdout, stderr io.Writer, _ io.Reader, client *http.Client, store credentialStore) int {
		return run(args, stdout, stderr, client, store)
	}
}

// terminalSafeRow is one command that prints server-supplied text. routes
// maps a request path suffix to the fixture the success read answers (the
// longest suffix wins); a row without routes is checked on the error path
// only.
type terminalSafeRow struct {
	name       string
	run        commandRunner
	args       []string
	routes     map[string][]byte
	workspaces string // overrides the workspace list the fake console answers
	org        []byte // overrides the organization the fake console answers
}

func terminalSafeRows() []terminalSafeRow {
	bot, org, ws := runBotCommand, runOrgCommand, runWorkspaceCommand
	f := hostileFixture
	status := withField(f(runtimeInstallationStatus{}), "workspace_id", testWorkspaceID)
	logEntry := f(botLogEntry{})
	logs, _ := json.Marshal(botLogsPage{InstallationID: hostile, Connectivity: f(struct {
		State string `json:"state"`
	}{}), Entries: []json.RawMessage{logEntry}})
	group := withField(f([]catalogGroup{}), "id", testConnectorID)
	return []terminalSafeRow{
		{name: "bot list", run: bot, args: []string{"bot", "list", "--all"}, routes: map[string][]byte{"/runtime-installations": f(botInstallationPage{})}},
		{name: "bot status", run: bot, args: []string{"bot", "status", "--installation", testConnectorID}, routes: map[string][]byte{"/runtime-installations/" + testConnectorID: status}},
		{name: "bot agents list", run: bot, args: []string{"bot", "agents", "list", "--installation", testConnectorID}, routes: map[string][]byte{"/agents": f([]runtimeInstallationAgent{})}},
		{name: "bot logs", run: bot, args: []string{"bot", "logs", testConnectorID}, routes: map[string][]byte{"/runtime-installations/" + testConnectorID: status, "/logs": logs}},
		{name: "bot init", run: bot, args: []string{"bot", "init", "--platform", "cli", "--name", "n"}},
		{name: "bot update", run: bot, args: []string{"bot", "update", "--installation", testConnectorID, "--name", "n"}},
		{name: "bot delete", run: bot, args: []string{"bot", "delete", testConnectorID, "--yes"}},
		{name: "bot bind", run: bot, args: []string{"bot", "bind", "--installation", testConnectorID}},
		{name: "bot revoke", run: bot, args: []string{"bot", "revoke", testConnectorID, "--yes"}},
		{name: "harness list", run: withoutStdin(runHarnessCommand), args: []string{"harness", "list", "--installation", testConnectorID}, routes: map[string][]byte{"/harnesses": f(struct {
			Harnesses []harnessResource `json:"harnesses"`
		}{}), "/runtime-installations": f(botInstallationPage{})}},
		{name: "org get", run: org, args: []string{"org", "get"}, org: f(organization{})},
		{name: "workspaces list", run: ws, args: []string{"workspaces", "list"}, workspaces: string(f([]workspaceInfo{}))},
		{name: "workspaces get", run: ws, args: []string{"workspaces", "get", "Main"}, workspaces: string(withField(f([]workspaceInfo{}), "name", "Main"))},
		{name: "workspaces members list", run: ws, args: []string{"workspaces", "members", "list", "Main"}, routes: map[string][]byte{"/members": f([]workspaceMemberView{})}},
		{name: "overview", run: withoutStdin(runOverviewCommand), args: []string{"overview", "--workspace", "Main"}, routes: map[string][]byte{"/overview": f(overviewResponse{})}},
		{name: "users list", run: runUsersCommand, args: []string{"users", "list"}, routes: map[string][]byte{"/api/v1/users": f(struct {
			Users []identityUser `json:"users"`
		}{})}},
		{name: "users get", run: runUsersCommand, args: []string{"users", "get", testConnectorID}, routes: map[string][]byte{"/users/" + testConnectorID: f(identityUser{})}},
		{name: "users identities list", run: runUsersCommand, args: []string{"users", "identities", "list", testConnectorID}, routes: map[string][]byte{"/identities": f(struct {
			Identities []identityLoginIdentity `json:"identities"`
		}{})}},
		{name: "service-principals list", run: runServicePrincipalsCommand, args: []string{"service-principals", "list"}, routes: map[string][]byte{"/service-principals": f(struct {
			Principals []servicePrincipal `json:"servicePrincipals"`
		}{})}},
		{name: "service-principals get", run: runServicePrincipalsCommand, args: []string{"service-principals", "get", testConnectorID}, routes: map[string][]byte{"/service-principals/" + testConnectorID: f(servicePrincipal{})}},
		{name: "service-principals bindings list", run: runServicePrincipalsCommand, args: []string{"service-principals", "bindings", "list", "--workspace", "Main"}, routes: map[string][]byte{"/service-principal-bindings": f(struct {
			Bindings []servicePrincipalBinding `json:"service_principal_bindings"`
		}{})}},
		{name: "agents list", run: runAgentsCommand, args: []string{"agents", "list", "--workspace", "Main"}, routes: map[string][]byte{"/api/v1/agents": f([]agentSummary{})}},
		{name: "agents get", run: runAgentsCommand, args: []string{"agents", "get", testConnectorID}, routes: map[string][]byte{"/agents/" + testConnectorID: f(agentRead{})}},
		{name: "agents delete", run: runAgentsCommand, args: []string{"agents", "delete", testConnectorID, "--yes"}},
		{name: "invitations list", run: runInvitationsCommand, args: []string{"invitations", "list"}, routes: map[string][]byte{"/invitations": f([]invitationView{})}},
		{name: "groups list", run: runGroupsCommand, args: []string{"groups", "list", "--workspace", "Main"}, routes: map[string][]byte{"/api/v1/groups": f([]catalogGroup{}), "/service-principals": f(struct {
			ServicePrincipals []servicePrincipalGroupMember `json:"service_principals"`
		}{})}},
		{name: "groups members list", run: runGroupsCommand, args: []string{"groups", "members", "list", testConnectorID, "--workspace", "Main"}, routes: map[string][]byte{"/api/v1/groups": group}},
		{name: "groups children list", run: runGroupsCommand, args: []string{"groups", "children", "list", testConnectorID, "--workspace", "Main"}, routes: map[string][]byte{"/children": f([]struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}{})}},
		{name: "connectors list", run: runConnectorsCommand, args: []string{"connectors", "list", "--workspace", "Main"}, routes: map[string][]byte{"/api/v1/data-connectors": f([]connector{})}},
		{name: "connectors get", run: runConnectorsCommand, args: []string{"connectors", "get", testConnectorID, "--workspace", "Main"}, routes: map[string][]byte{"/data-connectors/" + testConnectorID: f(connector{})}},
		{name: "connectors templates", run: runConnectorsCommand, args: []string{"connectors", "templates"}, routes: map[string][]byte{"/connector-templates": f([]connectorTemplate{})}},
		{name: "connectors delete", run: runConnectorsCommand, args: []string{"connectors", "delete", testConnectorID, "--workspace", "Main", "--yes"}},
		{name: "connector-bindings list", run: runConnectorBindingsCommand, args: []string{"connector-bindings", "list", "--workspace", "Main"}, routes: map[string][]byte{"/connector-bindings": f(connectorBindingsPage{})}},
		{name: "connector-bindings get", run: runConnectorBindingsCommand, args: []string{"connector-bindings", "get", testConnectorID, "--workspace", "Main"}, routes: map[string][]byte{"/connector-bindings/" + testConnectorID: f(connectorBinding{})}},
		{name: "policy list", run: runPolicyCommand, args: []string{"policy", "list", "--workspace", "Main"}, routes: map[string][]byte{"/policies": f(policiesPage{})}},
		{name: "policy get", run: runPolicyCommand, args: []string{"policy", "get", testConnectorID, "--workspace", "Main"}, routes: map[string][]byte{"/policies/" + testConnectorID: f(policy{})}},
		{name: "policy test", run: runPolicyCommand, args: []string{"policy", "test", "tool:x", "--as", "autogroup:admin", "--workspace", "Main"}, routes: map[string][]byte{"/policies:test": f(policyDecision{})}},
		{name: "policy migration-report", run: runPolicyCommand, args: []string{"policy", "migration-report", "--workspace", "Main"}},
		{name: "access grant list", run: runAccessCommand, args: []string{"access", "grant", "list", "--workspace", "Main"}, routes: map[string][]byte{"/access-grants": f([]accessGrant{})}},
		{name: "access grant get", run: runAccessCommand, args: []string{"access", "grant", "get", testConnectorID, "--workspace", "Main"}, routes: map[string][]byte{"/access-grants/" + testConnectorID: f(accessGrant{})}},
		{name: "access request list", run: runAccessCommand, args: []string{"access", "request", "list", "--workspace", "Main"}, routes: map[string][]byte{"/access-requests": f([]accessRequest{})}},
		{name: "access request get", run: runAccessCommand, args: []string{"access", "request", "get", testConnectorID, "--workspace", "Main"}, routes: map[string][]byte{"/access-requests/" + testConnectorID: f(accessRequest{})}},
		{name: "audit query", run: runAuditCommand, args: []string{"audit", "query", "--workspace", "Main"}, routes: map[string][]byte{"/audit:query": f(auditQueryResponse{})}},
		{name: "audit keys list", run: runAuditCommand, args: []string{"audit", "keys", "list"}, routes: map[string][]byte{"/audit-encryption-keys": f(auditKeyListResponse{})}},
		{name: "model-profiles list", run: runModelProfilesCommand, args: []string{"model-profiles", "list", "--workspace", "Main"}, routes: map[string][]byte{"/model-profiles": f([]modelProfile{})}},
		{name: "model-profiles get", run: runModelProfilesCommand, args: []string{"model-profiles", "get", testConnectorID, "--workspace", "Main"}, routes: map[string][]byte{"/model-profiles/" + testConnectorID: f(modelProfile{})}},
		{name: "credential-store get", run: runCredentialStoreCommand, args: []string{"credential-store", "get"}, routes: map[string][]byte{"/credential-store": f(credentialStoreInstallation{})}},
		{name: "credential-store status", run: runCredentialStoreCommand, args: []string{"credential-store", "status", "--workspace", "Main"}},
		{name: "directory-sync get", run: runDirectorySyncCommand, args: []string{"directory-sync", "get"}, routes: map[string][]byte{"/directory-sync": f(directorySync{})}},
		{name: "directory-sync report", run: runDirectorySyncCommand, args: []string{"directory-sync", "report"}, routes: map[string][]byte{"/runs": f([]directorySyncRun{})}},
		{name: "diagnostics organization get", run: runDiagnosticsCommand, args: []string{"diagnostics", "organization", "get"}, routes: map[string][]byte{"/diagnostics-settings": f(diagnosticsSettings{})}},
	}
}

// runTerminalSafeRow runs one row through the same output wrapping Main uses.
func runTerminalSafeRow(t *testing.T, row terminalSafeRow, respond func(w http.ResponseWriter, r consoleRequest)) (string, string) {
	t.Helper()
	fake, server, store := newFakeConsole(t, respond)
	if row.workspaces != "" {
		fake.workspacesJSON = row.workspaces
	}
	if row.org != nil {
		fake.rawHook = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodGet || r.URL.Path != "/api/v1/organizations/org-1" {
				return false
			}
			_, _ = w.Write(row.org)
			return true
		}
	}
	var stdout, stderr bytes.Buffer
	withTerminalSafeOutput(&stdout, &stderr, func(out, errOut io.Writer) int {
		return row.run(row.args[1:], out, errOut, strings.NewReader(""), server.Client(), store)
	})
	return stdout.String(), stderr.String()
}

// TestCommandsPrintServerErrorsSafely: every command that calls the API
// prints a hostile error body without terminal controls or forged lines.
func TestCommandsPrintServerErrorsSafely(t *testing.T) {
	errorBody, _ := json.Marshal(map[string]any{"error": map[string]any{"code": 403, "status": "PERMISSION_DENIED", "message": hostile}})
	for _, row := range terminalSafeRows() {
		t.Run(row.name, func(t *testing.T) {
			stdout, stderr := runTerminalSafeRow(t, row, func(w http.ResponseWriter, r consoleRequest) {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write(errorBody)
			})
			assertTerminalSafe(t, row.name+" stdout", stdout)
			assertTerminalSafe(t, row.name+" stderr", stderr)
		})
	}
}

// TestCommandsPrintServerFieldsSafely: every read command prints hostile
// names, descriptions, IDs and states without terminal controls or forged
// lines, and does print them (the read path really ran).
func TestCommandsPrintServerFieldsSafely(t *testing.T) {
	for _, row := range terminalSafeRows() {
		if row.routes == nil && row.workspaces == "" && row.org == nil {
			continue
		}
		t.Run(row.name, func(t *testing.T) {
			stdout, stderr := runTerminalSafeRow(t, row, func(w http.ResponseWriter, r consoleRequest) {
				best := ""
				for suffix := range row.routes {
					if strings.HasSuffix(r.Path, suffix) && len(suffix) > len(best) {
						best = suffix
					}
				}
				if best == "" {
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"error":{"code":404,"message":"not found"}}`))
					return
				}
				_, _ = w.Write(row.routes[best])
			})
			assertTerminalSafe(t, row.name+" stdout", stdout)
			assertTerminalSafe(t, row.name+" stderr", stderr)
			if !strings.Contains(stdout, "evil") {
				t.Errorf("%s printed no server field; the read path did not run: stdout=%q stderr=%q", row.name, stdout, stderr)
			}
		})
	}
}
