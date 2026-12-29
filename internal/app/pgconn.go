package app

import (
	"context"
	"log/slog"

	"github.com/Delogon/deskdb/internal/pgconn"
)

// wirePgConn builds the PostgreSQL logins (internal/pgconn). Both processes
// build the same service: the server uses its Logins, `deskdb maintain` runs
// its jobs. The modules that provide logins register their provisioner on
// a.PgConn when they are wired, after this.
func (a *App) wirePgConn(opts Options, log *slog.Logger) error {
	var err error
	a.PgConn, err = pgconn.New(pgconn.Options{
		Pool: opts.Pool, Queue: a.Jobs, Settings: a.Settings, Alerts: a.Alerts, Profile: opts.Cfg.Profile, Log: log,
	})
	return err
}

// startPgConn checks the logins once when the maintenance process starts; the
// schedule does it from then on.
func (a *App) startPgConn(ctx context.Context) {
	if err := a.PgConn.StartCheck(ctx); err != nil && ctx.Err() == nil {
		a.log.Warn("could not queue the check of the PostgreSQL logins", "err", err)
	}
}
