package admin

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/settings"
)

// Thresholds of the built-in checks.
const (
	backupMaxAge  = 48 * time.Hour
	deadJobMaxAge = 24 * time.Hour
	// minFreeFraction is the free share of a disk below which the check fails.
	minFreeFraction = 0.10
)

// diskSpace reads a disk; tests replace it.
var diskSpace = backup.DiskSpace

// pass and res build a result. The values a finding mentions go in args, in
// the order the German sentence in scorecard_i18n.go expects them.
func pass(code, detail string, args ...any) (Result, error) {
	return Result{Status: StatusPass, Code: code, Detail: detail, Args: args}, nil
}

func res(status Status, code, detail string, args ...any) (Result, error) {
	return Result{Status: status, Code: code, Detail: detail, Args: args}, nil
}

// builtinChecks are the checks of the instance itself, in the order the
// scorecard shows them.
func builtinChecks() []Check {
	checks := coreChecks()
	// Checks of later items live in their own files (scorecard_checks_<topic>.go).
	checks = append(checks, databaseChecks()...)   // M5-S02
	checks = append(checks, filesystemChecks()...) // M5-S01
	checks = append(checks, backupChecks()...)     // M5-S04
	checks = append(checks, offsiteChecks()...)    // M5-S07
	checks = append(checks, rolesChecks()...)      // M5-S09
	checks = append(checks, verifyChecks()...)     // M5-S06
	checks = append(checks, tlsChecks()...)        // M5-S16
	checks = append(checks, pqChecks()...)         // M5-S15
	checks = append(checks, pitrChecks()...)       // M5-S12

	// M7 checks: one slot per item, add lines only under your own marker.
	// M7-D01
	checks = append(checks, tableHealthChecks()...)

	// M7-D06

	// M6 checks: one slot per item, add lines only under your own marker.
	// M6-A01

	// M6-A03

	// M6-A05
	checks = append(checks, aiChecks()...)

	// M6-A08

	// M6-A09
	checks = append(checks, agentChecks()...)

	// M6-A13

	// M6-A15
	checks = append(checks, sqlChecks()...)

	// M6-A19

	// M6-A21
	checks = append(checks, personalChecks()...)
	return checks
}

// coreChecks are the checks defined in this file.
func coreChecks() []Check {
	return []Check{
		{
			ID: "public_origin", Title: "Public address uses HTTPS",
			Why: "Without HTTPS, passwords and sessions travel in the clear and browsers refuse secure cookies and HSTS.",
			Fix: ScorecardFix{Setting: "DESKDB_PUBLIC_ORIGIN"}, Run: checkPublicOrigin,
		},
		{
			ID: "https_requests", Title: "Requests really arrive over HTTPS",
			Why: "If the proxy in front of DeskDB is not trusted, the server sees plain HTTP: wrong client addresses in the log and in rate limits, and no way to tell secure traffic.",
			Fix: ScorecardFix{Setting: "DESKDB_TRUSTED_PROXIES"}, Run: checkHTTPSRequests,
		},
		{
			ID: "backups", Title: "Backups are scheduled and recent",
			Why: "A backup that is not made or not recent is the only protection against losing the data.",
			Fix: ScorecardFix{Section: "backups", Setting: "DESKDB_BACKUP_SCHEDULE"}, Run: checkBackups,
		},
		{
			ID: "backup_tools", Title: "Backup tools",
			Why: "Backups and snapshots run pg_dump and pg_restore. Without them, or with a version older than the database, no backup can be made or restored.",
			Fix: ScorecardFix{Setting: "DESKDB_PG_DUMP"}, Run: checkBackupTools,
		},
		{
			// M5-S03: the row keeps its ID (alert history and translations are keyed by it);
			// it now checks the recovery kit, which carries the secret key.
			ID: "secret_key", Title: "Recovery kit saved",
			Why: "Encrypted backups cannot be restored after a disk loss without the secret key and the recovery key. The kit holds both: download it, keep it offline, and confirm it.",
			Fix: ScorecardFix{Action: "download_recovery_kit"}, Run: checkRecoveryKit,
		},
		{
			ID: "email", Title: "E-mail works",
			Why: "Invitations, password resets and alerts need e-mail. A tested configuration is the only proof it works.",
			Fix: ScorecardFix{Section: "email", Setting: "DESKDB_SMTP_HOST"}, Run: checkEmail,
		},
		{
			ID: "registration", Title: "Registration is not open to everyone",
			Why: "Anybody on the internet could open an account on an instance with open registration and no domain list.",
			Fix: ScorecardFix{Section: "registration", Setting: "DESKDB_REGISTRATION"}, Run: checkRegistration,
		},
		{
			ID: "admins", Title: "At least two admins or a recovery path",
			Why: "With one admin who loses a password or a device, nobody can administer the instance.",
			Fix: ScorecardFix{Section: "users"}, Run: checkAdmins,
		},
		{
			ID: "admin_2fa", Title: "Admins have a second factor",
			Why: "An admin account without a second factor is the most valuable target on the instance.",
			Fix: ScorecardFix{Section: "users"}, Run: checkAdmin2FA,
		},
		{
			ID: "postgres", Title: "PostgreSQL is supported and sized",
			Why: "An unsupported version is untested, and too few connections make the server fail under load.",
			Fix: ScorecardFix{Setting: "max_connections"}, Run: checkPostgres,
		},
		{
			ID: "dead_jobs", Title: "No dead jobs older than a day",
			Why: "A dead job is work that gave up for good: an e-mail, a webhook or a backup that never happened.",
			Fix: ScorecardFix{Section: "jobs"}, Run: checkDeadJobs,
		},
		{
			ID: "disk", Title: "Disk space for data and backups",
			Why: "A full disk stops the database, attachments and backups.",
			Fix: ScorecardFix{Section: "storage"}, Run: checkDisk,
		},
		{
			ID: "updates", Title: "Server is the latest release",
			Why: "Releases carry security fixes. Update checks are off unless you enable them, because DeskDB sends no telemetry.",
			Fix: ScorecardFix{Action: "enable_update_check", Setting: KeyUpdateCheck}, Run: checkUpdates,
		},
	}
}

func checkPublicOrigin(_ context.Context, env *CheckEnv) (Result, error) {
	origin := env.Cfg.PublicOrigin
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return res(StatusFailing, "no_origin", "The public address is not set.")
	}
	if u.Scheme == "https" {
		return pass("https", origin+" is HTTPS, so cookies are Secure and HSTS is sent.", origin)
	}
	host := u.Hostname()
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return res(StatusWarning, "local_http", origin+" is plain HTTP on this machine, fine for trying DeskDB out but not for production.", origin)
	}
	return res(StatusFailing, "http", origin+" is plain HTTP: no Secure cookies and no HSTS.", origin)
}

func checkHTTPSRequests(_ context.Context, env *CheckEnv) (Result, error) {
	if env.Schemes == nil {
		return res(StatusSkipped, "offline", "Only a running server can tell; open the setup scorecard in the admin panel.")
	}
	if !env.Cfg.SecureCookies {
		return res(StatusSkipped, "not_https", "The public address is not HTTPS, see the first check.")
	}
	s := env.Schemes.Snapshot()
	switch {
	case s.HTTPS > 0:
		return pass("https", fmt.Sprintf("%d requests arrived as HTTPS since the server started.", s.HTTPS), s.HTTPS)
	case s.HTTP > 0:
		hint := "Set DESKDB_TRUSTED_PROXIES to the address of your reverse proxy so that its X-Forwarded-Proto is honoured."
		if len(env.Cfg.TrustedProxies) > 0 {
			hint = "A trusted proxy is configured, so make sure it sends X-Forwarded-Proto: https."
		}
		return res(StatusFailing, "plain", fmt.Sprintf("All %d requests since the server started arrived as plain HTTP. %s", s.HTTP, hint), s.HTTP, len(env.Cfg.TrustedProxies) > 0)
	}
	return res(StatusWarning, "no_data", "No request has been seen yet.")
}

func checkBackups(ctx context.Context, env *CheckEnv) (Result, error) {
	// M5-S04: a schedule that was never set is the default (daily); only an
	// explicit "off" (an empty schedule that was saved or set by the
	// environment) fails here.
	schedule, _, err := backup.EffectiveSchedule(ctx, env.Settings, env.Pool, env.now(), time.Local)
	if err != nil {
		return Result{}, err
	}
	if schedule == "" {
		return res(StatusFailing, "none", "Scheduled backups are switched off.")
	}
	var finished *time.Time
	var anyRun bool
	err = env.Pool.QueryRow(ctx, `
		SELECT max(finished_at) FILTER (WHERE status = 'succeeded'), count(*) > 0 FROM deskdb.backup_runs`).Scan(&finished, &anyRun)
	if err != nil {
		return Result{}, fmt.Errorf("read backup runs: %w", err)
	}
	switch {
	case finished == nil && !anyRun:
		return res(StatusWarning, "none_yet", "Backups are scheduled ("+schedule+") but none has run yet.", schedule)
	case finished == nil:
		return res(StatusFailing, "never_succeeded", "Backups are scheduled but none has succeeded.")
	case env.now().Sub(*finished) > backupMaxAge:
		return res(StatusFailing, "stale", "The last successful backup was on "+finished.UTC().Format("2006-01-02 15:04 UTC")+", more than 2 days ago.", finished.UTC().Format("2006-01-02 15:04 UTC"))
	}
	return pass("ok", "The last successful backup was on "+finished.UTC().Format("2006-01-02 15:04 UTC")+".", finished.UTC().Format("2006-01-02 15:04 UTC"))
}

func checkRecoveryKit(ctx context.Context, env *CheckEnv) (Result, error) {
	st, err := recovery.Status(ctx, env.Pool)
	if errors.Is(err, recovery.ErrNoKey) {
		return res(StatusFailing, "unconfirmed", "The recovery kit has not been downloaded and confirmed. Open the admin panel's scorecard to get it.")
	}
	if err != nil {
		return Result{}, err
	}
	if !st.Confirmed {
		return res(StatusFailing, "unconfirmed", "The recovery kit has not been downloaded and confirmed. Open the admin panel's scorecard to get it.")
	}
	return pass("ok", "An admin confirmed that the recovery kit was saved on "+st.ConfirmedAt.UTC().Format("2006-01-02")+".", st.ConfirmedAt.UTC().Format("2006-01-02"))
}

func checkEmail(ctx context.Context, env *CheckEnv) (Result, error) {
	host := env.Cfg.SMTP.Host
	if !env.Cfg.SMTP.Configured() {
		var err error
		if host, err = env.Settings.String(ctx, KeyMailHost); err != nil {
			return Result{}, err
		}
	}
	if host == "" {
		return res(StatusWarning, "unset", "No SMTP server is configured.")
	}
	var st emailTestState
	found, err := readState(ctx, env.Pool, stateEmailTest, &st)
	if err != nil {
		return Result{}, err
	}
	switch {
	case !found:
		return res(StatusWarning, "untested", "SMTP server "+host+" is configured, but no test message has been sent.", host)
	case !st.OK:
		return res(StatusFailing, "failed", "The last test message through "+st.Host+" failed: "+st.Error, st.Host, st.Error)
	case st.Host != host:
		return res(StatusWarning, "changed", "The SMTP server changed since the last successful test, send a new one.")
	}
	return pass("ok", "A test message through "+host+" succeeded on "+st.At.UTC().Format("2006-01-02 15:04 UTC")+".", host, st.At.UTC().Format("2006-01-02 15:04 UTC"))
}

func checkRegistration(ctx context.Context, env *CheckEnv) (Result, error) {
	mode, domains, err := env.Settings.Registration(ctx)
	if err != nil {
		return Result{}, err
	}
	switch {
	case mode == settings.RegistrationOpen:
		perUser, err := env.Settings.Int(ctx, settings.KeyQuotaWorkspacesPerUser)
		if err != nil {
			return Result{}, err
		}
		if perUser <= 0 {
			return res(StatusFailing, "open_unlimited", "Anybody can open an account, and each person may create any number of workspaces, each with the default quotas. Restrict registration to invitations or to a list of e-mail domains, or set quota.workspaces_per_user.")
		}
		return res(StatusFailing, "open", "Anybody can open an account. Restrict it to invitations or to a list of e-mail domains.")
	case mode == settings.RegistrationDomains && len(domains) == 0:
		return res(StatusWarning, "no_domains", "Registration is limited to a domain list, but the list is empty.")
	case mode == settings.RegistrationDomains:
		return pass("domains", "Registration is limited to "+strings.Join(domains, ", ")+".", strings.Join(domains, ", "))
	}
	return pass("closed", "Accounts are opened by invitation only.")
}

// adminCounts returns the active admins and how many of them have no second
// factor: neither a confirmed authenticator app nor a passkey.
func adminCounts(ctx context.Context, env *CheckEnv) (admins, without int, err error) {
	err = env.Pool.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE NOT EXISTS (
				SELECT 1 FROM deskdb.user_totp t WHERE t.user_id = u.id AND t.confirmed_at IS NOT NULL)
			AND NOT EXISTS (SELECT 1 FROM deskdb.user_passkeys p WHERE p.user_id = u.id))
		FROM deskdb.users u WHERE u.is_admin AND u.disabled_at IS NULL`).Scan(&admins, &without)
	if err != nil {
		err = fmt.Errorf("count admins: %w", err)
	}
	return admins, without, err
}

func checkAdmins(ctx context.Context, env *CheckEnv) (Result, error) {
	n, _, err := adminCounts(ctx, env)
	if err != nil {
		return Result{}, err
	}
	if n >= 2 {
		return pass("two", strconv.Itoa(n)+" admins can sign in.", n)
	}
	// A working, tested mail server is the recovery path: a password reset
	// reaches the one admin.
	var st emailTestState
	found, err := readState(ctx, env.Pool, stateEmailTest, &st)
	if err != nil {
		return Result{}, err
	}
	if found && st.OK && st.Host != "" {
		return pass("recovery", "One admin, and password reset by e-mail works as the recovery path.")
	}
	return res(StatusWarning, "one", fmt.Sprintf("Only %d admin, and no tested e-mail for a password reset. Make a second person an admin.", n), n)
}

func checkAdmin2FA(ctx context.Context, env *CheckEnv) (Result, error) {
	n, without, err := adminCounts(ctx, env)
	if err != nil {
		return Result{}, err
	}
	if without == 0 {
		return pass("ok", "Every admin has a second factor.")
	}
	return res(StatusWarning, "missing", fmt.Sprintf("%d of %d admins have no authenticator app or passkey.", without, n), without, n)
}

// backupTools builds the client programs of a configuration.
func backupTools(cfg *kernel.Config) *pgtools.Tools {
	return &pgtools.Tools{PgDump: cfg.PgDump, PgRestore: cfg.PgRestore, DatabaseURL: cfg.DatabaseURL}
}

func checkBackupTools(ctx context.Context, env *CheckEnv) (Result, error) {
	var num int
	if err := env.Pool.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&num); err != nil {
		return Result{}, fmt.Errorf("read the server version: %w", err)
	}
	info, err := backupTools(env.Cfg).CheckAgainst(ctx, num/10000)
	switch {
	case errors.Is(err, pgtools.ErrNotFound):
		return res(StatusFailing, "missing", err.Error())
	case errors.Is(err, pgtools.ErrTooOld):
		return res(StatusFailing, "too_old", err.Error(), info.ClientMajor, info.ServerMajor)
	case err != nil:
		return res(StatusFailing, "error", "The backup tools cannot be run: "+err.Error(), err.Error())
	}
	return pass("ok", fmt.Sprintf("pg_dump %d works with PostgreSQL %d.", info.ClientMajor, info.ServerMajor), info.ClientMajor, info.ServerMajor)
}

func checkPostgres(ctx context.Context, env *CheckEnv) (Result, error) {
	var num, maxConns, reserved int
	var version string
	err := env.Pool.QueryRow(ctx, `SELECT current_setting('server_version_num')::int, current_setting('server_version'),
		current_setting('max_connections')::int, current_setting('superuser_reserved_connections')::int`).Scan(&num, &version, &maxConns, &reserved)
	if err != nil {
		return Result{}, fmt.Errorf("read postgres settings: %w", err)
	}
	if num < db.MinServerVersionNum {
		return res(StatusFailing, "version", fmt.Sprintf("PostgreSQL %s is older than the supported %d.", version, db.MinServerVersionNum/10000), version, db.MinServerVersionNum/10000)
	}
	need := int(env.Cfg.Limits.DBPoolSize) + kernel.ConnectionHeadroom
	if maxConns-reserved < need {
		return res(StatusWarning, "connections", fmt.Sprintf(
			"max_connections is %d (%d reserved), below the pool of %d plus %d spare for the %s profile. Run `deskdb config --postgres` for suggested settings.",
			maxConns, reserved, env.Cfg.Limits.DBPoolSize, kernel.ConnectionHeadroom, env.Cfg.Profile),
			maxConns, reserved, env.Cfg.Limits.DBPoolSize, kernel.ConnectionHeadroom, env.Cfg.Profile)
	}
	return pass("ok", fmt.Sprintf("PostgreSQL %s, max_connections %d.", version, maxConns), version, maxConns)
}

func checkDeadJobs(ctx context.Context, env *CheckEnv) (Result, error) {
	cutoff := env.now().Add(-deadJobMaxAge)
	var n int
	err := env.Pool.QueryRow(ctx, `
		SELECT count(*) FROM deskdb.jobs WHERE state = 'dead' AND COALESCE(finished_at, run_at) < $1`, cutoff).Scan(&n)
	if err != nil {
		return Result{}, fmt.Errorf("count dead jobs: %w", err)
	}
	if n > 0 {
		return res(StatusFailing, "dead", fmt.Sprintf("%d jobs have been dead for more than a day.", n), n)
	}
	return pass("ok", "No job has been dead for more than a day.")
}

func checkDisk(ctx context.Context, env *CheckEnv) (Result, error) {
	type dir struct{ name, path string }
	dirs := []dir{{"data", env.Cfg.DataDir}}
	target, err := env.Settings.String(ctx, backup.KeyTarget)
	if err != nil {
		return Result{}, err
	}
	if target == "local" {
		bdir, err := env.Settings.String(ctx, backup.KeyLocalDir)
		if err != nil {
			return Result{}, err
		}
		if bdir == "" {
			bdir = filepath.Join(env.Cfg.DataDir, "backups")
		}
		dirs = append(dirs, dir{"backups", bdir})
	}
	var low, known []string
	var lowDisks, knownDisks []diskShare
	for _, d := range dirs {
		if d.path == "" {
			continue
		}
		free, total := diskSpace(nearestExisting(d.path))
		if free < 0 || total <= 0 {
			continue
		}
		share := float64(free) / float64(total)
		known = append(known, fmt.Sprintf("%s %.0f%% free", d.name, share*100))
		knownDisks = append(knownDisks, diskShare{d.name, d.path, share})
		if share < minFreeFraction {
			low = append(low, fmt.Sprintf("%s (%s) has %.1f%% free", d.name, d.path, share*100))
			lowDisks = append(lowDisks, diskShare{d.name, d.path, share})
		}
	}
	switch {
	case len(low) > 0:
		return res(StatusFailing, "low", strings.Join(low, "; ")+", below 10%.", lowDisks)
	case len(known) == 0:
		return res(StatusSkipped, "unknown", "The free disk space cannot be read on this system.")
	}
	return pass("ok", strings.Join(known, ", ")+".", knownDisks)
}

// diskShare is one disk a finding names, for the translated sentence.
type diskShare struct {
	Name, Path string
	Free       float64
}

// nearestExisting is the closest parent of path that exists, so that a backup
// directory not created yet still names its disk.
func nearestExisting(path string) string {
	for p := path; ; p = filepath.Dir(p) {
		if _, err := os.Stat(p); err == nil || filepath.Dir(p) == p {
			return p
		}
	}
}

func checkUpdates(ctx context.Context, env *CheckEnv) (Result, error) {
	on, err := env.Settings.Bool(ctx, KeyUpdateCheck)
	if err != nil {
		return Result{}, err
	}
	if !on {
		return res(StatusSkipped, "off", "Update checks are not enabled, so DeskDB does not contact GitHub. Enable them to learn about new releases.")
	}
	var st updateState
	found, err := readState(ctx, env.Pool, stateUpdate, &st)
	if err != nil {
		return Result{}, err
	}
	switch {
	case !found || (st.Latest == "" && st.Error == ""):
		return res(StatusWarning, "pending", "Update checks are on; the first check has not run yet.")
	case st.Error != "":
		return res(StatusWarning, "error", "The last update check failed: "+st.Error, st.Error)
	case !validRelease(env.Version):
		return res(StatusSkipped, "dev", "This is a development build ("+env.Version+"); the latest release is "+st.Latest+".", env.Version, st.Latest)
	case newerRelease(st.Latest, env.Version):
		return res(StatusWarning, "outdated", "Release "+st.Latest+" is available; this server runs "+env.Version+".", st.Latest, env.Version)
	}
	return pass("ok", "This server runs "+env.Version+", the latest release.", env.Version)
}
