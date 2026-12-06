package main

import (
	"context"
	"io"
	"os"

	"github.com/Delogon/deskdb/internal/cli"
)

// clientExit ends the process with the exit code of a client command: 1 for a
// refused request, 2 for a usage error. Tests replace it.
var clientExit = os.Exit

// clientCommand runs one command of the command-line client (internal/cli,
// docs/CLI.md): login, logout, whoami, bases, schema, query, export, import.
// The client reports its own errors and chooses its exit code.
func clientCommand(ctx context.Context, cmd string, rest []string, stdout, stderr io.Writer) error {
	code := cli.Run(ctx, append([]string{cmd}, rest...), cli.Env{
		Getenv: os.Getenv, Stdin: os.Stdin, Stdout: stdout, Stderr: stderr, Version: version,
	})
	if code != cli.ExitOK {
		clientExit(code)
	}
	return nil
}

// clientUsage is the usage lines of the client commands, for the usage text
// in main.go.
var clientUsage = cli.UsageLines()
