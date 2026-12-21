package main

import (
	"os"

	"github.com/HaikeiLabs/kei-cli/internal/app"
	"github.com/HaikeiLabs/kei-cli/internal/harness"
	"golang.org/x/term"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	home, err := os.UserHomeDir()
	if err == nil {
		_ = harness.RememberOpenCodeFolders(harness.Env{Home: home, Getenv: os.Getenv}, term.IsTerminal(int(os.Stdin.Fd())))
	}
	if len(os.Args) < 2 {
		os.Exit(app.Main(version, "help", nil, os.Stdout, os.Stderr, os.Stdin))
	}
	os.Exit(app.Main(version, os.Args[1], os.Args[2:], os.Stdout, os.Stderr, os.Stdin))
}
