package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	botA       = "12345678-1234-1234-1234-123456789012"
	botB       = "12345678-1234-1234-1234-123456789013"
	botSlack   = "12345678-1234-1234-1234-123456789014"
	otherSpace = "33333333-3333-3333-3333-333333333333"

	enableCall  = "POST " + botPath + botA + ":enableOwnerConnections"
	disableCall = "POST " + botPath + botA + ":disableOwnerConnections"
	botPath     = "/api/v1/organizations/org-1/runtime-installations/"
)

// fakeBots is a Kei server with three bots: botA, which this machine's runtime
// token belongs to, botB in another workspace, and a Slack bot.
type fakeBots struct {
	server      *httptest.Server
	store       *memoryCredentialStore
	on          bool
	oldServer   bool   // neither the setting nor the routes exist
	sameName    bool   // botB has botA's display name
	noBots      bool   // the organization has no bots
	listStatus  int    // answer of the list, when not 200
	writeStatus int    // answer of the two routes, when not 200
	identity    int    // answer of whoami, when not 200
	identityOrg string // organization of the runtime token
	writes      []string
}

func newFakeBots(t *testing.T) *fakeBots {
	t.Helper()
	f := &fakeBots{identityOrg: "org-1"}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := func(status int, body string) {
			w.Header().Set("Content-Type", "application/json")
			if status != 0 {
				w.WriteHeader(status)
			}
			_, _ = io.WriteString(w, body)
		}
		if r.URL.Path == "/api/v1/runtime/whoami" {
			if r.Header.Get("Authorization") != "Bearer runtime-secret" {
				t.Errorf("whoami Authorization = %q", r.Header.Get("Authorization"))
			}
			answer(f.identity, `{"id":"`+botA+`","org_id":"`+f.identityOrg+`","platform":"cli"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+testCLIToken {
			t.Errorf("%s Authorization = %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		if r.Method != http.MethodGet {
			f.writes = append(f.writes, r.Method+" "+r.URL.Path)
		}
		nameB := "codex@desk"
		if f.sameName {
			nameB = "claude_code@laptop"
		}
		setting := fmt.Sprintf(`,"owner_connections":{"enabled":%v}`, f.on)
		if f.oldServer {
			setting = ""
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/organizations/org-1":
			answer(0, `{"id":"org-1","name":"Acme Corp"}`)
		case "GET /api/v1/organizations/org-1/workspaces":
			answer(0, `[{"id":"`+testWorkspaceID+`","name":"Main","is_default":true},{"id":"`+otherSpace+`","name":"Lab"}]`)
		case "GET /api/v1/organizations/org-1/workspaces/" + testWorkspaceID + "/transcript-settings":
			answer(0, `{"state":"disabled"}`)
		case "GET " + strings.TrimSuffix(botPath, "/"):
			if f.noBots {
				answer(f.listStatus, `{"runtime_installations":[]}`)
				return
			}
			// Two pages: a name on the second page must be found, and a
			// duplicate on it must be seen.
			if r.URL.Query().Get("page_token") == "" {
				answer(f.listStatus, `{"next_page_token":"2","runtime_installations":[{"id":"`+botA+`","platform":"cli","display_name":"claude_code@laptop","workspace_ids":["`+testWorkspaceID+`"]}]}`)
				return
			}
			answer(f.listStatus, `{"runtime_installations":[{"id":"`+botB+`","platform":"cli","display_name":"`+nameB+`","workspace_ids":["`+otherSpace+`"]},{"id":"`+botSlack+`","platform":"slack","display_name":"helper","workspace_ids":[]}]}`)
		case "GET " + botPath + botA:
			answer(0, `{"id":"`+botA+`","platform":"cli","display_name":"claude_code@laptop","workspace_id":"`+testWorkspaceID+`","status":"active"`+setting+`}`)
		case "GET " + botPath + botB:
			answer(0, `{"id":"`+botB+`","platform":"cli","display_name":"`+nameB+`","workspace_id":"`+otherSpace+`","status":"active"`+setting+`}`)
		case "GET " + botPath + botSlack:
			answer(0, `{"id":"`+botSlack+`","platform":"slack","display_name":"helper","status":"active"}`)
		case enableCall, disableCall, strings.Replace(enableCall, botA, botB, 1):
			if f.writeStatus != 0 {
				answer(f.writeStatus, `{"error":{"message":"the server says no"}}`)
				return
			}
			f.on = strings.Contains(r.URL.Path, ":enable")
			answer(0, fmt.Sprintf(`{"owner_connections":{"enabled":%v}}`, f.on))
		default:
			answer(http.StatusNotFound, `{"error":{"message":"not found"}}`)
		}
	}))
	t.Cleanup(f.server.Close)
	t.Setenv("KEI_WEB_URL", f.server.URL)
	t.Setenv("KEI_WORKSPACE", "")
	t.Setenv("KEI_WORKSPACE_ID", "")
	t.Setenv("HOME", t.TempDir())
	f.store = &memoryCredentialStore{server: f.server.URL, token: testCLIToken}
	return f
}

// setUpMachine writes the runtime configuration kei connect leaves behind.
func (f *fakeBots) setUpMachine(t *testing.T) {
	t.Helper()
	path, err := defaultConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := saveRuntimeConfig(path, runtimeConfig{ControlPlaneURL: f.server.URL, RuntimeToken: "runtime-secret", HarnessURL: "http://127.0.0.1:8088"}); err != nil {
		t.Fatal(err)
	}
}

type botConnectionsCase struct {
	args     string
	answer   string
	piped    bool // no person at a terminal
	noSetup  bool // no bot on this machine
	server   func(*fakeBots)
	code     int
	write    string   // the one write made, or "" for none
	out, err []string // must be printed
	not      []string // must not be printed
}

func TestBotConnections(t *testing.T) {
	const label = `"claude_code@laptop" in workspace "Main"`
	forbidden := func(f *fakeBots) { f.writeStatus = http.StatusForbidden }
	for name, tc := range map[string]botConnectionsCase{
		"this machine, yes":         {args: "enable", answer: "y\n", write: enableCall, out: []string{label, "can now use your connected accounts", "kei bot connections disable"}, err: []string{label, "the only person who uses this agent"}, not: []string{botA}},
		"this machine, the word":    {args: "enable", answer: "YES\n", write: enableCall, out: []string{label}},
		"by name, yes":              {args: "enable claude_code@laptop", answer: "y\n", noSetup: true, write: enableCall, out: []string{label}, err: []string{label}, not: []string{botA}},
		"name on the second page":   {args: "enable codex@desk", answer: "y\n", write: strings.Replace(enableCall, botA, botB, 1), out: []string{`"codex@desk" in workspace "Lab"`}},
		"by id, yes":                {args: "enable --installation " + botA, answer: "y\n", noSetup: true, write: enableCall, out: []string{label}},
		"answer n":                  {args: "enable", answer: "n\n", code: 1, err: []string{"Nothing changed"}},
		"answer Enter":              {args: "enable", answer: "\n", code: 1, err: []string{"Nothing changed"}},
		"end of input":              {args: "enable", answer: "", code: 1, err: []string{"Nothing changed"}},
		"end of input after y":      {args: "enable", answer: "y", code: 1, err: []string{"Nothing changed"}},
		"piped y":                   {args: "enable", answer: "y\n", piped: true, code: 2, err: []string{"in a terminal"}},
		"--yes does not exist":      {args: "enable --yes", answer: "y\n", code: 2, err: []string{"flag provided but not defined"}},
		"already on":                {args: "enable", server: func(f *fakeBots) { f.on = true }, out: []string{label, "already"}},
		"not the owner":             {args: "enable", answer: "y\n", server: forbidden, code: 1, write: enableCall, err: []string{"the server says no", "created or last rotated"}},
		"old server":                {args: "enable", answer: "y\n", server: func(f *fakeBots) { f.oldServer = true }, code: 1, err: []string{"does not support"}},
		"a chat bot":                {args: "enable helper", answer: "y\n", code: 1, err: []string{"slack"}},
		"disable this machine":      {args: "disable", piped: true, server: func(f *fakeBots) { f.on = true }, write: disableCall, out: []string{label, "for about a minute"}, not: []string{botA}},
		"disable by name":           {args: "disable claude_code@laptop", piped: true, noSetup: true, write: disableCall, out: []string{label}},
		"disable fails":             {args: "disable", server: forbidden, code: 1, write: disableCall, err: []string{"the server says no"}},
		"no bot on this machine":    {args: "enable", answer: "y\n", noSetup: true, code: 2, err: []string{"claude_code@laptop", "codex@desk", "Lab", "NAME"}, not: []string{"helper", botA, botB}},
		"no bots at all":            {args: "enable", noSetup: true, server: func(f *fakeBots) { f.noBots = true }, code: 2, err: []string{"kei connect"}},
		"unknown name":              {args: "enable nobody", answer: "y\n", code: 2, err: []string{`"nobody"`, "kei bot list"}},
		"name is exact":             {args: "enable claude_code", answer: "y\n", code: 2, err: []string{"kei bot list"}},
		"the same name twice":       {args: "enable claude_code@laptop", answer: "y\n", server: func(f *fakeBots) { f.sameName = true }, code: 2, err: []string{botA, botB, "Main", "Lab", "--installation"}},
		"empty name is not ignored": {args: "enable ''", answer: "y\n", code: 2, err: []string{"NAME"}},
		"empty id is not ignored":   {args: "disable --installation ''", code: 2, err: []string{"must be a UUID"}},
		"name and id":               {args: "disable codex@desk --installation " + botA, code: 2, err: []string{"not both"}},
		"two names":                 {args: "disable codex@desk helper", code: 2, err: []string{"at most one"}},
		"id is not a UUID":          {args: "disable --installation ../x", code: 2, err: []string{"must be a UUID"}},
		"list needs an admin":       {args: "enable codex@desk", answer: "y\n", server: func(f *fakeBots) { f.listStatus = http.StatusForbidden }, code: 1, err: []string{"organization admin"}},
		"credential was revoked":    {args: "enable", answer: "y\n", server: func(f *fakeBots) { f.identity = http.StatusUnauthorized }, code: 1, err: []string{"this machine", "401"}},
		"bot of another company":    {args: "enable", answer: "y\n", server: func(f *fakeBots) { f.identityOrg = "org-2" }, code: 1, err: []string{"another organization"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeBots(t)
			if !tc.noSetup {
				f.setUpMachine(t)
			}
			if tc.server != nil {
				tc.server(f)
			}
			var stdout, stderr bytes.Buffer
			code := runBotConnections(splitArgs(tc.args), &stdout, &stderr, strings.NewReader(tc.answer), !tc.piped, f.server.Client(), f.store)
			checkBotConnections(t, tc, f, code, stdout.String(), stderr.String())
		})
	}
}

// splitArgs splits on spaces and reads two single quotes as an empty argument.
func splitArgs(s string) []string {
	args := strings.Fields(s)
	for i := range args {
		if args[i] == "''" {
			args[i] = ""
		}
	}
	return args
}

func checkBotConnections(t *testing.T, tc botConnectionsCase, f *fakeBots, code int, stdout, stderr string) {
	t.Helper()
	if code != tc.code {
		t.Errorf("code = %d, want %d", code, tc.code)
	}
	if got := strings.Join(f.writes, ","); got != tc.write {
		t.Errorf("writes = %q, want %q", got, tc.write)
	}
	for _, want := range tc.out {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout has no %q", want)
		}
	}
	for _, want := range tc.err {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr has no %q", want)
		}
	}
	for _, not := range append(slices.Clone(tc.not), "runtime-secret", testCLIToken) {
		if strings.Contains(stdout+stderr, not) {
			t.Errorf("output has %q", not)
		}
	}
	if t.Failed() {
		t.Logf("stdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
}

func TestBotStatusSelectsTheBot(t *testing.T) {
	for name, tc := range map[string]struct {
		args    string
		noSetup bool
		code    int
		out     string
		err     string
	}{
		"this machine":           {args: "", out: `"owner_connections":{"enabled":false}`},
		"by name":                {args: "codex@desk", noSetup: true, out: botB},
		"a chat bot by name":     {args: "helper", noSetup: true, out: `"platform":"slack"`},
		"by id":                  {args: "--installation " + botA, noSetup: true, out: botA},
		"no bot on this machine": {args: "", noSetup: true, code: 2, err: "helper"},
		"unknown name":           {args: "nobody", code: 2, err: "kei bot list"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeBots(t)
			if !tc.noSetup {
				f.setUpMachine(t)
			}
			var stdout, stderr bytes.Buffer
			code := runBotStatusCommand(splitArgs(tc.args), &stdout, &stderr, f.server.Client(), f.store)
			if code != tc.code || !strings.Contains(stdout.String(), tc.out) || !strings.Contains(stderr.String(), tc.err) {
				t.Errorf("code = %d, want %d\nstdout: %s\nstderr: %s", code, tc.code, stdout.String(), stderr.String())
			}
		})
	}
}

// connectStepsWithQuestion fakes the steps that touch this machine and keeps
// the real question.
func connectStepsWithQuestion(order *[]string) connectSteps {
	steps := recordingConnectSteps(order)
	steps.ownerConnections = connectOwnerConnections
	return steps
}

func TestConnectAsksAboutOwnerConnections(t *testing.T) {
	const later = "kei bot connections enable"
	on := func(f *fakeBots) { f.on = true }
	for name, tc := range map[string]struct {
		botConnectionsCase
		rerun bool
	}{
		"yes":                     {botConnectionsCase: botConnectionsCase{answer: "y\ny\n", write: enableCall, out: []string{"can now use your connected accounts", "kei bot connections disable"}, err: []string{"the only person who uses this agent", `"claude_code@laptop" in workspace "Main"`}}},
		"no":                      {botConnectionsCase: botConnectionsCase{answer: "y\nn\n", out: []string{later}}},
		"Enter":                   {botConnectionsCase: botConnectionsCase{answer: "y\n\n", out: []string{later}}},
		"end of input":            {botConnectionsCase: botConnectionsCase{answer: "y\n", out: []string{later}}},
		"--yes":                   {botConnectionsCase: botConnectionsCase{args: "--yes", answer: "y\ny\n", out: []string{later}, not: []string{"[y/N]"}}},
		"--yes without terminal":  {botConnectionsCase: botConnectionsCase{args: "--yes", answer: "y\ny\n", piped: true, out: []string{later}, not: []string{"[y/N]"}}},
		"re-run, off, yes":        {rerun: true, botConnectionsCase: botConnectionsCase{answer: "y\ny\n", write: enableCall, out: []string{"can now use"}}},
		"re-run, already on":      {rerun: true, botConnectionsCase: botConnectionsCase{answer: "y\ny\n", server: on, out: []string{"already"}, not: []string{"Allow this?"}}},
		"re-run, on, --yes":       {rerun: true, botConnectionsCase: botConnectionsCase{args: "--yes", server: on, out: []string{"already"}, not: []string{later}}},
		"re-run, not the owner":   {rerun: true, botConnectionsCase: botConnectionsCase{answer: "y\ny\n", server: func(f *fakeBots) { f.writeStatus = 403 }, write: enableCall, err: []string{"the server says no", "created or last rotated"}}},
		"the call fails":          {botConnectionsCase: botConnectionsCase{answer: "y\ny\n", server: func(f *fakeBots) { f.writeStatus = 500 }, write: enableCall, err: []string{"still off", later}}},
		"old server":              {botConnectionsCase: botConnectionsCase{answer: "y\ny\n", server: func(f *fakeBots) { f.oldServer = true }, err: []string{"does not support"}, not: []string{"Allow this?"}}},
		"identity is unavailable": {botConnectionsCase: botConnectionsCase{answer: "y\ny\n", server: func(f *fakeBots) { f.identity = 503 }, err: []string{later}, not: []string{"Allow this?"}}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeBots(t)
			if tc.rerun {
				f.setUpMachine(t)
			}
			if tc.server != nil {
				tc.server(f)
			}
			var order []string
			var stdout, stderr bytes.Buffer
			args := append([]string{"claude-code"}, splitArgs(tc.args)...)
			code := runConnect(args, &stdout, &stderr, strings.NewReader(tc.answer), !tc.piped, f.server.Client(), f.store, connectStepsWithQuestion(&order))
			tc.out = append(tc.out, "Connected claude-code to Kei.") // setup never fails because of the question
			checkBotConnections(t, tc.botConnectionsCase, f, code, stdout.String(), stderr.String())
			if init := slices.Contains(order, "init"); init == tc.rerun {
				t.Errorf("steps = %v", order)
			}
		})
	}
}

func TestConnectDoesNotAskWhenAStepFails(t *testing.T) {
	f := newFakeBots(t)
	steps := connectStepsWithQuestion(new([]string))
	steps.syncHarness = func(*connectFlow) error { return errors.New("sync failed") }
	var stdout, stderr bytes.Buffer
	code := runConnect([]string{"claude-code"}, &stdout, &stderr, strings.NewReader("y\ny\n"), true, f.server.Client(), f.store, steps)
	if code != 1 || len(f.writes) != 0 || strings.Contains(stderr.String(), "Allow this?") {
		t.Errorf("code = %d, writes = %v, stderr = %s", code, f.writes, stderr.String())
	}
}

// Every harness asks the same question, and it is about the bot this machine
// was set up with.
func TestConnectEveryHarness(t *testing.T) {
	for _, harnessName := range []string{"claude-code", "codex", "opencode", "cursor", "pi"} {
		for answer, write := range map[string]string{"y": enableCall, "n": ""} {
			t.Run(harnessName+"/"+answer, func(t *testing.T) {
				f := newFakeBots(t)
				var order []string
				var stdout, stderr bytes.Buffer
				code := runConnect([]string{harnessName}, &stdout, &stderr, strings.NewReader("y\n"+answer+"\n"), true, f.server.Client(), f.store, connectStepsWithQuestion(&order))
				checkBotConnections(t, botConnectionsCase{write: write, out: []string{"Connected " + harnessName + " to Kei."}, err: []string{"Allow this?"}}, f, code, stdout.String(), stderr.String())
				want := "init,credential,setup,bootstrap,service,sync"
				if harnessName == "pi" {
					want = "init,credential,setup,bootstrap,service,add,sync"
				}
				if got := strings.Join(order, ","); got != want {
					t.Errorf("steps = %s, want %s", got, want)
				}
				if f.on != (answer == "y") {
					t.Errorf("on = %v", f.on)
				}
				if _, err := loadRuntimeConfig(filepath.Join(homeDir(t), ".config", "kei.yaml")); err != nil {
					t.Error(err)
				}
			})
		}
	}
}

func homeDir(t *testing.T) string {
	t.Helper()
	path, err := defaultConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(filepath.Dir(path))
}

// The question checks for a terminal itself. It does not depend on an earlier
// question having refused.
func TestConnectQuestionNeedsATerminal(t *testing.T) {
	f := newFakeBots(t)
	f.setUpMachine(t)
	var stdout, stderr bytes.Buffer
	connectOwnerConnections(&connectFlow{client: f.server.Client(), store: f.store, stdout: &stdout, stderr: &stderr, stdin: strings.NewReader("y\n")})
	if f.on || len(f.writes) != 0 || strings.Contains(stderr.String(), "Allow this?") || !strings.Contains(stdout.String(), "kei bot connections enable") {
		t.Errorf("on = %v, writes = %v\nstdout: %s\nstderr: %s", f.on, f.writes, stdout.String(), stderr.String())
	}
}
