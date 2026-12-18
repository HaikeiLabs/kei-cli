package app

import (
	"fmt"
	"io"
)

// runLogoutCommand removes the CLI token for the given Kei URL from the OS
// credential store. It is idempotent: logging out while not logged in is not
// an error.
// usageLogout is the kei help entry for kei logout.
var usageLogout = []usageEntry{
	{usage: "kei logout", summary: "log out and remove the stored CLI token"},
}

func runLogoutCommand(args []string, stdout, stderr io.Writer, store credentialStore) int {
	lc := newCommandFlags("", "logout", "Log out of Kei", stdout, stderr)
	rc, ok := parseLeaf(lc, args)
	if !ok {
		return rc
	}
	if lc.fs.NArg() != 0 {
		fmt.Fprintln(stderr, "logout accepts no positional arguments")
		return 2
	}
	baseURL, err := normalizedKeiWebURL(keiWebURL())
	if err != nil {
		fmt.Fprintf(stderr, "logout: %v\n", err)
		return 2
	}
	removed, err := store.Delete(baseURL)
	if err != nil {
		fmt.Fprintf(stderr, "logout failed: %v\n", err)
		return 1
	}
	host := keychainAccount(baseURL)
	if removed {
		fmt.Fprintf(stdout, "Logged out of Kei for %s.\n", host)
	} else {
		fmt.Fprintf(stdout, "Not logged in to %s.\n", host)
	}
	return 0
}
