// Package cli is the command-line client of DeskDB: a thin client for the
// REST API on net/http. It uses the wire types of internal/api and imports
// nothing from the server's service packages, so the client-only binary
// (cmd/deskdb-cli) stays small (docs/CLI.md).
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// Exit codes of every command.
const (
	ExitOK      = 0 // success
	ExitRefused = 1 // the server refused the request, or it could not be made
	ExitUsage   = 2 // the command line is wrong
)

// Env is everything a command takes from its surroundings, so tests can run
// the commands without a terminal or a real home directory.
type Env struct {
	Getenv func(string) string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// ConfigDir holds the saved profile; empty means the user's configuration
	// directory.
	ConfigDir string
	// Version is sent as User-Agent: deskdb-cli/<version>.
	Version string
	// ReadSecret reads one line without echoing it. The default asks the
	// terminal and falls back to reading a line of Stdin when there is none.
	ReadSecret func(prompt string) (string, error)
}

// usageError is a wrong command line: exit code 2.
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error {
	return &usageError{msg: fmt.Sprintf(format, args...)}
}

// Commands lists the command names this package runs, for the binary that
// embeds them.
var Commands = []string{"login", "logout", "whoami", "bases", "schema", "query", "export", "import", "health", "ingest"}

// Main runs one command of the real process: the arguments after the program
// name, with the real environment and terminal. It returns the exit code.
func Main(ctx context.Context, args []string, version string) int {
	env := Env{
		Getenv: os.Getenv, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Version: version,
	}
	return Run(ctx, args, env)
}

// Run runs one command and returns the exit code: 0, 1 for a refused request
// (the server's problem text goes to standard error) and 2 for a usage error.
func Run(ctx context.Context, args []string, env Env) int {
	env = env.withDefaults()
	if len(args) == 0 {
		_, _ = fmt.Fprint(env.Stderr, TopLevelHelp())
		return ExitUsage
	}
	cmd, rest := args[0], args[1:]
	var err error
	switch cmd {
	case "help", "--help", "-h":
		return runHelp(rest, env)
	case "login":
		err = cmdLogin(ctx, rest, env)
	case "logout":
		err = cmdLogout(rest, env)
	case "whoami":
		err = cmdWhoami(ctx, rest, env)
	case "bases":
		err = cmdBases(ctx, rest, env)
	case "schema":
		err = cmdSchema(ctx, rest, env)
	case "pages": // M8-P15
		err = cmdPages(ctx, rest, env)
	case "query":
		err = cmdQuery(ctx, rest, env)
	case "export":
		err = cmdExport(ctx, rest, env)
	case "import":
		err = cmdImport(ctx, rest, env)
	case "health": // M7-D18
		err = cmdHealth(ctx, rest, env)
	case "ingest": // M7-D13
		err = cmdIngest(ctx, rest, env)
	case "mcp": // M6-A12: the local bridge, internal/cli/bridge.go
		err = cmdMCP(ctx, rest, env)
	case "version", "--version", "-v":
		_, _ = fmt.Fprintln(env.Stdout, "deskdb-cli", env.Version)
		return ExitOK
	default:
		_, _ = fmt.Fprintf(env.Stderr, "unknown command %q\n\n%s", cmd, TopLevelHelp())
		return ExitUsage
	}
	return finish(cmd, err, env)
}

func finish(cmd string, err error, env Env) int {
	var ue *usageError
	switch {
	case err == nil:
		return ExitOK
	case errors.Is(err, flag.ErrHelp):
		return ExitOK
	case errors.As(err, &ue):
		_, _ = fmt.Fprintf(env.Stderr, "deskdb %s: %s\nRun \"deskdb help %s\" for the usage.\n", cmd, ue.msg, cmd)
		return ExitUsage
	default:
		_, _ = fmt.Fprintf(env.Stderr, "deskdb %s: %s\n", cmd, err)
		return ExitRefused
	}
}

func (e Env) withDefaults() Env {
	if e.Getenv == nil {
		e.Getenv = func(string) string { return "" }
	}
	if e.Stdin == nil {
		e.Stdin = strings.NewReader("")
	}
	if e.Stdout == nil {
		e.Stdout = io.Discard
	}
	if e.Stderr == nil {
		e.Stderr = io.Discard
	}
	if e.Version == "" {
		e.Version = "dev"
	}
	if e.ReadSecret == nil {
		e.ReadSecret = e.defaultReadSecret
	}
	return e
}

// defaultReadSecret reads a line from the terminal without echo, or from a
// piped standard input.
func (e Env) defaultReadSecret(prompt string) (string, error) {
	if f, ok := e.Stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		_, _ = fmt.Fprint(e.Stderr, prompt)
		b, err := term.ReadPassword(int(f.Fd()))
		_, _ = fmt.Fprintln(e.Stderr)
		return strings.TrimSpace(string(b)), err
	}
	return readLine(e.Stdin)
}

// readLine reads one line byte by byte, so that later reads of the same
// reader lose nothing.
func readLine(r io.Reader) (string, error) {
	var sb strings.Builder
	buf := make([]byte, 1)
	for {
		n, err := r.Read(buf)
		if n == 1 {
			if buf[0] == '\n' {
				break
			}
			sb.WriteByte(buf[0])
		}
		if err != nil {
			if errors.Is(err, io.EOF) && sb.Len() > 0 {
				break
			}
			if errors.Is(err, io.EOF) {
				return "", errors.New("no input")
			}
			return "", err
		}
	}
	return strings.TrimSpace(sb.String()), nil
}

// parseFlags parses flags that may come before, between or after the
// positional arguments. A flag error is a usage error.
func parseFlags(fs *flag.FlagSet, args []string, env Env) ([]string, error) {
	fs.SetOutput(env.Stderr)
	fs.Usage = func() {}
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				_, _ = fmt.Fprint(env.Stdout, helpText(fs.Name()))
				return nil, flag.ErrHelp
			}
			return nil, &usageError{msg: strings.TrimPrefix(err.Error(), "flag provided but not defined: ")}
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return pos, nil
		}
		if rest[0] == "--" { // everything after is positional
			return append(pos, rest[1:]...), nil
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

// newFlags makes a flag set that reports errors itself.
func newFlags(name string) *flag.FlagSet {
	return flag.NewFlagSet(name, flag.ContinueOnError)
}
