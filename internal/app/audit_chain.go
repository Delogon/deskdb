package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/auditchain"
	"github.com/Delogon/deskdb/internal/auditlog"
)

// M5-S13: the audit chain. It needs the alerts store (the daily anchor goes to
// the channels) and the job queue, so it is wired after both.

func init() {
	alerts.Define(alerts.Def{
		Key: auditchain.KeyAnchor, Path: "/admin/scorecard",
		EN: alerts.Text{
			Title: "Audit log anchor",
			Body:  "The audit log has {rows} stored events. Its chain head at {at} is position {seq}, hash {head}.\nKeep this line: if the log is ever tampered with, `deskdb audit verify` compares the log against it.",
		},
		DE: alerts.Text{
			Title: "Anker des Audit-Protokolls",
			Body:  "Das Audit-Protokoll enthält {rows} gespeicherte Ereignisse. Sein Kettenkopf um {at} ist Position {seq}, Hash {head}.\nBewahren Sie diese Zeile auf: Wurde das Protokoll manipuliert, vergleicht `deskdb audit verify` es damit.",
		},
	})
}

func (a *App) wireAuditChain(opts Options, keep time.Duration, log *slog.Logger) error {
	a.AuditChain = auditchain.New(auditchain.Options{
		Pool: opts.Pool, OwnerURL: opts.Cfg.OwnerDatabaseURL, Retention: keep, RetentionKnown: true, Notices: a.Alerts, Log: log,
	})
	a.AuditLog.SetChain(a.AuditChain)
	a.AuditChainAdmin = admin.NewAuditChain(a.AuditChain)
	if err := a.AuditChain.RegisterJobs(context.Background(), a.Jobs); err != nil {
		return err
	}
	return auditlog.RegisterRetention(a.Jobs, a.AuditChain, opts.Log, keep)
}
