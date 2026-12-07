package app

import (
	"context"
	"log/slog"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/auditchain"
)

// wireAuditChain builds the tamper-evident audit log (chain, anchors,
// backfill, retention). It needs the alerts store (the daily anchor goes to
// the channels) and the job queue, so it is wired after both.
func (a *App) wireAuditChain(opts Options, log *slog.Logger) error {
	keep, err := auditRetention(context.Background(), opts)
	if err != nil {
		return err
	}
	a.AuditChain = auditchain.New(auditchain.Options{
		Pool: opts.Pool, OwnerURL: opts.Cfg.OwnerDatabaseURL, Retention: keep, RetentionKnown: true, Notices: a.Alerts, Log: log,
	})
	a.AuditLog.SetChain(a.AuditChain)
	a.AuditChainAdmin = admin.NewAuditChain(a.AuditChain)
	return a.AuditChain.RegisterJobs(context.Background(), a.Jobs)
}
