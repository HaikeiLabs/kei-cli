package app

import (
	"io"

	"github.com/HaikeiLabs/kei-cli/internal/docs"
)

// usageDocs holds the kei help entries for the kei docs subcommands in this
// file.
var usageDocs = []usageEntry{
	{usage: "kei docs [--base-url URL]", summary: "list docs pages"},
	{usage: "kei docs <slug>", summary: "print a docs page"},
}

func runDocsCommand(args []string, stdout, stderr io.Writer, defaultBaseURL string) int {
	return docs.Run(args, stdout, stderr, defaultBaseURL)
}
