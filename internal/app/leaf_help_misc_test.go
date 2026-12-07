package app

import (
	"testing"
)

// TestLeafHelpMiscCommands drives Main for every migrated leaf command in
// STEP 1 files (runtime.go, service.go, upgrade.go, status.go, setup.go,
// logout.go) and verifies standardised help, unknown-flag error, and
// missing-required-flag behaviour.
//
// Skip (c) — missing-required-flag — for any command that would hit the
// network first. None of the STEP-1 commands has a required flag.
func TestLeafHelpMiscCommands(t *testing.T) {
	// These run the real commands: keep them away from this machine's own setup
	// and login, and from the network.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("KEI_WEB_URL", "http://127.0.0.1:1")
	tests := []leafCase{
		// ---- runtime bootstrap ----
		{
			command:  "runtime",
			args:     []string{"bootstrap", "-h"},
			wantCode: 0,
			wantOut:  "Usage: kei runtime bootstrap [flags]",
			wantErr:  "",
		},
		{
			command:  "runtime",
			args:     []string{"bootstrap", "--definitely-unknown"},
			wantCode: 2,
			wantOut:  "",
			wantErr:  "Usage: kei runtime bootstrap [flags]",
		},
		// (c) skipped: bootstrap has no required flags; would exec kei-proxy.

		// ---- runtime heartbeat ----
		{
			command:  "runtime",
			args:     []string{"heartbeat", "-h"},
			wantCode: 0,
			wantOut:  "Usage: kei runtime heartbeat [flags]",
			wantErr:  "",
		},
		{
			command:  "runtime",
			args:     []string{"heartbeat", "--definitely-unknown"},
			wantCode: 2,
			wantOut:  "",
			wantErr:  "Usage: kei runtime heartbeat [flags]",
		},
		// (c) skipped: heartbeat has no required flags; would exec kei-proxy.

		// ---- runtime service install ----
		{
			command:  "runtime",
			args:     []string{"service", "install", "-h"},
			wantCode: 0,
			wantOut:  "Usage: kei runtime service install [flags]",
			wantErr:  "",
		},
		{
			command:  "runtime",
			args:     []string{"service", "install", "--definitely-unknown"},
			wantCode: 2,
			wantOut:  "",
			wantErr:  "Usage: kei runtime service install [flags]",
		},
		// (c) skipped: service install has no required flags; would hit
		// filesystem (config read, service file write).

		// ---- runtime service uninstall ----
		{
			command:  "runtime",
			args:     []string{"service", "uninstall", "-h"},
			wantCode: 0,
			wantOut:  "Usage: kei runtime service uninstall [flags]",
			wantErr:  "",
		},
		{
			command:  "runtime",
			args:     []string{"service", "uninstall", "--definitely-unknown"},
			wantCode: 2,
			wantOut:  "",
			wantErr:  "Usage: kei runtime service uninstall [flags]",
		},
		// (c) skipped: service uninstall has no required flags; would unload
		// launchd/systemd.

		// ---- runtime service status ----
		{
			command:  "runtime",
			args:     []string{"service", "status", "-h"},
			wantCode: 0,
			wantOut:  "Usage: kei runtime service status [flags]",
			wantErr:  "",
		},
		{
			command:  "runtime",
			args:     []string{"service", "status", "--definitely-unknown"},
			wantCode: 2,
			wantOut:  "",
			wantErr:  "Usage: kei runtime service status [flags]",
		},
		// (c) skipped: service status has no required flags; would query
		// launchd/systemctl.

		// ---- upgrade ----
		{
			command:  "upgrade",
			args:     []string{"-h"},
			wantCode: 0,
			wantOut:  "Usage: kei upgrade [flags]",
			wantErr:  "",
		},
		{
			command:  "upgrade",
			args:     []string{"--definitely-unknown"},
			wantCode: 2,
			wantOut:  "",
			wantErr:  "Usage: kei upgrade [flags]",
		},
		// (c) skipped: upgrade has no required flags; would fetch release
		// metadata from S3.

		// ---- bot status ----
		{
			command:  "bot",
			args:     []string{"status", "-h"},
			wantCode: 0,
			wantOut:  "Usage: kei bot status [NAME] [flags]",
			wantErr:  "",
		},
		{
			command:  "bot",
			args:     []string{"status", "--definitely-unknown"},
			wantCode: 2,
			wantOut:  "",
			wantErr:  "Usage: kei bot status [NAME] [flags]",
		},
		// (c) skipped: without NAME or --installation, bot status asks Kei about
		// the bot on this machine. TestBotStatusSelectsTheBot covers it with a
		// temporary home and a fake server.
		{
			command:  "bot",
			args:     []string{"status", "--installation", ""},
			wantCode: 2,
			wantOut:  "",
			wantErr:  "--installation must be a UUID",
		},

		// ---- setup ----
		{
			command:  "setup",
			args:     []string{"-h"},
			wantCode: 0,
			wantOut:  "Usage: kei setup [flags]",
			wantErr:  "",
		},
		{
			command:  "setup",
			args:     []string{"--definitely-unknown"},
			wantCode: 2,
			wantOut:  "",
			wantErr:  "Usage: kei setup [flags]",
		},
		// (c) skipped: setup has no required flags; would prompt interactively
		// and call the Kei API to verify the token.

		// ---- logout ----
		{
			command:  "logout",
			args:     []string{"-h"},
			wantCode: 0,
			wantOut:  "Usage: kei logout [flags]",
			wantErr:  "",
		},
		{
			command:  "logout",
			args:     []string{"--definitely-unknown"},
			wantCode: 2,
			wantOut:  "",
			wantErr:  "Usage: kei logout [flags]",
		},
		// (c) skipped: logout has no required flags.
	}

	runLeafCases(t, tests)
}
