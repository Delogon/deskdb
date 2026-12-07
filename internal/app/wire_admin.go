package app

import (
	"maps"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/quota"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/snapshots"
	"github.com/Delogon/deskdb/internal/tlsseen"
)

// wireAdmin builds the instance administration and operations: settings,
// quotas, the admin API, alerts, the audit chain, the post-quantum policy, the
// disk guard, the heavy lane and the operations half of the admin panel. It
// needs messaging and core data.
func (a *App) wireAdmin(opts Options, module moduleLogger) error {
	var err error
	// Settings, the registration policy, quotas and the admin API.
	locks := settings.LocksFromConfig(opts.Cfg)
	maps.Copy(locks, admin.EmailLocks(opts.Cfg))
	backupLocks, err := destinations.Locks(opts.Cfg.Backup)
	if err != nil {
		return err
	}
	maps.Copy(locks, backupLocks)
	a.Settings = settings.New(opts.Pool, locks)
	settings.DefineInstance(a.Settings)
	a.Auth.SetRegistration(a.Settings)
	// Admin sign-in defaults, the breached-password check through
	// the guarded outbound client.
	settings.DefineSignIn(a.Settings)
	settings.DefineEncryption(a.Settings)
	a.Auth.SetSignInSettings(a.Settings)
	a.Auth.SetBreachClient(a.Outbound.ForClass(tlsseen.ClassBreach))
	a.Auth.SetMailer(a.Mail)
	a.Quota = quota.New(opts.Pool, a.Settings)
	a.Bases.SetLimiter(a.Quota)
	a.Workspaces.SetLimiter(a.Quota)
	a.Attachments.SetLimiter(a.Quota)
	a.Admin = admin.New(admin.Options{
		Pool: opts.Pool, Auth: a.Auth, Settings: a.Settings, Quota: a.Quota, Mail: a.Mail,
	})
	// Instance alerts and their channels.
	a.Alerts, err = alerts.New(alerts.Options{
		Pool: opts.Pool, Queue: a.Jobs, Mail: a.Mail, Outbound: a.Outbound.ForClass(tlsseen.ClassAlerts), Secrets: opts.Secrets,
		Log: module("alerts"), PublicOrigin: opts.Cfg.PublicOrigin,
	})
	if err != nil {
		return err
	}
	// The tamper-evident audit log (chain, anchors, backfill, retention).
	if err := a.wireAuditChain(opts, module("auditchain")); err != nil {
		return err
	}
	// The key exchange recorder, its policy and the signing key.
	if err := a.wirePostQuantum(opts, module("tlsseen")); err != nil {
		return err
	}
	// The disk-full guard watches the volumes, and holds back the jobs
	// that write while the instance is read-only.
	a.DiskGuard = a.newDiskGuard(opts, module("diskguard"))
	a.Jobs.SetPause(func(kind string) bool {
		return a.DiskGuard.ReadOnly() && a.Jobs.PausesReadOnly(kind, a.DiskGuard.BackupBlocked())
	})
	a.wireHeavy(opts, module("heavy"))
	// Operations: log levels, jobs, e-mail settings, storage and system.
	a.Ops = admin.NewOps(admin.OpsOptions{
		Pool: opts.Pool, Cfg: opts.Cfg, Levels: a.Levels, Queue: a.Jobs, Mail: a.Mail, Quota: a.Quota,
		Secrets: a.Secrets, Settings: a.Settings, Version: opts.Version,
		Outbound:  a.Outbound.ForClass(tlsseen.ClassUpdate), // the optional update check has its own class
		Alerts:    a.Alerts,
		DiskGuard: a.DiskGuard,
		// The collation reindex job changes indexes, which needs the owner role.
		OwnerDatabaseURL: opts.Cfg.OwnerDatabaseURL,
		MaintainExpected: opts.Process == ProcessServe,
		Scorecard:        NewScorecard(),
	})
	a.Mail.SetConfigSource(a.Ops.SMTPConfig)

	return nil
}

// wireSnapshots builds base snapshots, and connects the trash. It runs after
// the backup scheduler.
func (a *App) wireSnapshots(opts Options) error {
	var err error
	a.Snapshots, err = snapshots.New(snapshots.Options{
		Pool: opts.Pool, Authz: a.Authz, Files: a.Attachments, Quota: a.Quota, Jobs: a.Jobs,
		DataDir: opts.Cfg.DataDir, Log: opts.Log, Engine: a.engine,
		SafetySlots: safetySlotsOf(opts.Cfg.Profile),
	})
	if err != nil {
		return err
	}
	a.Bases.OnPurge(a.Snapshots.PurgeBase)

	a.Bases.RegisterTrash(a.Trash)
	a.Tables.RegisterTrash(a.Trash)
	a.Records.RegisterTrash(a.Trash)
	a.Views.RegisterTrash(a.Trash)
	return nil
}
