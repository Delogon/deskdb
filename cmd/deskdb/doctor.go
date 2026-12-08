package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/app"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/mcp"
	"github.com/Delogon/deskdb/internal/pitr" // M5-S12
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/settings"
)

// doctor prints the setup scorecard of the admin panel (#88) and fails when a
// check is failing. It reads the database and the environment of this
// process; it makes no network call, and "requests really arrive over HTTPS"
// is skipped because only the running server sees requests.
func doctor(ctx context.Context, environ []string, stdout io.Writer) error {
	cfg, _, err := load(environ)
	if err != nil {
		return err
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL, 2)
	if err != nil {
		_, _ = fmt.Fprintf(stdout, "[FAIL] Database: %v\n", err)
		return errors.New("1 check failing")
	}
	defer pool.Close()

	// The same settings and environment locks as the server, so that the
	// answers match what the admin panel shows.
	locks := settings.LocksFromConfig(cfg)
	maps.Copy(locks, admin.EmailLocks(cfg))
	backupLocks, err := destinations.Locks(cfg.Backup)
	if err != nil {
		return err
	}
	maps.Copy(locks, backupLocks)
	store := settings.New(pool, locks)
	settings.DefineInstance(store)
	admin.DefineEmail(store)
	admin.DefineScorecard(store)
	destinations.DefineSettings(store)
	pitr.DefineSettings(store) // M5-S12
	mcp.DefineSettings(store, cfg.Profile)

	rows := app.NewScorecard().Evaluate(ctx, &scorecard.CheckEnv{Pool: pool, Cfg: cfg, Settings: store, Version: version})
	_, _ = fmt.Fprint(stdout, scorecard.Text(rows))
	if n := scorecard.Summarize(rows).Failing; n > 0 {
		return fmt.Errorf("%d checks failing", n)
	}
	return nil
}
