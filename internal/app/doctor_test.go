package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HaikeiLabs/kei-cli/internal/harness"
)

// doctorHarness is an in-memory harness: it is detected when detected is set
// and installs hook as its audit hook.
type doctorHarness struct {
	kind     string
	detected bool
	hook     map[string][]byte
}

func (h doctorHarness) Kind() string                                  { return h.kind }
func (h doctorHarness) Detect(harness.Env) bool                       { return h.detected }
func (h doctorHarness) Targets(harness.Env) ([]harness.Target, error) { return nil, nil }
func (h doctorHarness) Render(harness.Bundle) (harness.Rendered, error) {
	return harness.Rendered{}, nil
}
func (h doctorHarness) Apply(context.Context, harness.Rendered, harness.ApplyOpts) (harness.Result, error) {
	return harness.Result{}, nil
}
func (h doctorHarness) SkillDirs(harness.Env) []string                          { return nil }
func (h doctorHarness) ImportRules(harness.Env, string) ([]harness.Rule, error) { return nil, nil }
func (h doctorHarness) HookSpec(harness.Env) *harness.HookSpec {
	if h.hook == nil {
		return nil
	}
	return &harness.HookSpec{Files: h.hook}
}

const doctorTestToken = "kei_rt_secret_value_do_not_print"

var doctorNow = time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)

// fakeDoctorProbes returns probes for a healthy macOS machine: the service is
// installed and loaded, no harness is detected and the bundle is active.
func fakeDoctorProbes(t *testing.T, files map[string][]byte) doctorProbes {
	t.Helper()
	oldHome := userHomeDirFn
	userHomeDirFn = func() (string, error) { return "/home/test", nil }
	t.Cleanup(func() { userHomeDirFn = oldHome })
	if files == nil {
		files = map[string][]byte{}
	}
	if _, ok := files[serviceDefinitionPathFor("darwin")]; !ok {
		files[serviceDefinitionPathFor("darwin")] = []byte("<key>RunAtLoad</key>\n\t<true/>")
	}
	return doctorProbes{
		goos: "darwin",
		now:  func() time.Time { return doctorNow },
		home: func() (string, error) { return "/home/test", nil },
		readFile: func(path string) ([]byte, error) {
			if b, ok := files[path]; ok {
				return b, nil
			}
			return nil, os.ErrNotExist
		},
		serviceLoaded:  func(string, string) bool { return true },
		serviceEnabled: func(string) bool { return true },
		runProxy: func(string, []string, ...string) ([]byte, error) {
			return []byte(`{"state":"active","bundle_version":7,"not_after":"2026-10-11T12:00:00Z"}`), nil
		},
		loadConfig: func(string) (runtimeConfig, error) {
			return runtimeConfig{ControlPlaneURL: "https://kei.example", RuntimeToken: doctorTestToken, ProxyPath: "/opt/kei-proxy"}, nil
		},
		defaultProxy: func() string { return "kei-proxy" },
		executable:   func() (string, error) { return "/opt/kei", nil },
		fileModTime:  func(string) (time.Time, bool) { return time.Time{}, false },
		heartbeatProcessStart: func() (time.Time, bool) {
			return time.Time{}, false
		},
		serveProcessStart: func() (time.Time, bool) {
			return time.Time{}, false
		},
		upgradeRelease: func() (string, string, error) {
			return "", "", errors.New("offline")
		},
		binaryVersion:       func(string, string) (string, bool) { return "", false },
		configPath:          "/home/test/.config/kei/config.yaml",
		registry:            harness.NewRegistry(),
		heartbeatFromServer: func(config runtimeConfig, _ credentialStore) (*time.Time, error) { return nil, errHeartbeatNotAvailable },
	}
}

func TestCheckRuntimeService(t *testing.T) {
	tests := []struct {
		name    string
		goos    string
		plist   []byte
		missing bool
		loaded  bool
		enabled bool
		want    string
		detail  string
	}{
		{name: "darwin healthy", goos: "darwin", loaded: true, want: doctorPass},
		{name: "darwin not installed", goos: "darwin", missing: true, loaded: true, want: doctorFail, detail: "not installed"},
		{name: "darwin not loaded", goos: "darwin", loaded: false, want: doctorFail, detail: "not loaded"},
		{name: "darwin no RunAtLoad", goos: "darwin", plist: []byte("<key>KeepAlive</key><true/>"), loaded: true, want: doctorFail, detail: "start at login"},
		{name: "linux healthy", goos: "linux", loaded: true, enabled: true, want: doctorPass},
		{name: "linux not enabled", goos: "linux", loaded: true, enabled: false, want: doctorFail, detail: "start at login"},
		{name: "unsupported platform", goos: "windows", want: doctorWarn},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := fakeDoctorProbes(t, nil)
			p.goos = tt.goos
			files := map[string][]byte{}
			if !tt.missing {
				plist := tt.plist
				if plist == nil {
					plist = []byte("<key>RunAtLoad</key>\n\t<true/>")
				}
				files[serviceDefinitionPathFor(tt.goos)] = plist
			}
			p.readFile = func(path string) ([]byte, error) {
				if b, ok := files[path]; ok {
					return b, nil
				}
				return nil, os.ErrNotExist
			}
			p.serviceLoaded = func(string, string) bool { return tt.loaded }
			p.serviceEnabled = func(string) bool { return tt.enabled }
			got := checkRuntimeService(p)
			if got.Status != tt.want || !strings.Contains(got.Detail, tt.detail) {
				t.Fatalf("got %s %q, want %s containing %q", got.Status, got.Detail, tt.want, tt.detail)
			}
			if got.Status == doctorFail && got.Fix != "kei runtime service install" {
				t.Fatalf("fix = %q", got.Fix)
			}
		})
	}
}

func TestCheckHeartbeat(t *testing.T) {
	tests := []struct {
		name    string
		goos    string
		service string
		detail  string
	}{
		{name: "darwin points at the log", goos: "darwin", service: doctorPass, detail: "/home/test/Library/Logs/kei-runtime.log"},
		{name: "linux points at journalctl", goos: "linux", service: doctorPass, detail: "journalctl --user -u kei"},
		{name: "service down", goos: "darwin", service: doctorFail, detail: "not running"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := fakeDoctorProbes(t, nil)
			p.goos = tt.goos
			got := checkHeartbeat(p, doctorResult{Status: tt.service})
			if got.Status != doctorWarn || !strings.Contains(got.Detail, tt.detail) || got.Fix != "kei runtime service status" {
				t.Fatalf("got %+v, want WARN containing %q", got, tt.detail)
			}
		})
	}
}

func TestCheckHeartbeatServer(t *testing.T) {
	now := doctorNow
	fresh := now.Add(-40 * time.Second)
	stale := now.Add(-30 * time.Minute)
	tests := []struct {
		name       string
		lastHB     *time.Time
		err        error
		configOK   bool
		wantStatus string
		wantDetail string
		wantFix    string
	}{
		{name: "fresh heartbeat", lastHB: &fresh, configOK: true, wantStatus: doctorPass, wantDetail: "last heartbeat 40s ago", wantFix: ""},
		{name: "stale heartbeat", lastHB: &stale, configOK: true, wantStatus: doctorWarn, wantDetail: "last heartbeat 30m", wantFix: "kei runtime service status"},
		{name: "null heartbeat (never)", lastHB: nil, configOK: true, wantStatus: doctorFail, wantDetail: "no heartbeat received yet", wantFix: "kei runtime service status"},
		{name: "not logged in", lastHB: nil, err: errHeartbeatNotAvailable, configOK: true, wantStatus: doctorWarn, wantDetail: "/home/test/Library/Logs/kei-runtime.log", wantFix: "kei runtime service status"},
		{name: "no config file", lastHB: nil, configOK: false, wantStatus: doctorWarn, wantDetail: "/home/test/Library/Logs/kei-runtime.log", wantFix: "kei runtime service status"},
		{name: "request error", lastHB: nil, err: errors.New("network error"), configOK: true, wantStatus: doctorWarn, wantDetail: "/home/test/Library/Logs/kei-runtime.log", wantFix: "kei runtime service status"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := fakeDoctorProbes(t, nil)
			p.now = func() time.Time { return now }
			if !tt.configOK {
				p.loadConfig = func(string) (runtimeConfig, error) {
					return runtimeConfig{}, os.ErrNotExist
				}
			}
			p.heartbeatFromServer = func(config runtimeConfig, _ credentialStore) (*time.Time, error) {
				return tt.lastHB, tt.err
			}
			got := checkHeartbeat(p, doctorResult{Status: doctorPass})
			if got.Status != tt.wantStatus || !strings.Contains(got.Detail, tt.wantDetail) || got.Fix != tt.wantFix {
				t.Fatalf("checkHeartbeat = {%s %q fix=%q}, want {%s %q fix=%q}",
					got.Status, got.Detail, got.Fix, tt.wantStatus, tt.wantDetail, tt.wantFix)
			}
		})
	}
}

// TestCheckHeartbeatTokenStoreFallback proves the heartbeat check reads the
// CLI token through the injected credential store: a keyring-less machine
// with a token file still gets a server-side PASS, and a machine with no
// token anywhere warns "not logged in" instead of pointing at journalctl.
func TestCheckHeartbeatTokenStoreFallback(t *testing.T) {
	hb := doctorNow.Add(-40 * time.Second)
	var gotCLIAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/runtime/whoami":
			fmt.Fprint(w, `{"id":"inst-1","org_id":"org-1","platform":"cli"}`)
		case r.URL.Path == "/api/v1/organizations/org-1/runtime-installations/inst-1":
			gotCLIAuth = r.Header.Get("Authorization")
			fmt.Fprintf(w, `{"id":"inst-1","last_heartbeat_at":%q}`, hb.UTC().Format(time.RFC3339))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("KEI_WEB_URL", server.URL)

	newProbes := func(t *testing.T) doctorProbes {
		p := fakeDoctorProbes(t, nil)
		p.loadConfig = func(string) (runtimeConfig, error) {
			return runtimeConfig{ControlPlaneURL: server.URL, RuntimeToken: doctorTestToken}, nil
		}
		p.credentialStore = &tokenStore{
			keyringGet: func(string, string) (string, error) { return "", errors.New("keyring unavailable") },
		}
		p.heartbeatFromServer = defaultHeartbeatFromServer
		return p
	}

	t.Run("token file fallback passes", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		path := filepath.Join(home, ".config", "kei", "tokens", tokenFileAccount(server.URL))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("kei_cli_file_token"), 0o600); err != nil {
			t.Fatal(err)
		}
		got := checkHeartbeat(newProbes(t), doctorResult{Status: doctorPass})
		if got.Status != doctorPass || !strings.Contains(got.Detail, "last heartbeat 40s ago") || got.Fix != "" {
			t.Fatalf("got %+v, want PASS with last heartbeat 40s ago", got)
		}
		if gotCLIAuth != "Bearer kei_cli_file_token" {
			t.Fatalf("server saw Authorization %q, want the token file's token", gotCLIAuth)
		}
	})

	t.Run("no token anywhere warns not logged in", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		got := checkHeartbeat(newProbes(t), doctorResult{Status: doctorPass})
		if got.Status != doctorWarn || !strings.Contains(got.Detail, "not logged in; run kei login") {
			t.Fatalf("got %+v, want WARN not logged in", got)
		}
		if strings.Contains(got.Detail, "journalctl") {
			t.Fatalf("detail must not point at journalctl: %q", got.Detail)
		}
	})
}

func TestFriendlyDuration(t *testing.T) {
	tests := []struct {
		d    time.Duration
		want string
	}{
		{40 * time.Second, "40s"},
		{90 * time.Second, "1m 30s"},
		{5 * time.Minute, "5m"},
		{62 * time.Minute, "1h 2m"},
		{2 * time.Hour, "2h"},
		{25*time.Hour + 30*time.Minute, "25h 30m"},
	}
	for _, tt := range tests {
		got := friendlyDuration(tt.d)
		if got != tt.want {
			t.Errorf("friendlyDuration(%v) = %q, want %q", tt.d, got, tt.want)
		}
	}
}

func TestParsePSElapsed(t *testing.T) {
	tests := []struct {
		in   string
		want time.Duration
		ok   bool
	}{
		{"12:34:56", 12*time.Hour + 34*time.Minute + 56*time.Second, true},
		{"00:00:05", 5 * time.Second, true},
		{"99:59:59", 99*time.Hour + 59*time.Minute + 59*time.Second, true},
		{"3-04:05:06", 3*24*time.Hour + 4*time.Hour + 5*time.Minute + 6*time.Second, true},
		{"", 0, false},
		{"12:34", 12*time.Minute + 34*time.Second, true},
		{"05:07", 5*time.Minute + 7*time.Second, true},
		{"1-02:03", 24*time.Hour + 2*time.Minute + 3*time.Second, true},
		{"abc", 0, false},
	}
	for _, tt := range tests {
		got, ok := parsePSElapsed(tt.in)
		if ok != tt.ok || got != tt.want {
			t.Fatalf("parsePSElapsed(%q) = %v, %v; want %v, %v", tt.in, got, ok, tt.want, tt.ok)
		}
	}
}

func TestCheckStaleProcess(t *testing.T) {
	start := doctorNow
	newer := doctorNow.Add(30 * time.Minute)
	older := doctorNow.Add(-1 * time.Hour)
	tests := []struct {
		name      string
		procStart time.Time
		procFound bool
		keiMod    time.Time
		keiOK     bool
		proxyMod  time.Time
		proxyOK   bool
		want      string
		detail    string
	}{
		{name: "no process", procFound: false, want: doctorPass, detail: "no running heartbeat process"},
		{name: "matches both", procStart: start, procFound: true, keiMod: older, keiOK: true, proxyMod: older, proxyOK: true, want: doctorPass, detail: "matches"},
		{name: "kei newer", procStart: start, procFound: true, keiMod: newer, keiOK: true, proxyMod: older, proxyOK: true, want: doctorWarn, detail: "before kei was last modified"},
		{name: "proxy newer", procStart: start, procFound: true, keiMod: older, keiOK: true, proxyMod: newer, proxyOK: true, want: doctorWarn, detail: "before kei-proxy was last modified"},
		{name: "both newer", procStart: start, procFound: true, keiMod: newer, keiOK: true, proxyMod: newer, proxyOK: true, want: doctorWarn, detail: "before kei and kei-proxy was last modified"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := fakeDoctorProbes(t, nil)
			p.heartbeatProcessStart = func() (time.Time, bool) { return tt.procStart, tt.procFound }
			p.executable = func() (string, error) { return "/opt/kei", nil }
			p.fileModTime = func(path string) (time.Time, bool) {
				switch path {
				case "/opt/kei":
					return tt.keiMod, tt.keiOK
				case "/opt/kei-proxy":
					return tt.proxyMod, tt.proxyOK
				}
				return time.Time{}, false
			}
			got := checkStaleProcess(p)
			if got.Status != tt.want || !strings.Contains(got.Detail, tt.detail) {
				t.Fatalf("got %s %q, want %s containing %q", got.Status, got.Detail, tt.want, tt.detail)
			}
			if got.Status == doctorWarn && !strings.HasSuffix(got.Detail, doctorStaleFixHint) {
				t.Fatalf("detail = %q, want it to end with %q", got.Detail, doctorStaleFixHint)
			}
			if got.Status == doctorWarn && got.Fix != "kei runtime service install" {
				t.Fatalf("fix = %q", got.Fix)
			}
		})
	}
}

func TestCheckStaleServeProcess(t *testing.T) {
	start := doctorNow
	newer := doctorNow.Add(30 * time.Minute)
	older := doctorNow.Add(-1 * time.Hour)
	fix := serveAgentRestartCommand("darwin")
	tests := []struct {
		name      string
		procStart time.Time
		procFound bool
		proxyMod  time.Time
		proxyOK   bool
		want      string
		detail    string
	}{
		{name: "no process", procFound: false, want: doctorPass, detail: "no running serve process"},
		{name: "matches binary", procStart: start, procFound: true, proxyMod: older, proxyOK: true, want: doctorPass, detail: "matches the installed binary"},
		{name: "proxy newer", procStart: start, procFound: true, proxyMod: newer, proxyOK: true, want: doctorWarn, detail: "started before kei-proxy was last modified"},
		{name: "binary stat fails", procStart: start, procFound: true, proxyOK: false, want: doctorPass, detail: "matches the installed binary"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := fakeDoctorProbes(t, nil)
			p.serveProcessStart = func() (time.Time, bool) { return tt.procStart, tt.procFound }
			p.fileModTime = func(path string) (time.Time, bool) {
				if path == "/opt/kei-proxy" {
					return tt.proxyMod, tt.proxyOK
				}
				return time.Time{}, false
			}
			got := checkStaleServeProcess(p)
			if got.Status != tt.want || !strings.Contains(got.Detail, tt.detail) {
				t.Fatalf("got %s %q, want %s containing %q", got.Status, got.Detail, tt.want, tt.detail)
			}
			if got.Status == doctorWarn && !strings.HasSuffix(got.Detail, doctorStaleFixHint) {
				t.Fatalf("detail = %q, want it to end with %q", got.Detail, doctorStaleFixHint)
			}
			if got.Name != "stale serve process" {
				t.Fatalf("name = %q", got.Name)
			}
			if got.Status == doctorWarn && got.Fix != fix {
				t.Fatalf("fix = %q, want %q", got.Fix, fix)
			}
		})
	}
}

func TestCheckUpgradeAvailable(t *testing.T) {
	tests := []struct {
		name       string
		latest     string
		pinned     string
		relErr     error
		keiVer     string
		keiOK      bool
		proxyVer   string
		proxyOK    bool
		want       string
		wantDetail string
	}{
		{name: "newer release", latest: "0.3.0", pinned: "0.2.5", keiVer: "0.2.0", keiOK: true, proxyVer: "0.2.4", proxyOK: true,
			want: doctorWarn, wantDetail: "kei 0.2.0 installed, 0.3.0 latest; kei-proxy 0.2.4 installed, 0.2.5 latest. Run: kei upgrade"},
		{name: "newer release, pinned kei-proxy unreadable", latest: "0.3.0", keiVer: "0.2.0", keiOK: true, proxyVer: "0.2.4", proxyOK: true,
			want: doctorWarn, wantDetail: "kei 0.2.0 installed, 0.3.0 latest; kei-proxy 0.2.4 installed. Run: kei upgrade"},
		{name: "newer release, installed kei-proxy unknown", latest: "0.3.0", pinned: "0.2.5", keiVer: "0.2.0", keiOK: true,
			want: doctorWarn, wantDetail: "kei 0.2.0 installed, 0.3.0 latest; kei-proxy not found, 0.2.5 latest. Run: kei upgrade"},
		{name: "only the bundled kei-proxy is newer", latest: "0.3.0", pinned: "0.12.0", keiVer: "0.3.0", keiOK: true, proxyVer: "0.9.1", proxyOK: true,
			want: doctorWarn, wantDetail: "kei 0.3.0 installed, 0.3.0 latest; kei-proxy 0.9.1 installed, 0.12.0 latest. Run: kei upgrade"},
		{name: "up to date", latest: "0.2.0", pinned: "0.12.0", keiVer: "0.2.0", keiOK: true, proxyVer: "0.12.0", proxyOK: true,
			want: doctorPass, wantDetail: "kei 0.2.0 installed, 0.2.0 latest; kei-proxy 0.12.0 installed, 0.12.0 latest (up to date)"},
		{name: "running newer than latest", latest: "0.2.0", keiVer: "9.9.9", keiOK: true,
			want: doctorPass, wantDetail: "kei 9.9.9 installed, 0.2.0 latest; kei-proxy not found (up to date)"},
		{name: "offline", relErr: errors.New("connection refused"),
			want: doctorPass, wantDetail: "could not check for a newer release (offline?)"},
		{name: "running version unknown", latest: "0.3.0", keiOK: false,
			want: doctorPass, wantDetail: "could not check for a newer release (unknown running version)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := fakeDoctorProbes(t, nil)
			p.upgradeRelease = func() (string, string, error) { return tt.latest, tt.pinned, tt.relErr }
			p.binaryVersion = func(path, name string) (string, bool) {
				switch name {
				case "kei":
					return tt.keiVer, tt.keiOK
				case "kei-proxy":
					return tt.proxyVer, tt.proxyOK
				}
				return "", false
			}
			got := checkUpgradeAvailable(p)
			if got.Status != tt.want || got.Detail != tt.wantDetail {
				t.Fatalf("got %s %q, want %s %q", got.Status, got.Detail, tt.want, tt.wantDetail)
			}
			if got.Name != "upgrade available" {
				t.Fatalf("name = %q", got.Name)
			}
			if got.Fix != "" {
				t.Fatalf("fix = %q, want none: doctor never runs upgrade", got.Fix)
			}
		})
	}
}

// TestUpgradeReleaseInfo proves the default release probe parses latest.txt
// with resolveReleaseVersion, reads the release's pinned KEI_PROXY_VERSION
// best effort, and treats a garbage or unreachable latest.txt as an error.
func TestUpgradeReleaseInfo(t *testing.T) {
	client := releaseTestClient(func(url string) (int, []byte) {
		switch {
		case strings.HasSuffix(url, "/kei-cli/latest.txt"):
			return 200, []byte("v0.3.0\n")
		case strings.HasSuffix(url, "/kei-cli/KEI_PROXY_VERSION"):
			return 200, []byte("v0.8.8\n")
		}
		return http.StatusNotFound, nil
	})
	latest, proxy, err := upgradeReleaseInfo(client, "https://release.test")
	if err != nil || latest != "0.3.0" || proxy != "0.8.8" {
		t.Fatalf("got %q, %q, %v; want 0.3.0, 0.8.8, nil", latest, proxy, err)
	}

	client = releaseTestClient(func(url string) (int, []byte) {
		if strings.HasSuffix(url, "/kei-cli/latest.txt") {
			return 200, []byte("not-a-version")
		}
		return http.StatusNotFound, nil
	})
	if _, _, err := upgradeReleaseInfo(client, "https://release.test"); err == nil {
		t.Fatalf("garbage latest.txt must be an error")
	}

	client = releaseTestClient(func(url string) (int, []byte) {
		if strings.HasSuffix(url, "/kei-cli/latest.txt") {
			return 200, []byte("0.3.0")
		}
		return http.StatusNotFound, nil
	})
	latest, proxy, err = upgradeReleaseInfo(client, "https://release.test")
	if err != nil || latest != "0.3.0" || proxy != "" {
		t.Fatalf("got %q, %q, %v; want 0.3.0, \"\", nil when the pin is unreadable", latest, proxy, err)
	}
}

// TestServeProcessStartFromPS proves the serve probe reads the etime of the
// "kei-proxy serve" process and never the "kei-proxy runtime heartbeat"
// process in the same ps output.
func TestServeProcessStartFromPS(t *testing.T) {
	now := doctorNow
	out := strings.Join([]string{
		"  ELAPSED COMMAND",
		"  1-02:03:04 /sbin/launchd",
		"  00:10:00 /Users/x/.local/bin/kei-proxy runtime heartbeat --config /Users/x/.config/kei/config.yaml",
		"  01:05:00 /opt/homebrew/bin/kei-proxy serve",
	}, "\n")
	got, ok := serveProcessStartFromPS(out, now)
	if !ok {
		t.Fatalf("expected the serve process to be found in %q", out)
	}
	want := now.Add(-1*time.Hour - 5*time.Minute)
	if !got.Equal(want) {
		t.Fatalf("start = %v, want %v", got, want)
	}
	if _, ok := serveProcessStartFromPS("", now); ok {
		t.Fatalf("empty ps output must not report a serve process")
	}
}

func TestCheckHarnessHooks(t *testing.T) {
	const settings = "/home/test/.claude/settings.json"
	const plugin = "/home/test/.config/opencode/plugins/kei-audit.js"
	jsonHook := map[string][]byte{settings: []byte(`{"PreToolUse":[{"matcher":"*","hooks":[{"type":"command","command":"kei-proxy hook claude"}]}]}`)}
	fileHook := map[string][]byte{plugin: []byte("// managed by kei harness sync\nspawn(['kei-proxy','hook','opencode'])\n")}
	tests := []struct {
		name    string
		h       doctorHarness
		files   map[string][]byte
		want    string
		detail  string
		results int
	}{
		{name: "no harness detected", h: doctorHarness{kind: "claude_code", hook: jsonHook}, want: doctorPass, detail: "no harness"},
		{name: "detected harness without hook spec is skipped", h: doctorHarness{kind: "custom", detected: true}, want: doctorPass, detail: "no harness"},
		{name: "json hook installed", h: doctorHarness{kind: "claude_code", detected: true, hook: jsonHook},
			files: map[string][]byte{settings: []byte(`{"permissions":{},"hooks":{"PreToolUse":[{"matcher":"*","hooks":[{"type":"command","command":"kei-proxy hook claude","timeout":5}]}]}}`)},
			want:  doctorPass, detail: "installed"},
		{name: "json config missing", h: doctorHarness{kind: "claude_code", detected: true, hook: jsonHook}, want: doctorFail, detail: "not readable"},
		{name: "json hook absent", h: doctorHarness{kind: "claude_code", detected: true, hook: jsonHook},
			files: map[string][]byte{settings: []byte(`{"hooks":{}}`)}, want: doctorFail, detail: "kei-proxy hook claude missing"},
		{name: "stale harness uuid hook", h: doctorHarness{kind: "claude_code", detected: true, hook: jsonHook},
			files: map[string][]byte{settings: []byte(`{"hooks":{"PreToolUse":[{"hooks":[{"command":"kei-proxy hook claude --harness 6f1c0b8e-0000-4000-8000-000000000001"}]}]}}`)},
			want:  doctorFail, detail: "stale --harness"},
		{name: "unparseable config", h: doctorHarness{kind: "codex", detected: true, hook: jsonHook},
			files: map[string][]byte{settings: []byte(`{`)}, want: doctorFail, detail: "cannot parse"},
		{name: "owned file current", h: doctorHarness{kind: "opencode", detected: true, hook: fileHook},
			files: map[string][]byte{plugin: fileHook[plugin]}, want: doctorPass},
		{name: "owned file out of date", h: doctorHarness{kind: "opencode", detected: true, hook: fileHook},
			files: map[string][]byte{plugin: []byte("// old plugin\n")}, want: doctorFail, detail: "out of date"},
		{name: "owned file with stale uuid", h: doctorHarness{kind: "opencode", detected: true, hook: fileHook},
			files: map[string][]byte{plugin: []byte("spawn(['kei-proxy','hook','opencode','--harness ','abc'])")}, want: doctorFail, detail: "stale --harness"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := fakeDoctorProbes(t, tt.files)
			p.registry = harness.NewRegistry(tt.h)
			got := checkHarnessHooks(p)
			if len(got) != 1 {
				t.Fatalf("got %d results, want 1: %+v", len(got), got)
			}
			if got[0].Status != tt.want || !strings.Contains(got[0].Detail, tt.detail) {
				t.Fatalf("got %s %q, want %s containing %q", got[0].Status, got[0].Detail, tt.want, tt.detail)
			}
			if got[0].Status == doctorFail && got[0].Fix != "kei harness sync --harness "+tt.h.kind {
				t.Fatalf("fix = %q", got[0].Fix)
			}
		})
	}
}

func TestCheckPolicyBundle(t *testing.T) {
	tests := []struct {
		name   string
		out    string
		err    error
		want   string
		detail string
	}{
		{name: "active", out: `{"state":"active","bundle_version":7,"not_after":"2026-10-11T12:00:00Z","last_success":"2026-10-10T11:59:00Z"}`, want: doctorPass, detail: "bundle 7 active, not_after 2026-10-11T12:00:00Z, last refresh 2026-10-10T11:59:00Z"},
		{name: "stale but valid", out: `{"state":"stale_but_valid","bundle_version":7,"not_after":"2026-10-11T12:00:00Z"}`, want: doctorWarn, detail: "stale_but_valid"},
		{name: "expired by state", out: `{"state":"expired","bundle_version":7,"not_after":"2026-10-09T12:00:00Z","last_success":"2026-10-10T11:59:00Z"}`, err: errors.New("exit status 1"), want: doctorFail, detail: "expired (not_after 2026-10-09T12:00:00Z, last refresh 2026-10-10T11:59:00Z)"},
		{name: "active but past not_after", out: `{"state":"active","bundle_version":7,"not_after":"2026-10-10T11:59:59Z"}`, want: doctorFail, detail: "expired"},
		{name: "cold", out: `{"state":"cold","policy_count":0,"tool_count":0}`, err: errors.New("exit status 1"), want: doctorFail, detail: "bundle state cold, not_after unknown"},
		{name: "proxy missing", err: errors.New("executable file not found"), want: doctorFail, detail: "cannot run /opt/kei-proxy policy show"},
		{name: "garbage output", out: "not json", want: doctorFail, detail: "no bundle state"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := fakeDoctorProbes(t, nil)
			var gotPath string
			var gotArgs []string
			p.runProxy = func(path string, env []string, args ...string) ([]byte, error) {
				gotPath, gotArgs = path, args
				return []byte(tt.out), tt.err
			}
			got := checkPolicyBundle(p)
			if got.Status != tt.want || !strings.Contains(got.Detail, tt.detail) {
				t.Fatalf("got %s %q, want %s containing %q", got.Status, got.Detail, tt.want, tt.detail)
			}
			if gotPath != "/opt/kei-proxy" || strings.Join(gotArgs, " ") != "policy show" {
				t.Fatalf("ran %s %v", gotPath, gotArgs)
			}
			if got.Fix != "kei-proxy policy sync --force" {
				t.Fatalf("fix = %q", got.Fix)
			}
		})
	}
}

func TestCheckPolicyBundleProxyLookup(t *testing.T) {
	p := fakeDoctorProbes(t, nil)
	p.loadConfig = func(string) (runtimeConfig, error) { return runtimeConfig{}, os.ErrNotExist }
	var gotPath string
	var gotEnv []string
	p.runProxy = func(path string, env []string, args ...string) ([]byte, error) {
		gotPath, gotEnv = path, env
		return nil, errors.New("not found")
	}
	checkPolicyBundle(p)
	if gotPath != "kei-proxy" || len(gotEnv) != 0 {
		t.Fatalf("ran %q with env %v, want the default proxy and no runtime env", gotPath, gotEnv)
	}

	p = fakeDoctorProbes(t, nil)
	p.runProxy = func(path string, env []string, args ...string) ([]byte, error) {
		gotEnv = env
		return []byte(`{"state":"active","not_after":"2026-10-11T12:00:00Z"}`), nil
	}
	checkPolicyBundle(p)
	if !strings.Contains(strings.Join(gotEnv, "\n"), "KEI_RUNTIME_TOKEN="+doctorTestToken) {
		t.Fatalf("runtime env not passed to kei-proxy: %v", len(gotEnv))
	}
}

func TestRunDoctor(t *testing.T) {
	t.Run("all pass exits 0", func(t *testing.T) {
		var out bytes.Buffer
		p := fakeDoctorProbes(t, nil)
		if code := runDoctor(p, &out); code != 0 {
			t.Fatalf("exit %d, output:\n%s", code, out.String())
		}
		for _, want := range []string{"PASS  runtime service:", "WARN  heartbeat:", "PASS  harness hooks:", "PASS  policy bundle: bundle 7 active"} {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("output missing %q:\n%s", want, out.String())
			}
		}
		if strings.Contains(out.String(), "fix: kei runtime service install") {
			t.Fatalf("fix printed for a passing check:\n%s", out.String())
		}
	})
	t.Run("any fail exits 1 with the fix", func(t *testing.T) {
		var out bytes.Buffer
		p := fakeDoctorProbes(t, nil)
		p.serviceLoaded = func(string, string) bool { return false }
		if code := runDoctor(p, &out); code != 1 {
			t.Fatalf("exit %d, want 1", code)
		}
		if !strings.Contains(out.String(), "FAIL  runtime service:") || !strings.Contains(out.String(), "fix: kei runtime service install") {
			t.Fatalf("output:\n%s", out.String())
		}
	})
	t.Run("upgrade available warns but exits 0", func(t *testing.T) {
		var out bytes.Buffer
		p := fakeDoctorProbes(t, nil)
		p.upgradeRelease = func() (string, string, error) { return "9.9.9", "", nil }
		p.binaryVersion = func(path, name string) (string, bool) {
			if name == "kei" {
				return "0.2.0", true
			}
			return "", false
		}
		if code := runDoctor(p, &out); code != 0 {
			t.Fatalf("exit %d, output:\n%s", code, out.String())
		}
		if !strings.Contains(out.String(), "WARN  upgrade available: kei 0.2.0 installed, 9.9.9 latest") {
			t.Fatalf("output:\n%s", out.String())
		}
	})
	t.Run("never prints the runtime token", func(t *testing.T) {
		var out bytes.Buffer
		p := fakeDoctorProbes(t, nil)
		p.runProxy = func(string, []string, ...string) ([]byte, error) {
			return nil, errors.New("failed with " + doctorTestToken)
		}
		runDoctor(p, &out)
		if strings.Contains(out.String(), doctorTestToken) {
			t.Fatalf("token leaked:\n%s", out.String())
		}
	})
}

func TestDoctorRejectsArguments(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runDoctorCommand([]string{"extra"}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
}

// --- HAI-1522: kei doctor compares the service's OpenCode config env with
// the invoking shell's.

const doctorTestDefaultConfigPath = "/home/test/.config/kei/config.yaml"

// doctorTestPlist builds a launchd definition with the given --config path
// and extra EnvironmentVariables pairs.
func doctorTestPlist(configPath, extraEnv string) []byte {
	return []byte(`<plist version="1.0">
<dict>
	<key>ProgramArguments</key>
	<array>
		<string>/opt/kei</string>
		<string>runtime</string>
		<string>heartbeat</string>
		<string>--config</string>
		<string>` + configPath + `</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key>
		<string>/usr/local/bin:/usr/bin:/bin</string>
` + extraEnv + `	</dict>
</dict>
</plist>`)
}

// doctorTestUnit builds a systemd user unit with the given --config path and
// extra Environment= lines.
func doctorTestUnit(configPath, extraEnv string) []byte {
	return []byte(`[Unit]
Description=Kei Runtime Service

[Service]
Type=simple
ExecStart=/opt/kei runtime heartbeat --config ` + configPath + `
` + extraEnv + `Restart=always
`)
}

// serviceConfigEnvProbes builds doctor probes for the service config env
// check: goos, the definition (nil = no service installed) and the shell env.
func serviceConfigEnvProbes(t *testing.T, goos string, definition []byte, env map[string]string) doctorProbes {
	t.Helper()
	p := fakeDoctorProbes(t, nil)
	p.goos = goos
	p.getenv = func(key string) string { return env[key] }
	files := map[string][]byte{}
	if definition != nil {
		files[serviceDefinitionPathFor(goos)] = definition
	}
	p.readFile = func(path string) ([]byte, error) {
		if b, ok := files[path]; ok {
			return b, nil
		}
		return nil, os.ErrNotExist
	}
	return p
}

func TestCheckServiceConfigEnv(t *testing.T) {
	plistEnvPair := func(key, value string) string {
		return "\t\t<key>" + key + "</key>\n\t\t<string>" + value + "</string>\n"
	}
	oldEnv := plistEnvPair("XDG_CONFIG_HOME", "/old-xdg") + plistEnvPair("OPENCODE_CONFIG", "/old-oc.json")
	newEnv := map[string]string{"XDG_CONFIG_HOME": "/new-xdg", "OPENCODE_CONFIG": "/new-oc.json"}

	tests := []struct {
		name       string
		goos       string
		definition []byte
		env        map[string]string
		wantOK     bool
		wantStatus string
		wantFix    string
		wantIn     []string
	}{
		{
			name:       "warns when the service records different values",
			goos:       "darwin",
			definition: doctorTestPlist(doctorTestDefaultConfigPath, oldEnv),
			env:        newEnv,
			wantOK:     true,
			wantStatus: doctorWarn,
			wantFix:    "kei runtime service install",
			wantIn:     []string{"XDG_CONFIG_HOME", "/old-xdg", "/new-xdg", "OPENCODE_CONFIG", "/old-oc.json", "/new-oc.json"},
		},
		{
			name:       "warns when the service does not record the shell value",
			goos:       "darwin",
			definition: doctorTestPlist(doctorTestDefaultConfigPath, ""),
			env:        map[string]string{"XDG_CONFIG_HOME": "/new-xdg"},
			wantOK:     true,
			wantStatus: doctorWarn,
			wantFix:    "kei runtime service install",
			wantIn:     []string{"XDG_CONFIG_HOME", "not recorded", "/new-xdg"},
		},
		{
			name:       "no warning when the shell sets neither variable",
			goos:       "darwin",
			definition: doctorTestPlist(doctorTestDefaultConfigPath, oldEnv),
			env:        map[string]string{},
			wantOK:     true,
			wantStatus: doctorPass,
		},
		{
			name:       "passes when values match",
			goos:       "darwin",
			definition: doctorTestPlist(doctorTestDefaultConfigPath, oldEnv),
			env:        map[string]string{"XDG_CONFIG_HOME": "/old-xdg", "OPENCODE_CONFIG": "/old-oc.json"},
			wantOK:     true,
			wantStatus: doctorPass,
		},
		{
			name:       "a relative shell value gets no warning",
			goos:       "darwin",
			definition: doctorTestPlist(doctorTestDefaultConfigPath, oldEnv),
			env:        map[string]string{"XDG_CONFIG_HOME": "relative/xdg"},
			wantOK:     true,
			wantStatus: doctorPass,
		},
		{
			name:       "skips when no service is installed",
			goos:       "darwin",
			definition: nil,
			env:        newEnv,
			wantOK:     false,
		},
		{
			name:       "fix includes --config for a custom config path",
			goos:       "darwin",
			definition: doctorTestPlist("/opt/custom/kei.yaml", oldEnv),
			env:        map[string]string{"XDG_CONFIG_HOME": "/new-xdg"},
			wantOK:     true,
			wantStatus: doctorWarn,
			wantFix:    "kei runtime service install --config /opt/custom/kei.yaml",
		},
		{
			name:       "falls back to the plain command when the definition has no --config",
			goos:       "darwin",
			definition: []byte("<plist><dict><key>EnvironmentVariables</key><dict><key>XDG_CONFIG_HOME</key><string>/old-xdg</string></dict></dict></plist>"),
			env:        map[string]string{"XDG_CONFIG_HOME": "/new-xdg"},
			wantOK:     true,
			wantStatus: doctorWarn,
			wantFix:    "kei runtime service install",
		},
		{
			name:       "parses a systemd unit",
			goos:       "linux",
			definition: doctorTestUnit(doctorTestDefaultConfigPath, "Environment=\"XDG_CONFIG_HOME=/old-xdg\"\n"),
			env:        map[string]string{"XDG_CONFIG_HOME": "/new-xdg"},
			wantOK:     true,
			wantStatus: doctorWarn,
			wantFix:    "kei runtime service install",
			wantIn:     []string{"XDG_CONFIG_HOME", "/old-xdg", "/new-xdg"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := serviceConfigEnvProbes(t, tt.goos, tt.definition, tt.env)
			r, ok := checkServiceConfigEnv(p)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if !tt.wantOK {
				return
			}
			if r.Status != tt.wantStatus {
				t.Fatalf("status = %s, want %s (detail: %s)", r.Status, tt.wantStatus, r.Detail)
			}
			for _, want := range tt.wantIn {
				if !strings.Contains(r.Detail, want) {
					t.Fatalf("detail missing %q: %s", want, r.Detail)
				}
			}
			if tt.wantStatus == doctorWarn && r.Fix != tt.wantFix {
				t.Fatalf("fix = %q, want %q", r.Fix, tt.wantFix)
			}
			if tt.wantStatus == doctorPass && r.Fix != "" {
				t.Fatalf("pass must not carry a fix, got %q", r.Fix)
			}
		})
	}
}

func TestRunDoctorServiceConfigEnv(t *testing.T) {
	t.Run("mismatch warns with the fix command", func(t *testing.T) {
		var out bytes.Buffer
		definition := doctorTestPlist(doctorTestDefaultConfigPath, "\t\t<key>XDG_CONFIG_HOME</key>\n\t\t<string>/old-xdg</string>\n")
		p := serviceConfigEnvProbes(t, "darwin", definition, map[string]string{"XDG_CONFIG_HOME": "/new-xdg"})
		code := runDoctor(p, &out)
		if code != 0 {
			t.Fatalf("a WARN must not fail doctor, exit %d:\n%s", code, out.String())
		}
		if !strings.Contains(out.String(), "WARN  service config env:") || !strings.Contains(out.String(), "fix: kei runtime service install") {
			t.Fatalf("output:\n%s", out.String())
		}
	})
	t.Run("no service prints nothing", func(t *testing.T) {
		var out bytes.Buffer
		p := serviceConfigEnvProbes(t, "darwin", nil, map[string]string{"XDG_CONFIG_HOME": "/new-xdg"})
		runDoctor(p, &out)
		if strings.Contains(out.String(), "service config env") {
			t.Fatalf("check must be skipped without a service:\n%s", out.String())
		}
	})
}
