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

// wireReadConnections builds the read connections to a base: the provisioner
// of their views, and the hooks that take the views out of the way of a
// change of the tables.
func (a *App) wireReadConnections() error {
	var err error
	if a.PgReads, err = pgconn.NewReads(a.PgConn, a.Jobs, a.Tables); err != nil {
		return err
	}
	a.PgReads.CAFile = a.cfg.PostgresCAFile
	a.Tables.OnStorageChange(a.PgReads.BeforeStorageChange)
	a.Tables.OnTableBusy(a.PgReads.EndReaders)
	a.Bases.OnPurge(a.PgReads.BeforeStorageChange)
	a.engine.OnReplace = a.PgReads.BeforeStorageChange
	return nil
}

// watchNotifyQueue keeps the logins from filling PostgreSQL's queue for
// NOTIFY, in the process that manages them.
func (a *App) watchNotifyQueue(ctx context.Context) {
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		a.PgConn.NewQueueWatch().Run(ctx)
	}()
}

// startPgConn checks the logins once when the maintenance process starts; the
// schedule does it from then on.
func (a *App) startPgConn(ctx context.Context) {
	if err := a.PgConn.StartCheck(ctx); err != nil && ctx.Err() == nil {
		a.log.Warn("could not queue the check of the PostgreSQL logins", "err", err)
	}
}
