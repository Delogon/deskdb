// Command deskdb-cli is the command-line client of DeskDB without the server
// and the web app, for laptops (docs/CLI.md). It holds the same commands as
// the client commands of the deskdb binary and imports nothing of the server.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/Delogon/deskdb/internal/cli"
)

// version is replaced at release time with -ldflags "-X main.version=...".
var version = "0.0.0-dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := cli.Main(ctx, os.Args[1:], version)
	stop()
	os.Exit(code)
}
