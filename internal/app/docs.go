package app

import (
	"io"

	"github.com/HaikeiLabs/kei-cli/internal/docs"
)

// usageDocs holds the kei help entries for the kei docs subcommands in this
// file.
var usageDocs = []usageEntry{
	registerUsage(usageAreaOther, 140, "kei docs [--base-url URL]", "list docs pages"),
	registerUsage(usageAreaOther, 150, "kei docs <slug>", "print a docs page"),
}

func runDocsCommand(args []string, stdout, stderr io.Writer, defaultBaseURL string) int {
	return docs.Run(args, stdout, stderr, defaultBaseURL)
}
