// Package app wires the modules together and owns their lifetime.
package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/advisor"
	"github.com/Delogon/deskdb/internal/ai"
	"github.com/Delogon/deskdb/internal/ai/nl"
	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/attachments"
	"github.com/Delogon/deskdb/internal/auditchain"
	"github.com/Delogon/deskdb/internal/auditlog"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/automations"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/backupops"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/bases"
	"github.com/Delogon/deskdb/internal/collation"
	"github.com/Delogon/deskdb/internal/comments"
	detecthealth "github.com/Delogon/deskdb/internal/detect/health"
	"github.com/Delogon/deskdb/internal/diskguard"
	"github.com/Delogon/deskdb/internal/embeddings"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/invites"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/largetable"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/mcp"
	"github.com/Delogon/deskdb/internal/metrics"
	"github.com/Delogon/deskdb/internal/notifications"
	"github.com/Delogon/deskdb/internal/oauth"
	"github.com/Delogon/deskdb/internal/outbound"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/overview"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/pages/templates"
	"github.com/Delogon/deskdb/internal/partition"
	"github.com/Delogon/deskdb/internal/permissions"
	"github.com/Delogon/deskdb/internal/pgconn"
	"github.com/Delogon/deskdb/internal/pgext"
	"github.com/Delogon/deskdb/internal/pitr"
	"github.com/Delogon/deskdb/internal/pqsign"
	"github.com/Delogon/deskdb/internal/quota"
	"github.com/Delogon/deskdb/internal/realtime"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/scrub"
	"github.com/Delogon/deskdb/internal/search"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/settings"
	"github.com/Delogon/deskdb/internal/snapshots"
	"github.com/Delogon/deskdb/internal/sqlaccess"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/timeseries/convert"
	"github.com/Delogon/deskdb/internal/timeseries/ingest"
	"github.com/Delogon/deskdb/internal/timeseries/manage"
	"github.com/Delogon/deskdb/internal/transfer"
	"github.com/Delogon/deskdb/internal/trash"
	"github.com/Delogon/deskdb/internal/traverse"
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

// App is the application: its modules and their background work. The modules
// are grouped by domain, in the order New builds them.
type App struct {
	cfg     *kernel.Config
	log     *slog.Logger
	pool    *pgxpool.Pool
	process Process
	tools   *pgtools.Tools
	engine  *backup.Engine

	// The modules are nil when only the API description is built.

	// Core data.
	Auth        *auth.Service
	Authz       *authz.Service
	Trash       *trash.Service
	Workspaces  *workspaces.Service
	Collations  *collation.Resolver
	Bases       *bases.Service
	Tables      *tables.Service
	Views       *views.Service
	Records     *records.Service
	Search      *search.Service
	Attachments *attachments.Service
	Transfer    *transfer.Service
	Overview    *overview.Service
	Permissions *permissions.Service
	FieldTypes  *fieldtypes.Registry
	Comments    *comments.Service
	Relay       *outbox.Relay
	Realtime    *realtime.Service

	// Messaging and integrations.
	Jobs *jobs.Queue
	Mail *mail.Service
	// Notifications is how other modules tell a user about something; see
	// notifications.Service.Notify.
	Notifications *notifications.Service
	Invites       *invites.Service
	Automations   *automations.Service
	Webhooks      *webhooks.Service
	// Outbound is the only HTTP client for calls to other servers.
	Outbound *outbound.Client

	// Administration and operations.
	Secrets *secrets.Keyring
	// Signing is the instance's hybrid signing key; nil without a secret key.
	Signing  *pqsign.Store
	Settings *settings.Store
	Quota    *quota.Service
	Admin    *admin.Service
	Metrics  *metrics.Metrics
	// Levels are the log levels that Ops changes.
	Levels *kernel.LogLevels
	Ops    *admin.Ops
	Alerts *alerts.Store
	// DiskGuard is the disk-full guard.
	DiskGuard       *diskguard.Guard
	AuditLog        *auditlog.Service
	AuditChain      *auditchain.Chain
	AuditChainAdmin *admin.AuditChain
	// Backups schedules and runs backups; BackupAdmin is its admin API.
	Backups *backupops.Scheduler
	// Destinations is where archives and PITR objects go, and with which key.
	Destinations *destinations.Store
	BackupAdmin  *admin.Backups
	Snapshots    *snapshots.Service
	// Scrub re-reads attachment files against their checksums.
	Scrub *scrub.Scrubber
	// Point-in-time recovery. PITRShipper is nil without a WAL spool.
	PITRShipper *pitr.Shipper
	PITRBase    *pitr.BaseBackups
	PITRAdmin   *admin.PITR
	// Heavy is the heavy lane (index builds, backfills, conversions).
	Heavy *jobs.Runner

	// Agents.
	MCP *mcp.Server
	// mcpLimits is built with accounts: the token list shows its counts.
	mcpLimits *mcp.Limits
	AI        *ai.Service
	AINL      *nl.Service
	OAuth     *oauth.Server
	SQL       *sqlaccess.Service

	// Data shapes: table health, indexes, partitions, time series, large
	// tables, search, conversion and retention.
	TableHealth *tablehealth.Service
	// AutomationSuggestions finds patterns in the record history (M8-P19).
	AutomationSuggestions *detecthealth.Automations
	Advisor               *advisor.Service
	Partitions            *partition.Engine
	Traverse              *traverse.Service
	PgExt                 *pgext.Service
	TimeSeries            *manage.Service
	LargeTable            *largetable.Service
	FullText              *search.FullText
	Embeddings            *embeddings.Service
	Ingest                *ingest.Service
	Retention             *manage.Retention
	Summaries             *manage.Summaries
	Convert               *convert.Service

	// PC01

	// PgConn makes and checks the PostgreSQL logins of people and other apps.
	PgConn *pgconn.Service

	// PC03

	// PgReads makes the read connections of members to a base.
	PgReads *pgconn.Reads

	// PC04

	// AppDatabases makes and drops the databases of other programs.
	AppDatabases *pgconn.AppDatabases

	// M8-P01

	// Pages stores the pages of bases.
	Pages *pages.Service
	// PageData answers with the data of a page's blocks.
	PageData *pages.DataService
	// PageTemplates makes pages from the built-in templates (M8-P13).
	PageTemplates *templates.Service

	// M8-P04

	pgextEnqueue func(ctx context.Context) error

	// Background work, started by Start and stopped by Close. closers hold
	// what Close releases: subscriptions, the recorders and the clients.
	closers   []func()
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	closeOnce sync.Once
}

// New builds the application and its modules. The groups are built in the
// order their dependencies need: messaging first (the queue), then core data,
// integrations, administration, backups and snapshots, data shapes and agents.
// Every module registers its job kinds on the queue here, before Start.
func New(opts Options) (*App, error) {
	a := &App{cfg: opts.Cfg, log: opts.Log, pool: opts.Pool, Metrics: metrics.New(), Levels: opts.Levels, process: opts.Process}
	if a.Levels == nil {
		a.Levels = kernel.NewLogLevels(slog.LevelInfo)
	}
	if opts.Pool == nil {
		return a, nil
	}
	// Each module logs under its own name, so its level can be set apart.
	rootLog := opts.Log
	opts.Log = kernel.Module(rootLog, "app")
	a.log = opts.Log
	module := func(name string) *slog.Logger {
		a.Levels.Register(name)
		return kernel.Module(rootLog, name)
	}
	a.Levels.Register("app")
	// The PostgreSQL client programs that backups, snapshots and PITR run.
	a.tools = pgtools.FromConfig(opts.Cfg)

	for _, step := range []func() error{
		func() error { return a.wireMessaging(opts, module) },
		func() error { return a.wireAccounts(opts, module) },
		func() error { return a.wireCore(opts, module) },
		func() error { return a.wireIntegrations(opts, module) },
		func() error { return a.wireAdmin(opts, module) },
		func() error { return a.wireBackups(opts, module) },
		func() error { return a.wirePITR(opts, a.tools, module("pitr")) },
		func() error { return a.wireSnapshots(opts) },
		func() error { return tuneJobs(a.Jobs) },
		a.wireMaintenance,
		func() error { return a.wireDataShapes(opts, module) },
		func() error { return a.wireAgents(opts, module) },
	} {
		if err := step(); err != nil {
			return nil, err
		}
	}
	a.wireMetrics(opts)
	return a, nil
}

// wireBackups builds the backup scheduler, the check of the attachment files
// and the admin panel's Backups section.
func (a *App) wireBackups(opts Options, module moduleLogger) error {
	var err error
	tools := a.tools
	a.engine = backup.NewEngine(opts.Pool, opts.Cfg, opts.Version, tools)
	a.engine.Log = module("backup")
	a.engine.Signer = a.signer()
	// A restore without pgvector pauses the embedding fields.
	a.engine.OnSideTablesSkipped = EmbeddingsRestoreHook
	destinations.DefineSettings(a.Settings)
	a.Destinations = destinations.New(destinations.Options{
		Pool: opts.Pool, Settings: a.Settings, Secrets: opts.Secrets, Env: opts.Cfg.Backup, DataDir: opts.Cfg.DataDir,
	})
	a.Backups, err = backupops.NewScheduler(backupops.SchedulerOptions{
		Pool: opts.Pool, Queue: a.Jobs, Settings: a.Settings, Destinations: a.Destinations, Alerts: a.Alerts,
		Metrics: a.Metrics, Log: module("backup"), Engine: a.engine,
		// M5-S06: read every copy back after a backup and run the weekly restore drill.
		Check: &backup.Checker{Tools: tools, OwnerURL: opts.Cfg.AdminDatabaseURL(), RestoreURL: runtimeURL(opts), Log: module("backup"), TrustedSigningKeys: a.trustedSigningKeys}, // M5-S15, M5 review S1
	})
	if err != nil {
		return err
	}
	// M5-S06: the nightly and monthly check of the attachment files.
	a.Scrub, err = scrub.New(scrub.Options{
		Pool: opts.Pool, Queue: a.Jobs, Files: a.Attachments, Alerts: a.Alerts, Metrics: a.Metrics, Log: module("scrub"),
	})
	if err != nil {
		return err
	}
	a.BackupAdmin = admin.NewBackups(opts.Pool, a.Backups, module("backup"))
	return nil
}

// wireMetrics connects the metrics to the pool, the queue, the live updates
// and the outbox.
func (a *App) wireMetrics(opts Options) {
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
	a.startSQL(ctx)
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
	if a.process != ProcessServe {
		a.watchNotifyQueue(ctx)
	}
	a.startPITR(ctx) // M5-S12

	a.startHeavy(ctx) // M7 heavy lane

	a.startAdvisor(ctx)

	a.startPgExt(ctx)

	a.startEmbeddings()

	a.startSummaries()

	a.startConvert(ctx)

	// The hub is the first subscriber of the relay. It hands events to the
	// clients that subscribe to what the events are about.
	a.closers = append(a.closers, a.Relay.Subscribe(a.Realtime.Deliver))
	// Webhooks keep the events they need and deliver them through the queue.
	a.closers = append(a.closers, a.Relay.SubscribeDurable(a.Webhooks.Collect))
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
		for _, closer := range a.closers {
			closer()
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
