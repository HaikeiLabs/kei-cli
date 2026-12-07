//go:build !windows

package app

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

// TestMainProcess is not a test: the tests below start it as the kei process
// that has the terminal.
func TestMainProcess(t *testing.T) {
	if os.Getenv("KEI_TEST_PROCESS") == "" {
		t.Skip("only for the terminal tests")
	}
	store := &memoryCredentialStore{server: os.Getenv("KEI_WEB_URL"), token: testCLIToken}
	var code int
	if args := strings.Fields(os.Getenv("KEI_TEST_PROCESS")); args[0] == "connect" {
		code = runConnectCommand(args[1:], os.Stdout, os.Stderr, os.Stdin, http.DefaultClient, store, connectStepsWithQuestion(new([]string)))
	} else {
		code = runBotCommand(args, os.Stdout, os.Stderr, os.Stdin, http.DefaultClient, store)
	}
	os.Exit(code)
}

func keiProcess(t *testing.T, command string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestMainProcess$")
	cmd.Env = append(os.Environ(), "KEI_TEST_PROCESS="+command)
	return cmd
}

// A person at a real terminal: only a typed yes turns it on.
func TestOwnerConnectionsAtATerminal(t *testing.T) {
	const ask = "Allow this? [y/N] "
	type key struct{ after, send string }
	for name, tc := range map[string]struct {
		command string
		keys    []key
		on      bool
		killed  bool
	}{
		"enable, y":         {"connections enable", []key{{ask, "y\n"}}, true, false},
		"enable, Enter":     {"connections enable", []key{{ask, "\n"}}, false, false},
		"enable, n":         {"connections enable", []key{{ask, "n\n"}}, false, false},
		"enable, Ctrl-D":    {"connections enable", []key{{ask, "\x04"}}, false, false},
		"enable, Ctrl-C":    {"connections enable", []key{{ask, "\x03"}}, false, true},
		"enable, y, Ctrl-C": {"connections enable", []key{{ask, "y\x03"}}, false, true},
		"connect, y":        {"connect codex", []key{{"Continue? [y/N] ", "y\n"}, {ask, "y\n"}}, true, false},
		"connect, Enter":    {"connect codex", []key{{"Continue? [y/N] ", "y\n"}, {ask, "\n"}}, false, false},
		"connect, Ctrl-C":   {"connect codex", []key{{"Continue? [y/N] ", "y\n"}, {ask, "\x03"}}, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeBots(t)
			if !strings.HasPrefix(tc.command, "connect ") {
				f.setUpMachine(t)
			}
			cmd := keiProcess(t, tc.command)
			tty, err := pty.Start(cmd)
			if err != nil {
				t.Fatal(err)
			}
			defer tty.Close()
			stop := time.AfterFunc(30*time.Second, func() { _ = cmd.Process.Kill() })
			defer stop.Stop()
			var screen bytes.Buffer
			buf := make([]byte, 1024)
			for _, k := range tc.keys {
				for seen := screen.Len(); !strings.Contains(screen.String()[seen:], k.after); {
					n, err := tty.Read(buf)
					screen.Write(buf[:n])
					if err != nil {
						t.Fatalf("no %q on the screen: %v\n%s", k.after, err, screen.String())
					}
				}
				if _, err := io.WriteString(tty, k.send); err != nil {
					t.Fatal(err)
				}
			}
			_, _ = io.Copy(&screen, tty) // ends with an error on Linux when the process exits
			err = cmd.Wait()
			var exit *exec.ExitError
			killed := errors.As(err, &exit) && exit.Sys().(syscall.WaitStatus).Signal() == syscall.SIGINT
			if killed != tc.killed {
				t.Errorf("stopped by Ctrl-C = %v, want %v (%v)", killed, tc.killed, err)
			}
			if f.on != tc.on || (len(f.writes) > 0) != tc.on {
				t.Errorf("on = %v, writes = %v, want on = %v\n%s", f.on, f.writes, tc.on, screen.String())
			}
		})
	}
}

// No terminal: a piped y changes nothing, with and without --yes.
func TestOwnerConnectionsWithAPipe(t *testing.T) {
	for command, wantCode := range map[string]int{"connections enable": 2, "connect codex --yes": 0} {
		t.Run(command, func(t *testing.T) {
			f := newFakeBots(t)
			if command == "connections enable" {
				f.setUpMachine(t)
			}
			cmd := keiProcess(t, command)
			cmd.Stdin = strings.NewReader("y\ny\ny\n")
			out, _ := cmd.CombinedOutput()
			if code := cmd.ProcessState.ExitCode(); code != wantCode || f.on || len(f.writes) != 0 {
				t.Errorf("code = %d, want %d; on = %v, writes = %v\n%s", code, wantCode, f.on, f.writes, out)
			}
		})
	}
}
