package main

// M7-D13: deskdb ingest, the batch ingest client (internal/cli/ingest.go).

import (
	"context"
	"io"
	"os"

	"github.com/Delogon/deskdb/internal/cli"
)

// ingestUsage is the usage line of the command.
const ingestUsage = "  deskdb ingest       " + cli.IngestSummary + ": deskdb ingest <base> <table> [file]\n"

func ingestCommand(ctx context.Context, rest []string, stdout, stderr io.Writer) error {
	if len(rest) > 0 && (rest[0] == "-h" || rest[0] == "--help") {
		_, _ = io.WriteString(stdout, cli.IngestHelp)
		return nil
	}
	code := cli.RunIngest(ctx, rest, cli.Env{
		Getenv: os.Getenv, Stdin: os.Stdin, Stdout: stdout, Stderr: stderr, Version: version,
	})
	if code != cli.ExitOK {
		clientExit(code)
	}
	return nil
}
