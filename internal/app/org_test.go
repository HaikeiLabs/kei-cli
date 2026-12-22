package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const (
	testOrgPath      = "/api/v1/organizations/" + testProfileOrgID
	testSettingsPath = testOrgPath + "/settings"
	testOrgJSON      = `{"id":"` + testProfileOrgID + `","name":"Acme Corp","created_at":"2026-01-01T00:00:00Z","desired_runtime_release":"0.22.0","runtime_update_mode":"report"}`
)

// orgConsole serves the organization and its settings, and answers a PATCH
// with the given status and body.
func orgConsole(t *testing.T, escrow bool, status int, body string) (*fakeConsole, *memoryCredentialStore) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	return newProfileConsole(t, func(w http.ResponseWriter, r consoleRequest) {
		switch {
		case r.Method == http.MethodPatch:
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		case r.Path == testOrgPath:
			_, _ = w.Write([]byte(testOrgJSON))
		case r.Path == testSettingsPath:
			_, _ = w.Write([]byte(settingsJSON(escrow)))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.Path)
		}
	})
}

func settingsJSON(escrow bool) string {
	value, _ := json.Marshal(escrow)
	return `{"name":"organizations/` + testProfileOrgID + `/settings","audit_escrow_enabled":` + string(value) + `}`
}

func runOrg(store credentialStore, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = runOrgCommand(args, &out, &errOut, strings.NewReader(""), http.DefaultClient, store)
	return code, out.String(), errOut.String()
}

func orgPatches(f *fakeConsole) []consoleRequest {
	var patches []consoleRequest
	for _, r := range f.all() {
		if r.Method != http.MethodGet {
			patches = append(patches, r)
		}
	}
	return patches
}

func TestOrgGet(t *testing.T) {
	fake, store := orgConsole(t, false, 0, "")
	code, stdout, stderr := runOrg(store, "get")
	if code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, stderr)
	}
	assertRequest(t, fake.only(t), http.MethodGet, testOrgPath)
	for _, want := range []string{testProfileOrgID, "Acme Corp", "0.22.0", "report"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, stdout)
		}
	}
	code, stdout, _ = runOrg(store, "get", "--json")
	var got map[string]any
	if err := json.Unmarshal([]byte(stdout), &got); err != nil || code != 0 || got["runtime_update_mode"] != "report" {
		t.Errorf("exit = %d, err = %v, stdout=%q", code, err, stdout)
	}
}

func TestOrgUpdate(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		query string
		body  string
	}{
		{"mode", []string{"--runtime-update-mode", "notify"}, "update_mask=runtime_update_mode", `{"runtime_update_mode":"notify"}`},
		{"release", []string{"--desired-runtime-release", "0.23.0"}, "update_mask=desired_runtime_release", `{"desired_runtime_release":"0.23.0"}`},
		{"no release", []string{"--desired-runtime-release", "none"}, "update_mask=desired_runtime_release", `{"desired_runtime_release":null}`},
		{"both", []string{"--runtime-update-mode", "notify", "--desired-runtime-release", "0.23.0"}, "update_mask=desired_runtime_release%2Cruntime_update_mode", `{"desired_runtime_release":"0.23.0","runtime_update_mode":"notify"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, store := orgConsole(t, false, http.StatusOK, `{"desired_runtime_release":"0.23.0","runtime_update_mode":"notify"}`)
			code, stdout, stderr := runOrg(store, append([]string{"update", "--yes"}, tc.args...)...)
			if code != 0 || !strings.Contains(stdout, "notify") {
				t.Fatalf("exit = %d, stdout=%q, stderr=%s", code, stdout, stderr)
			}
			patches := orgPatches(fake)
			if len(patches) != 1 {
				t.Fatalf("writes = %v, want one", patches)
			}
			assertRequest(t, patches[0], http.MethodPatch, testOrgPath)
			if patches[0].Query != tc.query || patches[0].Raw != tc.body {
				t.Errorf("sent %s %s, want %s %s", patches[0].Query, patches[0].Raw, tc.query, tc.body)
			}
		})
	}
}

func TestOrgSettingsGet(t *testing.T) {
	for escrow, want := range map[bool]string{true: "on", false: "off"} {
		fake, store := orgConsole(t, escrow, 0, "")
		code, stdout, stderr := runOrg(store, "settings", "get")
		if code != 0 || !strings.Contains(stdout, "Audit escrow: "+want) {
			t.Fatalf("exit = %d, stdout=%q, stderr=%s", code, stdout, stderr)
		}
		assertRequest(t, fake.only(t), http.MethodGet, testSettingsPath)
		_, stdout, _ = runOrg(store, "settings", "get", "--json")
		var got struct {
			Escrow *bool `json:"audit_escrow_enabled"`
		}
		if err := json.Unmarshal([]byte(stdout), &got); err != nil || got.Escrow == nil || *got.Escrow != escrow {
			t.Errorf("stdout = %q", stdout)
		}
	}
}

func TestOrgSettingsUpdate(t *testing.T) {
	for value, on := range map[string]bool{"on": true, "off": false} {
		fake, store := orgConsole(t, !on, http.StatusOK, settingsJSON(on))
		code, stdout, stderr := runOrg(store, "settings", "update", "--audit-escrow", value, "--yes")
		if code != 0 || !strings.Contains(stdout, value) || !strings.Contains(stdout, "Acme Corp") {
			t.Fatalf("exit = %d, stdout=%q, stderr=%s", code, stdout, stderr)
		}
		patches := orgPatches(fake)
		if len(patches) != 1 {
			t.Fatalf("writes = %v, want one", patches)
		}
		// The catalog reads a mask in the body only by consuming the body, so
		// the mask goes in the query.
		assertRequest(t, patches[0], http.MethodPatch, testSettingsPath)
		if want := `{"audit_escrow_enabled":` + map[bool]string{true: "true", false: "false"}[on] + `}`; patches[0].Query != "update_mask=audit_escrow_enabled" || patches[0].Raw != want {
			t.Errorf("sent %s %s, want %s", patches[0].Query, patches[0].Raw, want)
		}
	}
}

func TestOrgSettingsUpdateUnchanged(t *testing.T) {
	fake, store := orgConsole(t, true, http.StatusOK, settingsJSON(true))
	code, stdout, stderr := runOrg(store, "settings", "update", "--audit-escrow", "on")
	if code != 0 || len(orgPatches(fake)) != 0 || !strings.Contains(stdout, "already on") {
		t.Errorf("exit = %d, writes = %v, stdout=%q, stderr=%s", code, orgPatches(fake), stdout, stderr)
	}
}

// The confirmation says what changes and for whom, and without --yes nothing
// is written.
func TestOrgUpdateAsks(t *testing.T) {
	organization := "organization Acme Corp (" + testProfileOrgID + ")"
	for _, tc := range []struct {
		name   string
		escrow bool
		args   []string
		want   []string
	}{
		{"escrow on", false, []string{"settings", "update", "--audit-escrow", "on"}, []string{"Turn on audit escrow for " + organization, "every workspace", "Kei", "decrypt", "--yes"}},
		{"escrow off", true, []string{"settings", "update", "--audit-escrow", "off"}, []string{"Turn off audit escrow for " + organization, "every workspace", "only your own keys", "already", "--yes"}},
		{"update", false, []string{"update", "--runtime-update-mode", "notify", "--desired-runtime-release", "none"}, []string{organization, "every runtime", "report to notify", "0.22.0 to none", "--yes"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, store := orgConsole(t, tc.escrow, http.StatusOK, "{}")
			code, _, stderr := runOrg(store, tc.args...)
			if code != 2 || len(orgPatches(fake)) != 0 {
				t.Errorf("exit = %d, writes = %v, want 2 and none", code, orgPatches(fake))
			}
			for _, want := range tc.want {
				if !strings.Contains(stderr, want) {
					t.Errorf("confirmation lacks %q: %s", want, stderr)
				}
			}
		})
	}
}

func TestOrgErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		code    int
		patches int
		want    string
	}{
		{"nothing to update", []string{"update", "--yes"}, 2, 0, "--runtime-update-mode"},
		{"bad mode", []string{"update", "--runtime-update-mode", "auto", "--yes"}, 2, 0, "report or notify"},
		// An unset shell variable must not clear the release.
		{"blank release", []string{"update", "--desired-runtime-release", "", "--yes"}, 2, 0, "none"},
		{"no name flag", []string{"update", "--name", "Other", "--yes"}, 2, 0, "not defined"},
		{"no escrow value", []string{"settings", "update", "--yes"}, 2, 0, "--audit-escrow"},
		{"bad escrow value", []string{"settings", "update", "--audit-escrow", "true", "--yes"}, 2, 0, "on or off"},
		{"blank escrow value", []string{"settings", "update", "--audit-escrow", "", "--yes"}, 2, 0, "on or off"},
		{"argument", []string{"settings", "update", "--audit-escrow", "on", "extra"}, 2, 0, "positional"},
		{"escrow without a key", []string{"settings", "update", "--audit-escrow", "on", "--yes"}, 1, 1, "at least one active customer encryption key"},
		{"refused update", []string{"update", "--runtime-update-mode", "notify", "--yes"}, 1, 1, "at least one active customer encryption key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, store := orgConsole(t, false, http.StatusPreconditionFailed, `{"error":{"code":412,"message":"cannot enable escrow without at least one active customer encryption key\u001b[2J"}}`)
			code, stdout, stderr := runOrg(store, tc.args...)
			if code != tc.code || stdout != "" || !strings.Contains(stderr, tc.want) || strings.Contains(stderr, "\x1b") {
				t.Errorf("exit = %d, stdout=%q, stderr=%q, want %d and %q", code, stdout, stderr, tc.code, tc.want)
			}
			if len(orgPatches(fake)) != tc.patches {
				t.Errorf("writes = %d, want %d", len(orgPatches(fake)), tc.patches)
			}
		})
	}
}

func TestOrgWiredIntoMain(t *testing.T) {
	for _, args := range [][]string{{"get"}, {"update"}, {"settings", "get"}, {"settings", "update"}} {
		var stdout, stderr bytes.Buffer
		name := strings.Join(args, " ")
		if code := Main("test", "org", append(args, "--help"), &stdout, &stderr, strings.NewReader("")); code != 0 || !strings.Contains(stdout.String(), "Usage: kei org "+name) {
			t.Errorf("%s --help: exit = %d, stdout=%q, stderr=%q", name, code, stdout.String(), stderr.String())
		}
		if got := dispatchedCommandPath("org", args); got != "org."+strings.Join(args, ".") {
			t.Errorf("client header command = %q", got)
		}
	}
}
