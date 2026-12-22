package app

import (
	"bytes"
	"strings"
	"testing"
)

const (
	testPiSettings   = "/home/test/.pi/agent/settings.json"
	testPiGitPackage = "/home/test/.pi/agent/git/github.com/HaikeiLabs/kei-lime-pi/package.json"
)

func piPackageJSON(version string) []byte {
	return []byte(`{"name": "@haikeilabs/kei-lime-pi", "version": "` + version + `"}`)
}

func TestCheckPiExtension(t *testing.T) {
	gitSettings := []byte(`{"packages": ["npm:other", "git:github.com/HaikeiLabs/kei-lime-pi"]}`)
	tests := []struct {
		name   string
		env    map[string]string
		files  map[string][]byte
		skip   bool
		want   string
		detail string
		fix    string
	}{
		{name: "pi not installed", skip: true},
		{
			name:  "pi installed without the extension",
			files: map[string][]byte{testPiSettings: []byte(`{"packages": ["npm:@andrewjacop/pi-herdr"]}`)},
			skip:  true,
		},
		{
			name:  "unreadable settings",
			files: map[string][]byte{testPiSettings: []byte(`{not json`)},
			skip:  true,
		},
		{
			name:   "too old to report tool calls",
			files:  map[string][]byte{testPiSettings: gitSettings, testPiGitPackage: piPackageJSON("0.1.4")},
			want:   doctorWarn,
			detail: "kei-lime-pi 0.1.4 installed; 0.1.5 or newer is needed to report Pi tool calls",
			fix:    "pi update git:github.com/HaikeiLabs/kei-lime-pi",
		},
		{
			name:   "minimum version passes",
			files:  map[string][]byte{testPiSettings: gitSettings, testPiGitPackage: piPackageJSON("0.1.5")},
			want:   doctorPass,
			detail: "kei-lime-pi 0.1.5 installed",
		},
		{
			name:   "newer version passes",
			files:  map[string][]byte{testPiSettings: gitSettings, testPiGitPackage: piPackageJSON("0.2.0")},
			want:   doctorPass,
			detail: "kei-lime-pi 0.2.0 installed",
		},
		{
			name: "pinned git source with an object entry",
			files: map[string][]byte{
				testPiSettings:   []byte(`{"packages": [{"source": "git:github.com/HaikeiLabs/kei-lime-pi@pi-v0.1.4"}]}`),
				testPiGitPackage: piPackageJSON("0.1.4"),
			},
			want: doctorWarn,
			fix:  "pi update git:github.com/HaikeiLabs/kei-lime-pi",
		},
		{
			name: "https git source",
			files: map[string][]byte{
				testPiSettings:   []byte(`{"packages": ["https://github.com/HaikeiLabs/kei-lime-pi"]}`),
				testPiGitPackage: piPackageJSON("0.1.5"),
			},
			want: doctorPass,
		},
		{
			name:   "configured but not cloned",
			files:  map[string][]byte{testPiSettings: gitSettings},
			want:   doctorWarn,
			detail: "installed version unknown",
			fix:    "pi update git:github.com/HaikeiLabs/kei-lime-pi",
		},
		{
			name:   "version that is not a release",
			files:  map[string][]byte{testPiSettings: gitSettings, testPiGitPackage: piPackageJSON("main")},
			want:   doctorWarn,
			detail: "installed version unknown",
		},
		{
			name: "PI_CODING_AGENT_DIR moves the agent dir",
			env:  map[string]string{"PI_CODING_AGENT_DIR": "/opt/pi"},
			files: map[string][]byte{
				"/opt/pi/settings.json": gitSettings,
				"/opt/pi/git/github.com/HaikeiLabs/kei-lime-pi/package.json": piPackageJSON("0.1.4"),
			},
			want: doctorWarn,
		},
		{
			name: "local package from the release tarball",
			files: map[string][]byte{
				testPiSettings: []byte(`{"packages": ["/home/test/kei-lime-pi-0.1.4/package"]}`),
				"/home/test/kei-lime-pi-0.1.4/package/package.json": piPackageJSON("0.1.4"),
			},
			want:   doctorWarn,
			detail: "kei-lime-pi 0.1.4 installed",
			fix:    "pi install git:github.com/HaikeiLabs/kei-lime-pi",
		},
		{
			name: "local package of another extension",
			files: map[string][]byte{
				testPiSettings:                  []byte(`{"packages": ["/home/test/other"]}`),
				"/home/test/other/package.json": []byte(`{"name": "other", "version": "0.0.1"}`),
			},
			skip: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := fakeDoctorProbes(t, tt.files)
			p.getenv = func(key string) string { return tt.env[key] }
			r, ok := checkPiExtension(p)
			if tt.skip {
				if ok {
					t.Fatalf("want skipped, got %+v", r)
				}
				return
			}
			if !ok {
				t.Fatal("check skipped, want a result")
			}
			if r.Name != "pi extension" {
				t.Fatalf("name %q", r.Name)
			}
			if r.Status != tt.want {
				t.Fatalf("status %s, want %s (%+v)", r.Status, tt.want, r)
			}
			if !strings.Contains(r.Detail, tt.detail) {
				t.Fatalf("detail %q, want it to contain %q", r.Detail, tt.detail)
			}
			if !strings.Contains(r.Fix, tt.fix) {
				t.Fatalf("fix %q, want it to contain %q", r.Fix, tt.fix)
			}
		})
	}
}

func TestRunDoctorPiExtension(t *testing.T) {
	t.Run("old extension warns with the update command and exits 0", func(t *testing.T) {
		var out bytes.Buffer
		p := fakeDoctorProbes(t, map[string][]byte{
			testPiSettings:   []byte(`{"packages": ["git:github.com/HaikeiLabs/kei-lime-pi"]}`),
			testPiGitPackage: piPackageJSON("0.1.4"),
		})
		if code := runDoctor(p, &out); code != 0 {
			t.Fatalf("exit %d, output:\n%s", code, out.String())
		}
		for _, want := range []string{"WARN  pi extension: kei-lime-pi 0.1.4 installed", "fix: pi update git:github.com/HaikeiLabs/kei-lime-pi"} {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("output missing %q:\n%s", want, out.String())
			}
		}
	})
	t.Run("no pi prints no pi line", func(t *testing.T) {
		var out bytes.Buffer
		runDoctor(fakeDoctorProbes(t, nil), &out)
		if strings.Contains(out.String(), "pi extension") {
			t.Fatalf("pi line printed without Pi:\n%s", out.String())
		}
	})
}
