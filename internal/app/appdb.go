package app

import (
	"context"
	"log/slog"

	"github.com/Delogon/deskdb/internal/diskguard"
	"github.com/Delogon/deskdb/internal/pgconn"
)

// wireAppDatabases builds the app databases (PC04). It runs after wirePgConn
// and wireBackups.
func (a *App) wireAppDatabases(opts Options) error {
	var err error
	if a.AppDatabases, err = pgconn.NewAppDatabases(a.PgConn, a.Jobs, opts.Cfg.PGHBAFile); err != nil {
		return err
	}
	// PC05: they are part of every backup, and one is backed up before it is
	// dropped.
	a.engine.Apps = a.AppDatabases.Apps()
	a.Backups.Checker().Apps = a.AppDatabases.Apps()
	a.AppDatabases.SetBackups(a.Backups)
	a.AppDatabases.PortPublished = opts.Cfg.PostgresPort != 0
	a.AppDatabases.CAFile = opts.Cfg.PostgresCAFile
	return nil
}

// noteDisk hands the disk guard's findings to the app databases, which stop
// taking writes before DeskDB does.
func (a *App) noteDisk(ctx context.Context, st diskguard.Status) {
	if a.AppDatabases != nil && st.Enabled {
		a.AppDatabases.NoteDisk(ctx, st.ReadOnly || st.Level != diskguard.LevelOK.String())
	}
}

// startAppDatabases looks after the app databases once when the maintenance
// process starts; the schedule does it from then on.
func (a *App) startAppDatabases(ctx context.Context, log *slog.Logger) {
	if err := a.AppDatabases.Start(ctx); err != nil && ctx.Err() == nil {
		log.Warn("could not queue the check of the app databases", "err", err)
	}
}
