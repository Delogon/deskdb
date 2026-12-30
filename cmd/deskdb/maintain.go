package main

// M5 review S1: `deskdb maintain`, the process that holds the database owner
// role's URL. It runs the jobs that need it (internal/app/maintain.go) and
// nothing else: no listener, no realtime, no mail of its own. `deskdb serve`
// connects as the runtime role and refuses the owner URL.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/Delogon/deskdb/internal/app"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/secrets"
)

// errOwnerURLInServe is why serve does not start with the owner URL.
var errOwnerURLInServe = errors.New("DESKDB_OWNER_DATABASE_URL is set for `deskdb serve`. The server must not hold the owner role's credentials: " +
	"whoever takes over the server process could read them. Remove the variable from the server's environment and give it to `deskdb maintain`, " +
	"which runs the jobs that need it (docs/UPGRADING.md, \"The maintenance process\")")

// maintainPoolSize is the owner pool of `deskdb maintain`: five job workers,
// the queue's own polling, the server lock's connection, and up to three more
// connections of a job on a PostgreSQL login or an app database, whose first
// ones hold locks. Connections are opened when they are needed.
const maintainPoolSize = 16

// maintainEnviron gives `deskdb maintain` the owner URL as its own database
// connection: DESKDB_DATABASE_URL becomes the owner's, so that the app treats
// the owner pool as its own, and DESKDB_OWNER_DATABASE_URL is kept so that
// the configuration knows a split exists. The runtime role's URL, which it
// needs too, is returned apart: the restore drill restores archives as that
// role (M5 review S1). Without either URL it fails.
func maintainEnviron(environ []string) (env []string, runtime string, err error) {
	var owner string
	out := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, "DESKDB_OWNER_DATABASE_URL="); ok {
			owner = strings.TrimSpace(v)
		}
		if v, ok := strings.CutPrefix(kv, "DESKDB_DATABASE_URL="); ok {
			runtime = strings.TrimSpace(v)
			continue
		}
		out = append(out, kv)
	}
	if owner == "" {
		return nil, "", errors.New("`deskdb maintain` needs DESKDB_OWNER_DATABASE_URL, the connection of the owner role deskdb_owner (docs/OPERATIONS.md, \"The maintenance process\")")
	}
	if runtime == "" {
		return nil, "", errors.New("`deskdb maintain` needs DESKDB_DATABASE_URL too, the runtime role deskdb_app: the restore drill restores archives as that role, never as the owner (docs/OPERATIONS.md, \"The maintenance process\")")
	}
	return append(out, "DESKDB_DATABASE_URL="+owner), runtime, nil
}

func maintain(ctx context.Context, environ []string, stderr io.Writer) error {
	environ, runtime, err := maintainEnviron(environ)
	if err != nil {
		return err
	}
	cfg, _, err := load(environ) // makes the process non-dumpable
	if err != nil {
		return err
	}
	log, levels, err := kernel.NewControlledLogger(cfg.LogFormat, cfg.LogLevel)
	if err != nil {
		return err
	}
	log = log.With("process", "maintain")
	slog.SetDefault(log)
	// Everything runs on the owner pool; nothing opens a second owner connection.
	cfg.OwnerDatabaseURL = ""

	pool, err := db.Open(ctx, cfg.DatabaseURL, maintainPoolSize)
	if err != nil {
		return err
	}
	defer pool.Close()
	// `deskdb restore` refuses while a server, or this process, runs.
	releaseLock, err := backup.HoldServerLock(ctx, pool)
	if err != nil {
		return err
	}
	defer releaseLock()

	if err := ensureMigrated(ctx, cfg, log, pool, stderr); err != nil {
		return err
	}
	role, err := db.InspectRole(ctx, pool)
	if err != nil {
		return err
	}
	if !role.OwnsSchema && !role.Superuser {
		return fmt.Errorf("DESKDB_OWNER_DATABASE_URL connects as %s, which does not own DeskDB's schema: give `deskdb maintain` the owner role deskdb_owner", role.User)
	}
	// The secret key is the server's: it makes it on its first start. This
	// process only reads it, and exits until it exists so that the restart
	// policy tries again.
	keyring, err := secrets.LoadDefault(cfg.SecretKey, cfg.SecretKeyFile, cfg.DataDir)
	if err != nil {
		return fmt.Errorf("configuration:\n  %w", err)
	}
	if keyring == nil {
		return fmt.Errorf("no secret key yet: `deskdb serve` creates %s on its first start (or set DESKDB_SECRET_KEY as for the server); start `deskdb maintain` again after that",
			secrets.DefaultKeyPath(cfg.DataDir))
	}
	if err := secrets.Verify(ctx, pool, keyring); err != nil {
		return err
	}

	a, err := app.New(app.Options{Cfg: cfg, Log: log, Pool: pool, Secrets: keyring, Version: version, Levels: levels, Process: app.ProcessMaintain,
		RuntimeDatabaseURL: runtime})
	if err != nil {
		return err
	}
	defer a.Close()

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := a.StartMaintenance(ctx); err != nil {
		return err
	}
	log.Info("maintenance process running", "role", role.User, "version", version, "kinds", strings.Join(app.MaintenanceKinds(), ","))
	<-ctx.Done()
	stop()
	log.Info("shutting down")
	// The deferred Close lets running jobs finish for a few seconds and
	// hands the rest back to the queue.
	return nil
}
