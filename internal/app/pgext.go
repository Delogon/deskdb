package app

// M7-D06: PostgreSQL extensions (internal/pgext, contracts section 8). The
// maintenance process (owner role) creates pgvector where the server has it;
// every process reads the state, cached, to know whether search by meaning
// can be offered.

import (
	"context"
	"time"

	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/pgext"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

// wirePgExt builds the service, registers the job kind that creates the
// extension and the table health source.
func (a *App) wirePgExt(opts Options) error {
	pgext.DefineSettings(a.Settings)
	a.PgExt = pgext.New(pgext.Options{
		DB:         opts.Pool,
		Mode:       pgext.ModeFrom(a.Settings),
		MinVersion: devVectorMinVersion(),
		Log:        a.log.With("module", "pgext"),
	})
	kind := jobs.Register(a.Jobs, pgext.KindEnsure, jobs.KindOptions{MaxAttempts: 1, Timeout: 2 * time.Minute, MaxConcurrent: 1},
		func(ctx context.Context, _ jobs.Job[struct{}]) error {
			out, err := a.PgExt.Ensure(ctx)
			if err == nil && out.Action != "none" {
				a.log.Info("extensions checked", "action", out.Action, "reason", out.Reason)
			}
			return err
		})
	a.pgextEnqueue = func(ctx context.Context) error {
		_, err := kind.Enqueue(ctx, opts.Pool, struct{}{})
		return err
	}
	if err := kind.Every("pgext-ensure", pgext.EnsureSchedule, struct{}{}); err != nil {
		return err
	}
	tablehealth.Register(pgext.HealthSource{Svc: a.PgExt, DB: opts.Pool})
	return nil
}

// startPgExt reads the state now and hourly, and asks the maintenance process
// to look at the extension once at every start.
func (a *App) startPgExt(ctx context.Context) {
	a.PgExt.Start(ctx)
	if a.pgextEnqueue == nil {
		return
	}
	if err := a.pgextEnqueue(ctx); err != nil && ctx.Err() == nil {
		a.log.Warn("could not queue the extension check", "err", err)
	}
}

func (a *App) registerPgExt(s *httpx.Server) { (&pgext.Admin{Svc: a.PgExt}).Register(s) }
