package app

import (
	"context"
	"log/slog"

	"github.com/Delogon/deskdb/internal/attachments"
	"github.com/Delogon/deskdb/internal/auditlog"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/bases"
	"github.com/Delogon/deskdb/internal/collation"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/outbound"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/overview"
	"github.com/Delogon/deskdb/internal/permissions"
	"github.com/Delogon/deskdb/internal/realtime"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/search"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/transfer"
	"github.com/Delogon/deskdb/internal/trash"
	"github.com/Delogon/deskdb/internal/views"
	"github.com/Delogon/deskdb/internal/workspaces"
)

// wireCore builds the core data: accounts and permissions, workspaces, bases,
// tables, records, views, attachments, search, import and export, and the
// live updates. It needs the job queue (wireMessaging) for the jobs of tables
// and the record history. The setters of tables, views and records name the
// cycles between them.
func (a *App) wireCore(opts Options, module moduleLogger) error {
	var err error
	a.Auth, err = auth.New(opts.Cfg, opts.Pool)
	if err != nil {
		return err
	}
	a.Auth.SetSecrets(opts.Secrets)
	a.Authz = authz.New(opts.Pool)
	a.Secrets = opts.Secrets
	a.Outbound = outbound.New(outbound.Config{
		Allow:            opts.Cfg.Outbound.AllowedNetworks,
		Timeout:          opts.Cfg.Outbound.Timeout,
		MaxResponseBytes: opts.Cfg.Outbound.MaxBytes,
		Refuse:           ownHosts(opts.Cfg),
	})
	// A backup target may use plain http only on a network of the outbound allow-list.
	targets.SetPrivateNetworks(opts.Cfg.Outbound.AllowedNetworks)

	a.Trash = trash.New(opts.Pool, a.Authz)
	a.Workspaces = workspaces.New(opts.Pool, a.Authz)
	a.Collations = collation.NewResolver(opts.Pool)
	a.Workspaces.SetCollations(a.Collations)
	a.FieldTypes = fieldtypes.NewRegistry()
	a.Tables = tables.New(opts.Pool, a.Authz, a.FieldTypes)
	a.Records = records.New(opts.Pool, a.Tables)
	a.Records.SetCollations(a.Collations)
	a.Attachments, err = attachments.New(context.Background(), opts.Cfg, a.Records, module("attachments"))
	if err != nil {
		return err
	}
	a.Views = views.New(opts.Pool, a.Tables, a.Records)
	a.Transfer = transfer.New(opts.Pool, a.Tables, a.Records, a.Views, a.Workspaces)
	a.Transfer.SetImportBatchSize(opts.Cfg.Limits.ImportBatchSize)
	a.Records.SetFormValidator(a.Views)
	a.Tables.SetViews(a.Views)
	a.Tables.SetAttachmentCopier(a.Attachments)
	a.Tables.SetRecordStore(a.Records)
	a.Bases = bases.New(opts.Pool, a.Authz, a.Tables)
	a.Bases.SetTemplatePorter(a.Tables)
	a.Overview = overview.New(opts.Pool, a.Bases, a.Tables, a.Views, a.Trash)
	a.Search = search.New(opts.Pool, a.Bases, a.Tables, a.Records)
	a.Permissions = permissions.New(opts.Pool)
	a.AuditLog = auditlog.New(opts.Pool, a.Authz)
	a.Relay = outbox.NewRelay(opts.Pool)
	a.Realtime = realtime.New(opts.Cfg, module("realtime"), opts.Pool, a.Authz, a.Tables, a.Bases)
	a.Realtime.SetRecords(a.Records)
	// Safe schema changes and the record history's retention run as jobs.
	a.Tables.SetBackfillThreshold(opts.Cfg.BackfillThreshold)
	if err := a.Tables.RegisterJobs(a.Jobs); err != nil {
		return err
	}
	if err := history.RegisterRetention(a.Jobs, opts.Pool, opts.Log, opts.Cfg.HistoryRetention); err != nil {
		return err
	}
	return nil
}

// moduleLogger returns the logger of a module, whose level can be set apart
// in the admin panel.
type moduleLogger = func(name string) *slog.Logger
