package app

// M5 review S1: the work that needs the database owner role runs in a
// process of its own, `deskdb maintain`, which holds DESKDB_OWNER_DATABASE_URL.
// `deskdb serve` holds only the runtime role's URL. Both processes build the
// same app, so they register the same job kinds and schedules; each claims
// only its share of the kinds from the shared job table (jobs.SetClaimable).
// An admin's "run now" still enqueues from serve, and maintain picks the job
// up. docs/ARCHITECTURE.md section 6 describes the split.

import (
	"context"
	"slices"
	"time"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/auditchain"
	"github.com/Delogon/deskdb/internal/backup/backupops"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/pgconn"
	"github.com/Delogon/deskdb/internal/pgext"
)

// Process says which share of the background jobs a process runs.
type Process int

const (
	// ProcessAll runs every job: a single-role setup, whose server role may
	// do what the owner does, and tests.
	ProcessAll Process = iota
	// ProcessServe is `deskdb serve` in the role split: it leaves the
	// maintenance kinds to `deskdb maintain`.
	ProcessServe
	// ProcessMaintain is `deskdb maintain`: only the maintenance kinds, as
	// the owner role.
	ProcessMaintain
)

// maintainWorkers is how many jobs `deskdb maintain` runs at once. The drill,
// the reindex, and the last backup and the restore of an app database are
// long and run one of a kind; the rest is short and must not wait for them.
const maintainWorkers = 5

// MaintenanceKinds are the job kinds that need the owner role: the collation
// reindex (REINDEX needs the table owner), the restore drill (CREATE
// DATABASE), audit retention and the anchor with its signatures (functions
// only the owner may call, migration 0054), the PostgreSQL logins (CREATE
// ROLE), and the heartbeat that tells the scorecard that a process runs them.
func MaintenanceKinds() []string {
	return []string{
		admin.KindReindexCollation,
		backupops.KindDrill,
		auditchain.RetentionKind,
		auditchain.AnchorKind,
		admin.KindMaintainHeartbeat,

		partitionMaintainKind,

		pgext.KindEnsure,

		// PC01
		pgconn.KindApply, pgconn.KindCheck,

		// PC02

		// PC04
		pgconn.KindAppDB,

		// PC05
		pgconn.KindDumpLogin, pgconn.KindFinalBackup, pgconn.KindRestore,
	}
}

// ServeProcess is the share of `deskdb serve`, from what its role may do: a
// role that owns DeskDB's schema (or a superuser) does everything itself, as
// in a single-role setup; any other leaves the maintenance kinds to
// `deskdb maintain`.
func ServeProcess(st db.RoleStatus) Process {
	if st.Superuser || st.OwnsSchema {
		return ProcessAll
	}
	return ProcessServe
}

// wireMaintenance registers the heartbeat and limits what this process
// claims. It runs after every module registered its kinds.
func (a *App) wireMaintenance() error {
	beat := jobs.Register(a.Jobs, admin.KindMaintainHeartbeat, jobs.KindOptions{MaxAttempts: 1, Timeout: time.Minute},
		func(context.Context, jobs.Job[struct{}]) error { return nil })
	if err := beat.Every(admin.MaintainHeartbeatSchedule, admin.MaintainHeartbeatSpec, struct{}{}); err != nil {
		return err
	}
	kinds := MaintenanceKinds()
	switch a.process {
	case ProcessServe:
		a.Jobs.SetClaimable(func(kind string) bool { return !slices.Contains(kinds, kind) })
	case ProcessMaintain:
		a.Jobs.SetClaimable(func(kind string) bool { return slices.Contains(kinds, kind) })
	}
	return nil
}

// StartMaintenance is Start for `deskdb maintain`: it drops the scratch
// databases of drills that did not end and runs the maintenance jobs. Nothing
// else of the server starts (no listener, no realtime, no disk guard).
func (a *App) StartMaintenance(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	a.cancel = cancel
	a.startSQL(ctx)
	if err := a.Jobs.Start(ctx); err != nil {
		cancel()
		return err
	}
	a.startPgConn(ctx)
	a.watchNotifyQueue(ctx)
	a.startAppDatabases(ctx, a.log)
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		a.Backups.StartVerify(ctx, true)
	}()
	return nil
}

// runtimeURL is the runtime role's connection: what the restore drill runs an
// archive's SQL as, so that a planted archive gets no more rights than the
// server already has.
func runtimeURL(opts Options) string {
	if opts.RuntimeDatabaseURL != "" {
		return opts.RuntimeDatabaseURL
	}
	return opts.Cfg.DatabaseURL
}
