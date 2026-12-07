package admin

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/fsinfo"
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
var diskSpace = defaultDiskSpace

func defaultDiskSpace(dir string) (free, total int64) {
	free, total, _, _ = fsinfo.Usage(dir)
	return free, total
}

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

	checks = append(checks, tableHealthChecks()...)

	checks = append(checks, aiChecks()...)

	checks = append(checks, agentChecks()...)

	checks = append(checks, sqlChecks()...)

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

			TitleDE: "Öffentliche Adresse nutzt HTTPS",
			WhyDE:   "Ohne HTTPS laufen Passwörter und Sitzungen im Klartext, und Browser verweigern sichere Cookies und HSTS.",
			FindingsDE: map[string]Finding{
				"no_origin":  plain("Die öffentliche Adresse ist nicht gesetzt."),
				"https":      format("%v nutzt HTTPS, daher sind Cookies „Secure“ und HSTS wird gesendet."),
				"local_http": format("%v ist unverschlüsseltes HTTP auf diesem Rechner, zum Ausprobieren in Ordnung, aber nicht für den Betrieb."),
				"http":       format("%v ist unverschlüsseltes HTTP: keine sicheren Cookies und kein HSTS."),
			},
		},
		{
			ID: "https_requests", Title: "Requests really arrive over HTTPS",
			Why: "If the proxy in front of DeskDB is not trusted, the server sees plain HTTP: wrong client addresses in the log and in rate limits, and no way to tell secure traffic.",
			Fix: ScorecardFix{Setting: "DESKDB_TRUSTED_PROXIES"}, Run: checkHTTPSRequests,

			TitleDE: "Anfragen kommen wirklich per HTTPS an",
			WhyDE:   "Wird dem Proxy vor DeskDB nicht vertraut, sieht der Server nur HTTP: falsche Client-Adressen im Protokoll und bei Ratenbegrenzungen.",
			FindingsDE: map[string]Finding{
				"offline":   plain("Nur ein laufender Server kann das beurteilen; öffnen Sie die Einrichtungsprüfung im Adminbereich."),
				"not_https": plain("Die öffentliche Adresse ist nicht HTTPS, siehe die erste Prüfung."),
				"https":     format("Seit dem Serverstart kamen %v Anfragen per HTTPS an."),
				"plain": func(a []any) string {
					hint := "Setzen Sie DESKDB_TRUSTED_PROXIES auf die Adresse Ihres Reverse-Proxys, damit dessen X-Forwarded-Proto beachtet wird."
					if trusted, _ := a[1].(bool); trusted {
						hint = "Ein vertrauenswürdiger Proxy ist eingerichtet, stellen Sie sicher, dass er X-Forwarded-Proto: https sendet."
					}
					return fmt.Sprintf("Alle %v Anfragen seit dem Serverstart kamen als unverschlüsseltes HTTP an. %s", a[0], hint)
				},
				"no_data": plain("Es wurde noch keine Anfrage gesehen."),
			},
		},
		{
			ID: "backups", Title: "Backups are scheduled and recent",
			Why: "A backup that is not made or not recent is the only protection against losing the data.",
			Fix: ScorecardFix{Section: "backups", Setting: "DESKDB_BACKUP_SCHEDULE"}, Run: checkBackups,

			TitleDE: "Backups sind geplant und aktuell",
			WhyDE:   "Ein fehlendes oder veraltetes Backup ist der einzige Schutz gegen Datenverlust.",
			FindingsDE: map[string]Finding{
				"none":            plain("Geplante Backups sind ausgeschaltet."),
				"none_yet":        format("Backups sind geplant (%v), aber noch keines ist gelaufen."),
				"never_succeeded": plain("Backups sind geplant, aber keines war erfolgreich."),
				"stale":           format("Das letzte erfolgreiche Backup war am %v, vor mehr als 2 Tagen."),
				"ok":              format("Das letzte erfolgreiche Backup war am %v."),
			},
		},
		{
			ID: "backup_tools", Title: "Backup tools",
			Why: "Backups and snapshots run pg_dump and pg_restore. Without them, or with a version older than the database, no backup can be made or restored.",
			Fix: ScorecardFix{Setting: "DESKDB_PG_DUMP"}, Run: checkBackupTools,

			TitleDE: "Backup-Werkzeuge",
			WhyDE:   "Backups und Snapshots nutzen pg_dump und pg_restore. Fehlen sie oder sind sie älter als die Datenbank, lässt sich kein Backup erstellen oder einspielen.",
			FindingsDE: map[string]Finding{
				"missing": plain("pg_dump oder pg_restore wurde nicht gefunden. Installieren Sie den PostgreSQL-Client (postgresql-client-19) oder setzen Sie DESKDB_PG_DUMP und DESKDB_PG_RESTORE (siehe INSTALL.md)."),
				"too_old": format("pg_dump ist Version %v, der PostgreSQL-Server aber Version %v. Installieren Sie einen mindestens ebenso neuen Client oder verweisen Sie DESKDB_PG_DUMP und DESKDB_PG_RESTORE darauf."),
				"error":   format("Die Backup-Werkzeuge lassen sich nicht ausführen: %v"),
				"ok":      format("pg_dump %v passt zu PostgreSQL %v."),
			},
		},
		{
			// M5-S03: the row keeps its ID (alert history and translations are keyed by it);
			// it now checks the recovery kit, which carries the secret key.
			ID: "secret_key", Title: "Recovery kit saved",
			Why: "Encrypted backups cannot be restored after a disk loss without the secret key and the recovery key. The kit holds both: download it, keep it offline, and confirm it.",
			Fix: ScorecardFix{Action: "download_recovery_kit"}, Run: checkRecoveryKit,

			TitleDE: "Wiederherstellungs-Kit gesichert",
			WhyDE:   "Verschlüsselte Backups lassen sich nach einem Festplattenverlust nur mit dem geheimen Schlüssel und dem Wiederherstellungsschlüssel einspielen. Das Kit enthält beide: herunterladen, offline aufbewahren und bestätigen.",
			FindingsDE: map[string]Finding{
				"unconfirmed": plain("Das Wiederherstellungs-Kit wurde noch nicht heruntergeladen und bestätigt. Öffnen Sie dazu die Checkliste im Admin-Bereich."),
				"ok":          format("Ein Admin hat am %v bestätigt, dass das Wiederherstellungs-Kit gesichert ist."),
			},
		},
		{
			ID: "email", Title: "E-mail works",
			Why: "Invitations, password resets and alerts need e-mail. A tested configuration is the only proof it works.",
			Fix: ScorecardFix{Section: "email", Setting: "DESKDB_SMTP_HOST"}, Run: checkEmail,

			TitleDE: "E-Mail funktioniert",
			WhyDE:   "Einladungen, Passwort-Rücksetzungen und Warnungen brauchen E-Mail. Ein erfolgreicher Test ist der einzige Beweis.",
			FindingsDE: map[string]Finding{
				"unset":    plain("Es ist kein SMTP-Server eingerichtet."),
				"untested": format("Der SMTP-Server %v ist eingerichtet, aber es wurde noch keine Testnachricht gesendet."),
				"failed":   format("Die letzte Testnachricht über %v ist fehlgeschlagen: %v"),
				"changed":  plain("Der SMTP-Server hat sich seit dem letzten erfolgreichen Test geändert, senden Sie einen neuen."),
				"ok":       format("Eine Testnachricht über %v war am %v erfolgreich."),
			},
		},
		{
			ID: "registration", Title: "Registration is not open to everyone",
			Why: "Anybody on the internet could open an account on an instance with open registration and no domain list.",
			Fix: ScorecardFix{Section: "registration", Setting: "DESKDB_REGISTRATION"}, Run: checkRegistration,

			TitleDE: "Registrierung ist nicht für jeden offen",
			WhyDE:   "Jeder im Internet könnte ein Konto anlegen, wenn die Registrierung ohne Domain-Liste offen ist.",
			FindingsDE: map[string]Finding{
				"open":           plain("Jeder kann ein Konto anlegen. Beschränken Sie die Registrierung auf Einladungen oder eine Liste von E-Mail-Domains."),
				"open_unlimited": plain("Jeder kann ein Konto anlegen und beliebig viele Arbeitsbereiche mit den Standardlimits erstellen. Beschränken Sie die Registrierung auf Einladungen oder E-Mail-Domains, oder setzen Sie quota.workspaces_per_user."),
				"no_domains":     plain("Die Registrierung ist auf eine Domain-Liste beschränkt, aber die Liste ist leer."),
				"domains":        format("Die Registrierung ist auf %v beschränkt."),
				"closed":         plain("Konten werden nur per Einladung angelegt."),
			},
		},
		{
			ID: "admins", Title: "At least two admins or a recovery path",
			Why: "With one admin who loses a password or a device, nobody can administer the instance.",
			Fix: ScorecardFix{Section: "users"}, Run: checkAdmins,

			TitleDE: "Mindestens zwei Admins oder ein Wiederherstellungsweg",
			WhyDE:   "Verliert der einzige Admin Passwort oder Gerät, kann niemand die Instanz verwalten.",
			FindingsDE: map[string]Finding{
				"two":      format("%v Admins können sich anmelden."),
				"recovery": plain("Ein Admin, und das Zurücksetzen des Passworts per E-Mail funktioniert als Wiederherstellungsweg."),
				"one":      format("Nur %v Admin und keine getestete E-Mail für ein Zurücksetzen des Passworts. Machen Sie eine zweite Person zum Admin."),
			},
		},
		{
			ID: "admin_2fa", Title: "Admins have a second factor",
			Why: "An admin account without a second factor is the most valuable target on the instance.",
			Fix: ScorecardFix{Section: "users"}, Run: checkAdmin2FA,

			TitleDE: "Admins haben einen zweiten Faktor",
			WhyDE:   "Ein Admin-Konto ohne zweiten Faktor ist das wertvollste Angriffsziel der Instanz.",
			FindingsDE: map[string]Finding{
				"ok":      plain("Jeder Admin hat einen zweiten Faktor."),
				"missing": format("%v von %v Admins haben weder eine Authentifizierungs-App noch einen Passkey."),
			},
		},
		{
			ID: "postgres", Title: "PostgreSQL is supported and sized",
			Why: "An unsupported version is untested, and too few connections make the server fail under load.",
			Fix: ScorecardFix{Setting: "max_connections"}, Run: checkPostgres,

			TitleDE: "PostgreSQL ist unterstützt und passend dimensioniert",
			WhyDE:   "Eine nicht unterstützte Version ist ungetestet, und zu wenige Verbindungen lassen den Server unter Last scheitern.",
			FindingsDE: map[string]Finding{
				"version": format("PostgreSQL %v ist älter als die unterstützte Version %v."),
				"connections": format("max_connections ist %v (%v reserviert), weniger als der Pool von %v plus %v Reserve für das Profil %v. " +
					"Führen Sie `deskdb config --postgres` aus, um Einstellungen vorgeschlagen zu bekommen."),
				"ok": format("PostgreSQL %v, max_connections %v."),
			},
		},
		{
			ID: "dead_jobs", Title: "No dead jobs older than a day",
			Why: "A dead job is work that gave up for good: an e-mail, a webhook or a backup that never happened.",
			Fix: ScorecardFix{Section: "jobs"}, Run: checkDeadJobs,

			TitleDE: "Keine toten Aufgaben älter als ein Tag",
			WhyDE:   "Eine tote Aufgabe hat endgültig aufgegeben: eine E-Mail, ein Webhook oder ein Backup, das nie stattfand.",
			FindingsDE: map[string]Finding{
				"dead": format("%v Aufgaben sind seit mehr als einem Tag tot."),
				"ok":   plain("Keine Aufgabe ist seit mehr als einem Tag tot."),
			},
		},
		{
			ID: "disk", Title: "Disk space for data and backups",
			Why: "A full disk stops the database, attachments and backups.",
			Fix: ScorecardFix{Section: "storage"}, Run: checkDisk,

			TitleDE: "Speicherplatz für Daten und Backups",
			WhyDE:   "Ein voller Datenträger stoppt Datenbank, Anhänge und Backups.",
			FindingsDE: map[string]Finding{
				"low": func(a []any) string {
					var parts []string
					for _, d := range disks(a) {
						parts = append(parts, fmt.Sprintf("%s (%s) hat %s%% frei", diskNameDE(d.Name), d.Path, decimal(d.Free*100, 1)))
					}
					return strings.Join(parts, "; ") + ", unter 10 %."
				},
				"unknown": plain("Der freie Speicherplatz kann auf diesem System nicht gelesen werden."),
				"ok": func(a []any) string {
					var parts []string
					for _, d := range disks(a) {
						parts = append(parts, fmt.Sprintf("%s %s %% frei", diskNameDE(d.Name), decimal(d.Free*100, 0)))
					}
					return strings.Join(parts, ", ") + "."
				},
			},
		},
		{
			ID: "updates", Title: "Server is the latest release",
			Why: "Releases carry security fixes. Update checks are off unless you enable them, because DeskDB sends no telemetry.",
			Fix: ScorecardFix{Action: "enable_update_check", Setting: KeyUpdateCheck}, Run: checkUpdates,

			TitleDE: "Server ist das neueste Release",
			WhyDE:   "Releases enthalten Sicherheitskorrekturen. Die Update-Prüfung ist aus, solange Sie sie nicht einschalten, denn DeskDB sendet keine Telemetrie.",
			FindingsDE: map[string]Finding{
				"off":      plain("Die Update-Prüfung ist nicht eingeschaltet, daher kontaktiert DeskDB GitHub nicht. Schalten Sie sie ein, um von neuen Releases zu erfahren."),
				"pending":  plain("Die Update-Prüfung ist eingeschaltet; die erste Prüfung ist noch nicht gelaufen."),
				"error":    format("Die letzte Update-Prüfung ist fehlgeschlagen: %v"),
				"dev":      format("Dies ist ein Entwicklungs-Build (%v); das neueste Release ist %v."),
				"outdated": format("Release %v ist verfügbar; dieser Server läuft mit %v."),
				"ok":       format("Dieser Server läuft mit %v, dem neuesten Release."),
			},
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
	schedule, _, err := destinations.New(destinations.Options{Pool: env.Pool, Settings: env.Settings, Now: env.now}).EffectiveSchedule(ctx)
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
	target, err := env.Settings.String(ctx, destinations.KeyTarget)
	if err != nil {
		return Result{}, err
	}
	if target == "local" {
		bdir, err := env.Settings.String(ctx, destinations.KeyLocalDir)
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
		free, total := diskSpace(fsinfo.NearestExisting(d.path))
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
