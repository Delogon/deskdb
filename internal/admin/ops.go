package admin

import (
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/admin/adminroute"
	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/diskguard"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/outbound"
	"github.com/Delogon/deskdb/internal/quota"
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/settings"
)

// Ops is the operations half of the admin API (#86, docs/OPERATIONS.md): log
// levels, failed jobs, e-mail settings, storage use and system information.
// Its routes are Operations and Guards of this package, like every admin
// route.
type Ops struct {
	pool    *pgxpool.Pool
	cfg     *kernel.Config
	levels  *kernel.LogLevels
	jobs    *jobs.Admin
	queue   *jobs.Queue
	mail    *mail.Service
	quota   *quota.Service
	secrets *secrets.Keyring
	store   *settings.Store
	version string
	started time.Time

	// #88 scorecard
	scorecard   *scorecard.Scorecard
	schemes     *httpx.SchemeStats
	fetchLatest UpdateFetcher
	// alerts is the instance alert store (M5-S05); nil in tests that do not need it.
	alerts *alerts.Store
	// disk is the disk-full guard (M5-S08); nil-safe.
	disk *diskguard.Guard
	// reindex is the job of the collation fix (M5-S10).
	reindex jobs.Kind[reindexArgs]
	// ownerURL is the owner role's connection URL, or empty (M5-S10).
	ownerURL string
	// maintainExpected: the owner's jobs run in `deskdb maintain` (M5
	// review S1), so the scorecard tick alerts when it is missing.
	maintainExpected bool
}

// OpsOptions are what NewOps needs.
type OpsOptions struct {
	Pool     *pgxpool.Pool
	Cfg      *kernel.Config
	Levels   *kernel.LogLevels
	Queue    *jobs.Queue
	Mail     *mail.Service
	Quota    *quota.Service
	Secrets  *secrets.Keyring
	Settings *settings.Store
	// Outbound makes the update check's one call (#88). Nil: no update check.
	Outbound *outbound.Client
	// Version is the release the server was built from.
	Version string
	// Alerts is the instance alert store (M5-S05): the scorecard's daily run
	// raises its alerts there, and the Alerts section reads it.
	Alerts *alerts.Store
	// DiskGuard is the disk-full guard (M5-S08).
	DiskGuard *diskguard.Guard
	// Scorecard is the setup scorecard with every module's checks (#88).
	// Nil: an empty one.
	Scorecard *scorecard.Scorecard
	// OwnerDatabaseURL, when set, is what the collation reindex job connects
	// with (M5-S10): changing indexes needs the table owner, which is not the
	// runtime role in the three-role setup (M5-S09). Wiring fills it from the
	// configuration's owner URL.
	OwnerDatabaseURL string
	// MaintainExpected is true when this server leaves the jobs that need the
	// owner role to `deskdb maintain` (M5 review S1): the reindex then runs
	// as the owner there, and the scorecard tick raises an alert while no
	// maintenance process runs.
	MaintainExpected bool
}

// NewOps creates the operations API and declares the e-mail settings on the
// settings store.
func NewOps(o OpsOptions) *Ops {
	if o.Scorecard == nil {
		o.Scorecard = scorecard.New()
	}
	DefineEmail(o.Settings)
	DefineScorecard(o.Settings) // #88
	ops := &Ops{
		pool: o.Pool, cfg: o.Cfg, levels: o.Levels, jobs: jobs.NewAdmin(o.Pool), queue: o.Queue,
		mail: o.Mail, quota: o.Quota, secrets: o.Secrets, store: o.Settings, version: o.Version,
		started: time.Now(), scorecard: o.Scorecard, alerts: o.Alerts, disk: o.DiskGuard,
		ownerURL:         o.OwnerDatabaseURL, // M5-S10
		maintainExpected: o.MaintainExpected, // M5 review S1
	}
	if o.Outbound != nil {
		ops.fetchLatest = githubFetcher(o.Outbound, o.Version)
	}
	if err := ops.registerScorecardJob(); err != nil {
		panic("admin: " + err.Error()) // a duplicate kind or a bad schedule: a programming error
	}
	if err := ops.registerReindexJob(); err != nil { // M5-S10
		panic("admin: " + err.Error())
	}
	return ops
}

// Register mounts the operations endpoints.
func (o *Ops) Register(srv *httpx.Server) {
	if o != nil { // nil while only the API description is built, without a database
		o.schemes = srv.Schemes() // #88
	}
	o.registerScorecard(srv)
	o.registerKit(srv)        // M5-S03
	o.registerAlerts(srv)     // M5-S05
	o.registerDisk(srv)       // M5-S08
	o.registerReindex(srv)    // M5-S10
	o.registerEncryption(srv) // M5-S15
	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/log-levels", "getAdminLogLevels",
			"The log level of the server and of each module, as it is now"),
		adminroute.Guard(o.getLogLevels))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPut, adminroute.Path+"/log-levels", "setAdminLogLevels",
			"Change the log level of the server or of single modules until the next restart"),
		adminroute.Guard(o.setLogLevels))

	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/jobs", "listAdminJobs",
			"Job counts by kind and state, and the failed and dead jobs with their error and attempts"),
		adminroute.Guard(o.listJobs))
	retry := adminroute.Operation(http.MethodPost, adminroute.Path+"/jobs/{jobId}/retry", "retryAdminJob",
		"Put a failed or dead job back in the queue with its attempts reset")
	retry.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, retry, adminroute.Guard(o.retryJob))
	discard := adminroute.Operation(http.MethodDelete, adminroute.Path+"/jobs/{jobId}", "discardAdminJob",
		"Remove a failed or dead job")
	discard.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, discard, adminroute.Guard(o.discardJob))

	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/email", "getAdminEmail",
			"The SMTP settings, whether the environment sets them, and whether a password is stored"),
		adminroute.Guard(o.getEmail))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPut, adminroute.Path+"/email", "updateAdminEmail",
			"Change the SMTP settings. The password is stored encrypted. Takes effect without a restart."),
		adminroute.Guard(o.updateEmail))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPost, adminroute.Path+"/email/test", "sendAdminTestEmail",
			"Send a test message to any address and report what the SMTP server answered"),
		adminroute.Guard(o.sendTestEmail))

	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/storage", "getAdminStorage",
			"Database size, data and attachments per workspace, and the largest bases"),
		adminroute.Guard(o.getStorage))
	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/system", "getAdminSystem",
			"Version, build, runtime, profile, uptime and the effective configuration with secrets masked"),
		adminroute.Guard(o.getSystem))
}

type jobInput struct {
	JobID uuid.UUID `path:"jobId"`
}
