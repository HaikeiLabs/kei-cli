package app

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// clientHeaderName identifies the CLI to the Kei control plane.
const clientHeaderName = "X-Kei-Client"

// cliSubcommands is the dispatch tree used to name the subcommand path. Only
// real subcommand words are followed, so arguments, flags, paths and values
// never become part of the header.
var cliSubcommands = map[string]map[string]bool{
	"access":                  {"request": true},
	"access.request":          {"list": true, "get": true, "approve": true, "deny": true},
	"audit":                   {"keys": true, "decrypt": true},
	"audit.keys":              {"create": true, "list": true, "disable": true},
	"bot":                     {"list": true, "init": true, "agents": true, "status": true, "logs": true, "delete": true, "credential": true, "bind": true, "connections": true},
	"bot.connections":         {"enable": true, "disable": true},
	"bot.agents":              {"list": true, "add": true, "remove": true},
	"connectors":              {"create": true, "test": true, "list": true, "get": true, "update": true, "connect": true, "reconnect": true, "delete": true, "manifests": true, "tools": true, "templates": true},
	"connectors.tools":        {"list": true, "show": true, "approve": true},
	"connectors.manifests":    {"list": true, "show": true, "approve": true},
	"credential-store":        {"get": true, "put": true, "update": true, "delete": true, "status": true},
	"directory-sync":          {"get": true, "set": true, "enable": true, "disable": true, "report": true},
	"groups":                  {"list": true, "create": true, "members": true},
	"groups.members":          {"list": true, "add": true, "remove": true},
	"invitations":             {"list": true, "revoke": true},
	"harness":                 {"add": true, "list": true, "remove": true, "sync": true},
	"model-profiles":          {"list": true, "get": true, "create": true, "update": true, "delete": true, "set-default": true, "assign": true, "unassign": true, "assignment": true, "set-agent-default": true, "readiness": true, "test": true},
	"org":                     {"get": true, "update": true, "settings": true},
	"org.settings":            {"get": true, "update": true},
	"policies":                {"list": true, "get": true, "create": true, "update": true, "delete": true, "import": true},
	"runtime":                 {"bootstrap": true, "heartbeat": true, "service": true},
	"runtime.service":         {"install": true, "uninstall": true, "status": true},
	"service":                 {"install": true, "uninstall": true, "status": true},
	"skills":                  {"status": true, "update": true, "add": true, "install": true},
	"users":                   {"list": true, "get": true, "create": true, "update": true, "resolve": true, "identities": true, "remote-identities": true},
	"users.identities":        {"list": true},
	"users.remote-identities": {"list": true},
	"workspaces":              {"list": true, "use": true, "current": true, "create": true},
}

// expiredLoginError reports that a CLI control-plane request was refused
// with 401: the kei login has expired or was revoked. Commands surface the
// message as-is; callers that branch on status read StatusCode.
type expiredLoginError struct {
	StatusCode int
}

func (e *expiredLoginError) Error() string {
	return "your kei login has expired or was revoked; run kei login"
}

// clientHeaderTransport adds X-Kei-Client to requests sent to the Kei
// control plane. Requests to other hosts (the GitHub API, a self-hosted Open
// WebUI) are left untouched.
type clientHeaderTransport struct {
	base    http.RoundTripper
	version string
	command string
	hosts   map[string]bool

	// runtimeHosts are the hosts that authenticate the runtime token. A 401
	// from them is about the runtime credential, never the CLI login.
	runtimeHosts map[string]bool
}

func (t *clientHeaderTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL != nil && t.command != "" && t.isKeiHost(req.URL.Hostname()) {
		req = req.Clone(req.Context())
		req.Header.Set(clientHeaderName, clientHeaderValue(t.version, t.command))
	}
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized && t.isExpiredCLILogin(req) {
		return expiredLoginResponse(resp)
	}
	return resp, nil
}

// expiredLoginBodyCap bounds how much of a 401 body the transport reads to
// tell a rejected CLI login from a different refusal. Error bodies are small.
const expiredLoginBodyCap = 1 << 20

// isExpiredCLILogin reports whether a 401 answer is the control plane
// rejecting the CLI login token (HAI-1440): the request carried a Bearer
// login token and went to a CLI control-plane host. The runtime control plane
// (runtime.haikeilabs.com or KEI_RUNTIME_CONTROL_PLANE_URL) authenticates the
// runtime token instead, and unauthenticated endpoints such as the login
// device flow carry no Authorization header; both keep their own answers. A
// 401 body that names a different explicit reason — the console proxy's
// session-required answer, for example — is not a login problem and passes
// through, so a wrong route or a missing role is never misreported.
func (t *clientHeaderTransport) isExpiredCLILogin(req *http.Request) bool {
	if req == nil || req.URL == nil || req.Header.Get("Authorization") == "" {
		return false
	}
	host := req.URL.Hostname()
	return t.isKeiHost(host) && !t.runtimeHosts[host]
}

// expiredLoginResponse turns one 401 response into either the typed
// expired-login error or the same response with its body buffered, so the
// caller sees exactly the answer the server sent.
func expiredLoginResponse(resp *http.Response) (*http.Response, error) {
	body, err := io.ReadAll(io.LimitReader(resp.Body, expiredLoginBodyCap))
	_ = resp.Body.Close()
	if err != nil {
		return nil, &expiredLoginError{StatusCode: resp.StatusCode}
	}
	switch apiErrorReason(body) {
	case "", "INVALID_CLI_TOKEN", "UNAUTHENTICATED":
		return nil, &expiredLoginError{StatusCode: resp.StatusCode}
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}

func (t *clientHeaderTransport) isKeiHost(host string) bool {
	host = strings.ToLower(host)
	return t.hosts[host] || strings.HasSuffix(host, ".haikeilabs.com")
}

// keiControlPlaneHosts lists the hosts the CLI is configured to talk to.
// api.haikeilabs.com and runtime.haikeilabs.com are the defaults; the
// environment overrides cover custom and test deployments.
func keiControlPlaneHosts() map[string]bool {
	hosts := map[string]bool{
		"api.haikeilabs.com":     true,
		"runtime.haikeilabs.com": true,
	}
	for _, raw := range []string{os.Getenv("KEI_WEB_URL"), os.Getenv("KEI_RUNTIME_CONTROL_PLANE_URL")} {
		if parsed, err := url.Parse(strings.TrimSpace(raw)); err == nil && parsed.Hostname() != "" {
			hosts[strings.ToLower(parsed.Hostname())] = true
		}
	}
	return hosts
}

// keiRuntimeControlPlaneHosts lists the hosts that authenticate the runtime
// token: the default runtime control plane and its environment override. A
// 401 from them is about the runtime credential, not the CLI login.
func keiRuntimeControlPlaneHosts() map[string]bool {
	hosts := map[string]bool{
		"runtime.haikeilabs.com": true,
	}
	if parsed, err := url.Parse(strings.TrimSpace(os.Getenv("KEI_RUNTIME_CONTROL_PLANE_URL"))); err == nil && parsed.Hostname() != "" {
		hosts[strings.ToLower(parsed.Hostname())] = true
	}
	return hosts
}

// newHTTPClient builds an HTTP client that identifies this CLI and subcommand
// to the Kei control plane.
func newHTTPClient(version, command string, timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &clientHeaderTransport{
			base:         http.DefaultTransport,
			version:      version,
			command:      command,
			hosts:        keiControlPlaneHosts(),
			runtimeHosts: keiRuntimeControlPlaneHosts(),
		},
	}
}

// dispatchedCommandPath resolves the dot-joined subcommand path from the
// arguments the dispatch tree recognizes.
func dispatchedCommandPath(command string, args []string) string {
	path := command
	for _, arg := range args {
		if !cliSubcommands[path][arg] {
			break
		}
		path += "." + arg
	}
	return path
}

func clientHeaderValue(version, command string) string {
	return "kei-cli/" + clientVersion(version) + "; cmd=" + clientCommand(command)
}

// clientVersion keeps only the characters the contract allows. An unknown or
// unset version is "dev".
func clientVersion(version string) string {
	var b strings.Builder
	for _, r := range version {
		if b.Len() == 32 {
			break
		}
		if (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || r == '.' || r == '+' || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "dev"
	}
	return b.String()
}

func clientCommand(command string) string {
	var b strings.Builder
	for _, r := range command {
		if b.Len() == 64 {
			break
		}
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || r == '.' || r == '-' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
