package app

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuntimeHeartbeatLogFile(t *testing.T) {
	const label = "com.haikeilabs.kei-runtime"
	home := filepath.Join(t.TempDir(), "a home & more")
	rotated := filepath.Join(home, "Library", "Logs", "kei-proxy", "runtime.log")
	empty, own := "", "/tmp/own.log"
	tests := []struct {
		name    string
		service string  // XPC_SERVICE_NAME, set by launchd
		logFile *string // KEI_LOG_FILE; nil is unset
		want    []string
	}{
		{name: "the launchd service gets the rotated log", service: label, want: []string{rotated}},
		{name: "a terminal keeps its output", service: "0"},
		{name: "another launchd job keeps its output", service: "com.example.other"},
		{name: "no launchd", service: ""},
		{name: "the user's own path stays", service: label, logFile: &own, want: []string{own}},
		{name: "the user can turn it off", service: label, logFile: &empty, want: []string{""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("XPC_SERVICE_NAME", tt.service)
			t.Setenv("KEI_LOG_FILE", "") // restores the value after the test
			if tt.logFile == nil {
				os.Unsetenv("KEI_LOG_FILE")
			} else {
				os.Setenv("KEI_LOG_FILE", *tt.logFile)
			}
			oldHome := userHomeDirFn
			userHomeDirFn = func() (string, error) { return home, nil }
			defer func() { userHomeDirFn = oldHome }()

			var started *exec.Cmd
			oldRun := runCommand
			runCommand = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
				started = exec.CommandContext(ctx, "true")
				return started
			}
			defer func() { runCommand = oldRun }()

			config := writeTestConfig(t, t.TempDir())
			var stdout, stderr bytes.Buffer
			if code := runRuntimeHeartbeatCommand([]string{"--config", config}, &stdout, &stderr); code != 0 {
				t.Fatalf("exit %d: %s", code, stderr.String())
			}
			var got []string
			for _, kv := range started.Env {
				if v, ok := strings.CutPrefix(kv, "KEI_LOG_FILE="); ok {
					got = append(got, v)
				}
			}
			if strings.Join(got, "|") != strings.Join(tt.want, "|") || len(got) != len(tt.want) {
				t.Fatalf("KEI_LOG_FILE = %q, want %q", got, tt.want)
			}
		})
	}
}

// kei-proxy refuses a log file that its stderr already goes to.
func TestRuntimeLogIsNotTheLaunchdLog(t *testing.T) {
	if runtimeLogPath("/home/test") == launchdLogPath("/home/test") {
		t.Fatal("kei-proxy's log and launchd's log are the same file")
	}
}
