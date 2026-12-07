// Package app wires the modules together and owns their lifetime.
package app

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/admin" // #77 admin
	"github.com/Delogon/deskdb/internal/advisor"
	"github.com/Delogon/deskdb/internal/alerts" // M5-S05
	"github.com/Delogon/deskdb/internal/attachments"
	"github.com/Delogon/deskdb/internal/auditchain"
	"github.com/Delogon/deskdb/internal/auditlog"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/automations"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/bases"
	"github.com/Delogon/deskdb/internal/collation"
	"github.com/Delogon/deskdb/internal/comments"
	"github.com/Delogon/deskdb/internal/diskguard"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/invites"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/mcp"
	"github.com/Delogon/deskdb/internal/metrics"
	"github.com/Delogon/deskdb/internal/notifications"
	"github.com/Delogon/deskdb/internal/outbound"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/overview"
	"github.com/Delogon/deskdb/internal/permissions"
	"github.com/Delogon/deskdb/internal/pgext"
	"github.com/Delogon/deskdb/internal/pitr" // M5-S12
	"github.com/Delogon/deskdb/internal/pqsign"
	"github.com/Delogon/deskdb/internal/quota" // #77 admin
	"github.com/Delogon/deskdb/internal/realtime"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/scrub"
	"github.com/Delogon/deskdb/internal/search"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/settings"  // #77 admin
	"github.com/Delogon/deskdb/internal/snapshots" // #84 snapshots
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/tlsseen"
	"github.com/Delogon/deskdb/internal/transfer"
	"github.com/Delogon/deskdb/internal/trash"
	"github.com/Delogon/deskdb/internal/views"
	"github.com/Delogon/deskdb/internal/webhooks"
	"github.com/Delogon/deskdb/internal/workspaces"
)

// Options configures an App.
type Options struct {
	Cfg *kernel.Config
	Log *slog.Logger
	// Pool is nil when only the API description is needed, as for generating
	// the OpenAPI document. Nothing is served in that case.
	Pool *pgxpool.Pool
	// Secrets seals values stored at rest. It is nil when no key is
	// configured; features that need it then report secrets.ErrNoKey.
	Secrets *secrets.Keyring
	// Version is the release the binary was built from, shown in the admin
	// panel (#86) and recorded in snapshot archives (#84).
	Version string
	// Levels changes log levels at run time. When nil the levels exist but
	// are not connected to the logger.
	Levels *kernel.LogLevels
	// DiskFS replaces the disk reading of the disk-full guard, for tests
	// (M5-S08). Nil: the real disk.
	DiskFS diskguard.FS
	// Process is the share of the background jobs this process runs (M5
	// review S1, maintain.go). The zero value runs all of them.
	Process Process
	// RuntimeDatabaseURL is the runtime role's connection, which the restore
	// drill restores archives with (M5 review S1). Empty: Cfg.DatabaseURL.
	// `deskdb maintain`, whose own connection is the owner's, sets it.
	RuntimeDatabaseURL string
}

// App is the application: its modules and their background work.
type App struct {
	cfg     *kernel.Config
	log     *slog.Logger
	pool    *pgxpool.Pool
	process Process // M5 review S1

	// The modules are nil when only the API description is built.
	Auth            *auth.Service
	Authz           *authz.Service
	Trash           *trash.Service
	Workspaces      *workspaces.Service
	Collations      *collation.Resolver // M5-S10
	Bases           *bases.Service
	Tables          *tables.Service
	Views           *views.Service
	Records         *records.Service
	Search          *search.Service
	Attachments     *attachments.Service
	Transfer        *transfer.Service
	Overview        *overview.Service
	Permissions     *permissions.Service
	AuditLog        *auditlog.Service
	AuditChain      *auditchain.Chain // M5-S13
	AuditChainAdmin *admin.AuditChain // M5-S13
	// Signing is the instance's hybrid signing key (M5-S15); nil without a secret key.
	Signing     *pqsign.Store
	FieldTypes  *fieldtypes.Registry
	Relay       *outbox.Relay
	Realtime    *realtime.Service
	Jobs        *jobs.Queue
	Mail        *mail.Service
	Invites     *invites.Service
	Automations *automations.Service
	// Notifications is how other modules tell a user about something; see
	// notifications.Service.Notify.
	Notifications *notifications.Service
	Metrics       *metrics.Metrics
	// Outbound is the only HTTP client for calls to other servers.
	Outbound *outbound.Client
	// Alerts is the instance alert store (M5-S05).
	Alerts *alerts.Store
	// DiskGuard is the disk-full guard (M5-S08).
	DiskGuard *diskguard.Guard
	Secrets   *secrets.Keyring
	Webhooks  *webhooks.Service
	// Comments keeps the discussion of records (#55).
	Comments *comments.Service
	// Settings, Quota and Admin are the instance administration (#77).
	Settings *settings.Store
	Quota    *quota.Service
	Admin    *admin.Service
	// Snapshots takes, restores and forks base snapshots (#84).
	Snapshots *snapshots.Service
	// Ops is the operations half of the admin panel; Levels the log levels it
	// changes (#86).
	Ops    *admin.Ops
	Levels *kernel.LogLevels

	// Backups schedules and runs backups (#83); BackupAdmin is its admin API.
	Backups     *backup.Scheduler
	BackupAdmin *admin.Backups

	// Scrub re-reads attachment files against their checksums (M5-S06).
	Scrub *scrub.Scrubber

	// M5-S12: point-in-time recovery. PITRShipper is nil without a WAL spool.
	PITRShipper *pitr.Shipper
	PITRBase    *pitr.BaseBackups
	PITRAdmin   *admin.PITR

	// Heavy is the M7 heavy lane (index builds, backfills, conversions).
	Heavy *jobs.Runner

	// M7 modules: one slot per item, add lines only under your own marker.
	// M7-D01
	TableHealth *tablehealth.Service

	// M7-D02
	Advisor *advisor.Service

	// M7-D03
	// Partitions is the partitioning engine (record history, time series).
	Partitions *partitionEngine

	// M7-D05
	Traverse *traverseService

	// M7-D06
	PgExt        *pgext.Service
	pgextEnqueue func(ctx context.Context) error

	// M7-D07
	TimeSeries *timeSeriesService

	// M7-D08
	LargeTable *largeTableService

	// M7-D09
	FullText *search.FullText

	// M7-D10

	// M7-D12
	Embeddings *embeddingsService

	// M7-D13
	Ingest *ingestService

	// M7-D14
	Retention *retentionService
	Summaries *summaryService

	// M7-D15
	Convert *convertService

	// M7-D16

	// M7-D17

	// M7-D18

	// M6 modules: one slot per item, add lines only under your own marker.
	// M6-A01

	// M6-A02

	// M6-A03
	MCP *mcp.Server

	// M6-A05
	AI *aiService

	// M6-A08

	// M6-A09

	// M6-A10
	AINL *aiNLService

	// M6-A13
	OAuth *oauthServer

	// M6-A15
	SQL *sqlService

	// M6-A19

	// M6-A20

	// M6-A21

	// Background work, started by Start and stopped by Close.
	unsubscribe []func()
	cancel      context.CancelFunc
	wg          sync.WaitGroup
	closeOnce   sync.Once
}

// New builds the application and its modules.
func New(opts Options) (*App, error) {
	a := &App{cfg: opts.Cfg, log: opts.Log, pool: opts.Pool, Metrics: metrics.New(), Levels: opts.Levels, process: opts.Process}
	if a.Levels == nil {
		a.Levels = kernel.NewLogLevels(slog.LevelInfo)
	}
	if opts.Pool == nil {
		return a, nil
	}
	// Each module logs under its own name, so its level can be set apart (#86).
	rootLog := opts.Log
	opts.Log = kernel.Module(rootLog, "app")
	a.log = opts.Log
	module := func(name string) *slog.Logger {
		a.Levels.Register(name)
		return kernel.Module(rootLog, name)
	}
	a.Levels.Register("app")

	authSvc, err := auth.New(opts.Cfg, opts.Pool)
	if err != nil {
		return nil, err
	}
	a.Auth = authSvc
	a.Auth.SetSecrets(opts.Secrets)
	a.Authz = authz.New(opts.Pool)
	a.Secrets = opts.Secrets
	a.Outbound = outbound.New(outbound.Config{
		Allow:            opts.Cfg.Outbound.AllowedNetworks,
		Timeout:          opts.Cfg.Outbound.Timeout,
		MaxResponseBytes: opts.Cfg.Outbound.MaxBytes,
		Refuse:           ownHosts(opts.Cfg),
	})
	// M5-S14: a backup target may use plain http only on a network of the outbound allow-list.
	targets.SetPrivateNetworks(opts.Cfg.Outbound.AllowedNetworks)

	a.Trash = trash.New(opts.Pool, a.Authz)
	a.Workspaces = workspaces.New(opts.Pool, a.Authz)
	a.Collations = collation.NewResolver(opts.Pool) // M5-S10
	a.Workspaces.SetCollations(a.Collations)
	a.FieldTypes = fieldtypes.NewRegistry()
	a.Tables = tables.New(opts.Pool, a.Authz, a.FieldTypes)
	a.Records = records.New(opts.Pool, a.Tables)
	a.Records.SetCollations(a.Collations) // M5-S10
	a.Attachments, err = attachments.New(context.Background(), opts.Cfg, a.Records, module("attachments"))
	if err != nil {
		return nil, err
	}
	a.Views = views.New(opts.Pool, a.Tables, a.Records)
	a.Transfer = transfer.New(opts.Pool, a.Tables, a.Records, a.Views, a.Workspaces)
	a.Transfer.SetImportBatchSize(opts.Cfg.Limits.ImportBatchSize) // P9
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

	// Modules register their job kinds and schedules on the queue here,
	// before Start.
	workers := opts.Cfg.Limits.JobWorkers
	if opts.Process == ProcessMaintain { // M5 review S1
		workers = maintainWorkers
	}
	a.Jobs = jobs.New(opts.Pool, jobs.Options{
		Workers:  workers,
		Log:      module("jobs"),
		Observer: a.Metrics.ObserveJob,
	})
	a.Mail, err = mail.New(opts.Cfg, a.Jobs, module("mail"), mail.Options{Observer: a.Metrics.ObserveMail, Secrets: opts.Secrets})
	if err != nil {
		return nil, err
	}
	a.Automations, err = automations.New(opts.Pool, a.Authz, a.Bases, a.Tables, a.Records, a.Views, a.Jobs,
		automations.Options{
			Log: module("automations"), ChainBudget: opts.Cfg.Automations.ChainBudget, EmailHourly: opts.Cfg.Automations.EmailHourly,
		})
	if err != nil {
		return nil, err
	}
	a.Records.SetWriteHook(a.Automations.OnRecordWrites)
	a.Records.SetWriteWatch(a.Automations.WatchesTable)
	// #79 safe schema changes
	a.Tables.SetBackfillThreshold(opts.Cfg.BackfillThreshold)
	if err := a.Tables.RegisterJobs(a.Jobs); err != nil {
		return nil, err
	}
	if err := history.RegisterRetention(a.Jobs, opts.Pool, opts.Log, opts.Cfg.HistoryRetention); err != nil {
		return nil, err
	}
	auditKeep, err := auditRetention(context.Background(), opts)
	if err != nil {
		return nil, err
	}
	a.Notifications, err = notifications.New(opts.Pool, a.Jobs, a.Mail, module("notifications"), notifications.Options{})
	if err != nil {
		return nil, err
	}
	// E-mail, URL and notify actions, the webhook trigger and failure
	// alerts (#54).
	a.Automations.Connect(automations.Outside{
		Mail: a.Mail, Notifications: a.Notifications, Outbound: a.Outbound.ForClass(tlsseen.ClassAutomation), Secrets: a.Secrets,
		PublicOrigin: opts.Cfg.PublicOrigin,
	})
	a.Webhooks, err = webhooks.New(webhooks.Options{
		Pool: opts.Pool, Authz: a.Authz, Bases: a.Bases, Tables: a.Tables, Records: a.Records,
		Jobs: a.Jobs, Mail: a.Mail, Outbound: a.Outbound.ForClass(tlsseen.ClassWebhook), Secrets: a.Secrets, Log: module("webhooks"),
	})
	if err != nil {
		return nil, err
	}
	a.Invites, err = invites.New(opts.Cfg, opts.Pool, a.Authz, a.Auth, a.Mail, a.Jobs)
	if err != nil {
		return nil, err
	}
	a.Comments = comments.New(comments.Options{
		Pool: opts.Pool, Authz: a.Authz, Tables: a.Tables, Records: a.Records,
		Files: a.Attachments, Notifications: a.Notifications, Log: module("comments"),
	})
	// Hidden tables and their records are not told about (#47), nor are
	// deleted comments or comments on records in the trash (#55).
	a.Notifications.SetVisibility(comments.NotificationVisibility{
		Base: permissions.NotificationVisibility{Base: notifications.WorkspaceVisibility(), Tables: a.Tables},
	})
	if !opts.Cfg.SMTP.Configured() && opts.Process != ProcessMaintain { // maintain sends no mail itself
		opts.Log.Warn("no SMTP server is configured; email is recorded as skipped instead of sent. Set DESKDB_SMTP_HOST, or fill in the e-mail section of the admin panel, to send it.")
	}

	// The PostgreSQL client programs that backups and snapshots run.
	tools := &pgtools.Tools{PgDump: opts.Cfg.PgDump, PgRestore: opts.Cfg.PgRestore, DatabaseURL: opts.Cfg.DatabaseURL}

	// #77 admin: settings, the registration policy, quotas and the admin API.
	locks := settings.LocksFromConfig(opts.Cfg)
	maps.Copy(locks, admin.EmailLocks(opts.Cfg))      // #86 operations
	backupLocks, err := backup.Locks(opts.Cfg.Backup) // #83 backups
	if err != nil {
		return nil, err
	}
	maps.Copy(locks, backupLocks)
	a.Settings = settings.New(opts.Pool, locks)
	settings.DefineInstance(a.Settings)
	a.Auth.SetRegistration(a.Settings)
	// M5-S11: admin sign-in defaults, the breached-password check through
	// the guarded outbound client.
	settings.DefineSignIn(a.Settings)
	a.defineEncryptionSettings() // M5-S15
	a.Auth.SetSignInSettings(a.Settings)
	a.Auth.SetBreachClient(a.Outbound.ForClass(tlsseen.ClassBreach)) // M5-S15
	a.Auth.SetMailer(a.Mail)                                         // M4 review S1
	a.Quota = quota.New(opts.Pool, a.Settings)
	a.Bases.SetLimiter(a.Quota)
	a.Workspaces.SetLimiter(a.Quota) // M4 review S3
	a.Attachments.SetLimiter(a.Quota)
	a.Admin = admin.New(admin.Options{
		Pool: opts.Pool, Auth: a.Auth, Settings: a.Settings, Quota: a.Quota, Mail: a.Mail,
	})
	// M5-S05: instance alerts and their channels.
	a.Alerts, err = alerts.New(alerts.Options{
		Pool: opts.Pool, Queue: a.Jobs, Mail: a.Mail, Outbound: a.Outbound.ForClass(tlsseen.ClassAlerts), Secrets: opts.Secrets,
		Log: module("alerts"), PublicOrigin: opts.Cfg.PublicOrigin,
	})
	if err != nil {
		return nil, err
	}
	// M5-S13: the tamper-evident audit log (chain, anchors, backfill, retention).
	if err := a.wireAuditChain(opts, auditKeep, module("auditchain")); err != nil {
		return nil, err
	}
	// M5-S15: the key exchange recorder, its policy and the signing key.
	if err := a.wirePostQuantum(opts, module("tlsseen")); err != nil {
		return nil, err
	}
	// M5-S08: the disk-full guard watches the volumes, and holds back the jobs
	// that write while the instance is read-only.
	a.DiskGuard = a.newDiskGuard(opts, module("diskguard"))
	a.Jobs.SetPause(func(kind string) bool {
		return a.DiskGuard.ReadOnly() && a.Jobs.PausesReadOnly(kind, a.DiskGuard.BackupBlocked())
	})
	a.wireHeavy(opts) // M7 heavy lane
	// #86 operations: log levels, jobs, e-mail settings, storage and system.
	a.Ops = admin.NewOps(admin.OpsOptions{
		Pool: opts.Pool, Cfg: opts.Cfg, Levels: a.Levels, Queue: a.Jobs, Mail: a.Mail, Quota: a.Quota,
		Secrets: a.Secrets, Settings: a.Settings, Version: opts.Version,
		Outbound:  a.Outbound.ForClass(tlsseen.ClassUpdate), // #88 scorecard: the optional update check (M5-S15: its own class)
		Alerts:    a.Alerts,                                 // M5-S05
		DiskGuard: a.DiskGuard,                              // M5-S08
		// M5-S10: the collation reindex job changes indexes, which needs the owner role.
		OwnerDatabaseURL: opts.Cfg.OwnerDatabaseURL,
		MaintainExpected: opts.Process == ProcessServe, // M5 review S1
	})
	a.Mail.SetConfigSource(a.Ops.SMTPConfig)

	// #83 backups: scheduled backups and the admin panel's Backups section.
	a.Backups, err = backup.NewScheduler(backup.SchedulerOptions{
		Pool: opts.Pool, Queue: a.Jobs, Settings: a.Settings, Secrets: opts.Secrets, Alerts: a.Alerts,
		Env: opts.Cfg.Backup, DataDir: opts.Cfg.DataDir, Metrics: a.Metrics, Log: module("backup"),
		Engine: &backup.Engine{
			Pool: opts.Pool, DataDir: opts.Cfg.DataDir, Version: opts.Version, Log: module("backup"),
			Backend: opts.Cfg.Attachments.Backend, S3Bucket: opts.Cfg.Attachments.S3Bucket,
			S3Endpoint: opts.Cfg.Attachments.S3Endpoint, S3Region: opts.Cfg.Attachments.S3Region,
			Tools:  tools,
			Signer: a.signer(), // M5-S15
			// M7-D12: a restore without pgvector pauses the embedding fields.
			OnSideTablesSkipped: EmbeddingsRestoreHook,
		},
		// M5-S06: read every copy back after a backup and run the weekly restore drill.
		Check: &backup.Checker{Tools: tools, OwnerURL: opts.Cfg.AdminDatabaseURL(), RestoreURL: runtimeURL(opts), Log: module("backup"), TrustedSigningKeys: a.trustedSigningKeys}, // M5-S15, M5 review S1
	})
	if err != nil {
		return nil, err
	}
	// M5-S06: the nightly and monthly check of the attachment files.
	a.Scrub, err = scrub.New(scrub.Options{
		Pool: opts.Pool, Queue: a.Jobs, Files: a.Attachments, Alerts: a.Alerts, Metrics: a.Metrics, Log: module("scrub"),
	})
	if err != nil {
		return nil, err
	}
	a.BackupAdmin = admin.NewBackups(opts.Pool, a.Backups, module("backup"))
	// M5-S12: point-in-time recovery (WAL shipping, base backups, retention).
	if err := a.wirePITR(opts, tools, module("pitr")); err != nil {
		return nil, err
	}

	// #84 snapshots
	a.Snapshots, err = snapshots.New(snapshots.Options{
		Pool: opts.Pool, Authz: a.Authz, Files: a.Attachments, Quota: a.Quota, Jobs: a.Jobs,
		DataDir: opts.Cfg.DataDir, Version: opts.Version, Log: opts.Log, Tools: tools,
		OnSideTablesSkipped: EmbeddingsRestoreHook, // M7-D12
		SafetySlots:         safetySlotsOf(opts.Cfg.Profile),
	})
	if err != nil {
		return nil, err
	}
	a.Bases.OnPurge(a.Snapshots.PurgeBase)

	a.Bases.RegisterTrash(a.Trash)
	a.Tables.RegisterTrash(a.Trash)
	a.Records.RegisterTrash(a.Trash)
	a.Views.RegisterTrash(a.Trash)

	if err := tuneJobs(a.Jobs); err != nil {
		return nil, err
	}
	if err := a.wireMaintenance(); err != nil { // M5 review S1
		return nil, err
	}

	// M7 construction: one slot per item, add lines only under your own marker.
	// M7-D01
	if err := a.wireTableHealth(opts); err != nil {
		return nil, err
	}

	// M7-D02
	if err := a.wireAdvisor(opts, module("advisor")); err != nil {
		return nil, err
	}

	// M7-D03
	if err := a.wirePartitions(opts); err != nil {
		return nil, err
	}

	// M7-D05
	a.wireTraverse(opts)

	// M7-D06
	if err := a.wirePgExt(opts); err != nil {
		return nil, err
	}

	// M7-D07
	a.wireTimeSeries(opts)

	// M7-D08
	if err := a.wireLargeTable(opts); err != nil {
		return nil, err
	}

	// M7-D09
	if err := a.wireFullText(opts, module("search")); err != nil {
		return nil, err
	}

	// M7-D10

	// M7-D12
	if err := a.wireEmbeddings(opts); err != nil {
		return nil, err
	}

	// M7-D13
	a.wireIngest(opts)

	// M7-D14
	if err := a.wireRetention(opts); err != nil {
		return nil, err
	}

	// M7-D15
	if err := a.wireConvert(opts); err != nil {
		return nil, err
	}

	// M7-D16
	a.wireMeaningSearch()

	// M7-D17
	if err := a.wireDetect(opts); err != nil {
		return nil, err
	}

	// M7-D18

	// M6 construction: one slot per item, add lines only under your own marker.
	// M6-A01

	// M6-A02
	if err := a.wireChanges(opts); err != nil {
		return nil, err
	}

	// M6-A03
	a.wireMCP(opts.Version)

	// M6-A05
	a.wireAI(opts)

	// M6-A08

	// M6-A09

	// M6-A10
	a.wireAINL()

	// M6-A13
	if err := a.wireOAuth(opts); err != nil {
		return nil, err
	}

	// M6-A15
	a.wireSQL()

	// M6-A19
	a.wirePersonal()

	// M6-A20
	a.wireReduce()

	// M6-A21
	a.wirePersonalAI()

	a.Metrics.RegisterDBPool(opts.Pool)
	a.Metrics.RegisterJobs(a.Jobs.Kinds(), func(ctx context.Context) ([]metrics.JobCount, error) {
		counts, err := jobs.CountsByKind(ctx, opts.Pool)
		out := make([]metrics.JobCount, 0, len(counts))
		for _, c := range counts {
			switch c.State {
			case jobs.StateQueued, jobs.StateRunning, jobs.StateFailed, jobs.StateDead:
				out = append(out, metrics.JobCount{Kind: c.Kind, State: c.State, N: c.Count})
			}
		}
		return out, err
	})
	a.Metrics.RegisterRealtime(func() metrics.RealtimeStats {
		st := a.Realtime.Stats()
		return metrics.RealtimeStats{
			ActiveConnections:       st.ActiveConnections,
			PendingConnections:      st.PendingConnections,
			SubscriptionsByResource: st.SubscriptionsByResource,
		}
	})
	a.Relay.SetObserver(func(events []outbox.Stored, deliveredAt time.Time) {
		var maxLag time.Duration
		for _, ev := range events {
			lag := deliveredAt.Sub(ev.CreatedAt)
			a.Metrics.ObserveOutboxDelivery(ev.Topic, lag)
			if lag > maxLag {
				maxLag = lag
			}
		}
		a.Metrics.SetOutboxLastLag(maxLag)
	})
	return a, nil
}

// Routes registers every endpoint on the server. Call it before Build.
func (a *App) Routes(s *httpx.Server) {
	s.SetMetrics(a.Metrics)
	s.SetWriteGate(a.DiskGuard) // M5-S08: read-only mode
	a.routes(s)
	a.readiness(s)
}

// SessionMiddleware resolves sessions for the JSON API. It returns nil when
// there is nothing to resolve.
func (a *App) SessionMiddleware() func(http.Handler) http.Handler {
	if a.Auth == nil {
		return nil
	}
	return a.Auth.Middleware
}

// Start begins background work and runs it until Close is called.
func (a *App) Start(parent context.Context) error {
	if a.Relay == nil {
		return nil
	}
	ctx, cancel := context.WithCancel(parent)
	a.cancel = cancel

	// The guard reads the disks first, so that an instance that starts on a
	// full disk is read-only from its first request. Run makes the ballast.
	a.DiskGuard.CheckDisks(ctx)
	if err := a.Jobs.Start(ctx); err != nil {
		cancel()
		return err
	}
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		a.DiskGuard.Run(ctx)
	}()

	// M5-S06: drop the scratch databases of restore drills that did not end.
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		a.Backups.StartVerify(ctx, a.process != ProcessServe) // M5 review S1: the cleanup needs the owner
	}()
	a.startPITR(ctx) // M5-S12

	a.startHeavy(ctx) // M7 heavy lane

	// M7 background work: one slot per item.
	// M7-D01

	// M7-D02
	a.startAdvisor(ctx)

	// M7-D03

	// M7-D06
	a.startPgExt(ctx)

	// M7-D07

	// M7-D12
	a.startEmbeddings()

	// M7-D13

	// M7-D14
	a.startSummaries()

	// M7-D15
	a.startConvert(ctx)

	// M7-D17

	// M6 background work: one slot per item.
	// M6-A02

	// M6-A03

	// M6-A05

	// M6-A08

	// M6-A13

	// The hub is the first subscriber of the relay. It hands events to the
	// clients that subscribe to what the events are about.
	a.unsubscribe = append(a.unsubscribe, a.Relay.Subscribe(a.Realtime.Deliver))
	// Webhooks keep the events they need and deliver them through the queue.
	a.unsubscribe = append(a.unsubscribe, a.Relay.SubscribeDurable(a.Webhooks.Collect))
	a.Realtime.Start(ctx)

	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		const maxBackoff = 30 * time.Second
		backoff := time.Second
		for {
			started := time.Now()
			err := a.Relay.Run(ctx)
			if ctx.Err() != nil {
				return
			}
			if time.Since(started) > time.Minute {
				// A long healthy run means the trouble was a one-off.
				backoff = time.Second
			}
			// PostgreSQL drops connections now and then, for example while it
			// restarts. Live updates must come back on their own when it does,
			// so the relay is started again instead of being left for dead.
			a.log.Warn("change events are not being delivered; retrying", "err", err, "in", backoff)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, maxBackoff)
		}
	}()
	return nil
}

// Close stops background work and waits for it to finish. Running jobs get a
// few seconds to finish; those that do not are handed back to the queue.
func (a *App) Close() { a.closeBackground(10 * time.Second) }

// closeBackground is Close with the time running jobs get. It runs once.
func (a *App) closeBackground(jobGrace time.Duration) {
	a.closeOnce.Do(func() {
		if a.Jobs != nil {
			ctx, cancel := context.WithTimeout(context.Background(), max(jobGrace, 0))
			a.Jobs.Stop(ctx)
			cancel()
		}
		if a.cancel != nil {
			a.cancel()
		}
		a.wg.Wait()
		if a.Realtime != nil {
			a.Realtime.Close()
		}
		for _, unsubscribe := range a.unsubscribe {
			unsubscribe()
		}
		if a.Outbound != nil {
			a.Outbound.Close()
		}
	})
}

// ownHosts are the hosts the server is reached at. Automations and webhooks
// may not call them: a call to the server itself could start the run that
// made it, again and again.
func ownHosts(cfg *kernel.Config) []string {
	var hosts []string
	for _, origin := range append([]string{cfg.PublicOrigin}, cfg.ExtraOrigins...) {
		if u, err := url.Parse(origin); err == nil && u.Hostname() != "" {
			hosts = append(hosts, u.Hostname())
		}
	}
	return hosts
}

// tuneJobs sets the fairness between kinds of job: what people wait for goes
// first, and bulk work keeps one worker free for the rest (docs/JOBS.md).
func tuneJobs(q *jobs.Queue) error {
	const urgent = 10
	for _, kind := range []string{mail.KindSend, "webhooks.fanout", "automations.schedule"} {
		if err := q.Tune(kind, urgent, 0); err != nil {
			return err
		}
	}
	for _, kind := range []string{"automations.run", "webhooks.deliver"} {
		if err := q.Tune(kind, 0, jobs.AllButOne); err != nil {
			return err
		}
	}
	return nil
}

// auditRetention is how long audit events are kept. An instance upgraded with
// events in its log keeps them forever until the operator sets
// DESKDB_AUDIT_RETENTION; a new one uses the default.
func auditRetention(ctx context.Context, opts Options) (time.Duration, error) {
	keep, legacy, err := auditchain.EffectiveRetention(ctx, opts.Pool, opts.Cfg.AuditRetention, opts.Cfg.AuditRetentionSet)
	if err != nil {
		return 0, fmt.Errorf("app: %w", err)
	}
	if legacy {
		opts.Log.Info("this instance was upgraded with audit events in its log: they are kept forever. Set DESKDB_AUDIT_RETENTION (for example 8760h) to prune them")
	}
	return keep, nil
}

// safetySlotsOf is how many safety snapshots may be written at once: one on
// the pi profile, whose memory and database connections are scarce.
func safetySlotsOf(p kernel.Profile) int {
	if p == kernel.ProfilePi {
		return 1
	}
	return 2
}
