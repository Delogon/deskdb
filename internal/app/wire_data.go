package app

import (
	"context"
	"log/slog"
	"maps"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/attachments"
	"github.com/Delogon/deskdb/internal/auditlog"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/bases"
	"github.com/Delogon/deskdb/internal/collation"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/mcp"
	"github.com/Delogon/deskdb/internal/outbound"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/overview"
	"github.com/Delogon/deskdb/internal/partition"
	"github.com/Delogon/deskdb/internal/permissions"
	"github.com/Delogon/deskdb/internal/pgconn"
	"github.com/Delogon/deskdb/internal/realtime"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/search"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/timeseries/manage"
	"github.com/Delogon/deskdb/internal/tlsseen"
	"github.com/Delogon/deskdb/internal/transfer"
	"github.com/Delogon/deskdb/internal/trash"
	"github.com/Delogon/deskdb/internal/views"
	"github.com/Delogon/deskdb/internal/workspaces"
)

// wireAccounts builds accounts and what auth takes in its Options: the
// instance settings, the guarded outbound client, the instance alerts (for the
// MCP limits), the OAuth server and the MCP limits. It needs messaging (the
// queue and mail).
func (a *App) wireAccounts(opts Options, module moduleLogger) error {
	var err error
	a.Secrets = opts.Secrets
	a.Outbound = outbound.New(outbound.Config{
		Allow:            opts.Cfg.Outbound.AllowedNetworks,
		Timeout:          opts.Cfg.Outbound.Timeout,
		MaxResponseBytes: opts.Cfg.Outbound.MaxBytes,
		Refuse:           ownHosts(opts.Cfg),
	})
	// Settings, with the registration policy and the admin sign-in rules.
	locks := settings.LocksFromConfig(opts.Cfg)
	maps.Copy(locks, admin.EmailLocks(opts.Cfg))
	backupLocks, err := destinations.Locks(opts.Cfg.Backup)
	if err != nil {
		return err
	}
	maps.Copy(locks, backupLocks)
	maps.Copy(locks, pgconn.Locks(opts.Cfg))
	a.Settings = settings.New(opts.Pool, locks)
	settings.DefineInstance(a.Settings)
	settings.DefineSignIn(a.Settings)
	settings.DefineEncryption(a.Settings)
	// Instance alerts and their channels.
	a.Alerts, err = alerts.New(alerts.Options{
		Pool: opts.Pool, Queue: a.Jobs, Mail: a.Mail, Outbound: a.Outbound.ForClass(tlsseen.ClassAlerts), Secrets: opts.Secrets,
		Log: module("alerts"), PublicOrigin: opts.Cfg.PublicOrigin,
	})
	if err != nil {
		return err
	}
	// OAuth access tokens resolve like personal tokens, through /mcp only,
	// and the token list shows each token's MCP calls.
	a.newOAuth(opts, module("oauth"))
	mcp.DefineSettings(a.Settings, opts.Cfg.Profile)
	a.mcpLimits = mcp.NewLimits(mcp.LimitsOptions{Settings: a.Settings, Alerts: a.Alerts})
	a.Auth, err = auth.New(opts.Cfg, opts.Pool, auth.Options{
		Secrets:      opts.Secrets,
		Registration: a.Settings,
		SignIn:       a.Settings,
		Breach:       a.Outbound.ForClass(tlsseen.ClassBreach),
		Mailer:       a.Mail,
		OAuthGate:    a.OAuth.Gate,
		TokenUsage:   a.mcpLimits.Usage,
	})
	return err
}

// wireCore builds the core data: permissions, workspaces, bases,
// tables, records, views, attachments, search, import and export, and the
// live updates. It needs the job queue (wireMessaging) for the jobs of tables
// and the record history. The setters of tables, views and records name the
// cycles between them.
func (a *App) wireCore(opts Options, module moduleLogger) error {
	var err error
	a.Authz = authz.New(opts.Pool)
	// A backup target may use plain http only on a network of the outbound allow-list.
	targets.SetPrivateNetworks(opts.Cfg.Outbound.AllowedNetworks)

	a.Trash = trash.New(opts.Pool, a.Authz)
	a.Workspaces = workspaces.New(opts.Pool, a.Authz)
	a.Collations = collation.NewResolver(opts.Pool)
	a.Workspaces.SetCollations(a.Collations)
	a.FieldTypes = fieldtypes.NewRegistry()
	// The partitioning engine and the time series module need no table
	// service: tables and records take the time series in their Options.
	a.Partitions = partition.New(opts.Pool, a.Settings)
	a.TimeSeries = manage.New(opts.Pool, a.Partitions, a.Settings)
	a.Tables = tables.New(opts.Pool, a.Authz, a.FieldTypes, tables.Options{
		TimeSeries: a.TimeSeries, BackfillThreshold: opts.Cfg.BackfillThreshold, Pseudonyms: opts.Secrets,
	})
	a.Records = records.New(opts.Pool, a.Tables, records.Options{
		Collations: a.Collations, TimeSeries: a.TimeSeries, HistoryRetention: opts.Cfg.HistoryRetention,
	})
	a.Attachments, err = attachments.New(context.Background(), opts.Cfg, a.Records, module("attachments"))
	if err != nil {
		return err
	}
	a.Views = views.New(opts.Pool, a.Tables, a.Records)
	a.Transfer = transfer.New(opts.Pool, a.Tables, a.Records, a.Views, a.Workspaces, opts.Cfg.Limits.ImportBatchSize)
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
