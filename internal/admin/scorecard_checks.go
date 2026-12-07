package admin

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/backup/destinations"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/fsinfo"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/settings"
)

// Thresholds of the built-in checks.
const (
	// minFreeFraction is the free share of a disk below which the check fails.
	minFreeFraction = 0.10
)

// diskSpace reads a disk; tests replace it.
var diskSpace = defaultDiskSpace

func defaultDiskSpace(dir string) (free, total int64) {
	free, total, _, _ = fsinfo.Usage(dir)
	return free, total
}

// EntryChecks are the rows "public_origin" and "https_requests": how
// requests reach the server.
func EntryChecks() []scorecard.Check {
	return []scorecard.Check{
		{
			ID: "public_origin", Title: "Public address uses HTTPS",
			Why: "Without HTTPS, passwords and sessions travel in the clear and browsers refuse secure cookies and HSTS.",
			Fix: scorecard.ScorecardFix{Setting: "DESKDB_PUBLIC_ORIGIN"}, Run: checkPublicOrigin,

			TitleDE: "Öffentliche Adresse nutzt HTTPS",
			WhyDE:   "Ohne HTTPS laufen Passwörter und Sitzungen im Klartext, und Browser verweigern sichere Cookies und HSTS.",
			FindingsDE: map[string]scorecard.Finding{
				"no_origin":  scorecard.Plain("Die öffentliche Adresse ist nicht gesetzt."),
				"https":      scorecard.Format("%v nutzt HTTPS, daher sind Cookies „Secure“ und HSTS wird gesendet."),
				"local_http": scorecard.Format("%v ist unverschlüsseltes HTTP auf diesem Rechner, zum Ausprobieren in Ordnung, aber nicht für den Betrieb."),
				"http":       scorecard.Format("%v ist unverschlüsseltes HTTP: keine sicheren Cookies und kein HSTS."),
			},
		}, {
			ID: "https_requests", Title: "Requests really arrive over HTTPS",
			Why: "If the proxy in front of DeskDB is not trusted, the server sees plain HTTP: wrong client addresses in the log and in rate limits, and no way to tell secure traffic.",
			Fix: scorecard.ScorecardFix{Setting: "DESKDB_TRUSTED_PROXIES"}, Run: checkHTTPSRequests,

			TitleDE: "Anfragen kommen wirklich per HTTPS an",
			WhyDE:   "Wird dem Proxy vor DeskDB nicht vertraut, sieht der Server nur HTTP: falsche Client-Adressen im Protokoll und bei Ratenbegrenzungen.",
			FindingsDE: map[string]scorecard.Finding{
				"offline":   scorecard.Plain("Nur ein laufender Server kann das beurteilen; öffnen Sie die Einrichtungsprüfung im Adminbereich."),
				"not_https": scorecard.Plain("Die öffentliche Adresse ist nicht HTTPS, siehe die erste Prüfung."),
				"https":     scorecard.Format("Seit dem Serverstart kamen %v Anfragen per HTTPS an."),
				"plain": func(a []any) string {
					hint := "Setzen Sie DESKDB_TRUSTED_PROXIES auf die Adresse Ihres Reverse-Proxys, damit dessen X-Forwarded-Proto beachtet wird."
					if trusted, _ := a[1].(bool); trusted {
						hint = "Ein vertrauenswürdiger Proxy ist eingerichtet, stellen Sie sicher, dass er X-Forwarded-Proto: https sendet."
					}
					return fmt.Sprintf("Alle %v Anfragen seit dem Serverstart kamen als unverschlüsseltes HTTP an. %s", a[0], hint)
				},
				"no_data": scorecard.Plain("Es wurde noch keine Anfrage gesehen."),
			},
		},
	}
}

// AccessChecks are the rows "secret_key", "email", "registration" and
// "admins": how the instance is recovered and who may get in.
func AccessChecks() []scorecard.Check {
	return []scorecard.Check{
		{
			// M5-S03: the row keeps its ID (alert history and translations are keyed by it);
			// it now checks the recovery kit, which carries the secret key.
			ID: "secret_key", Title: "Recovery kit saved",
			Why: "Encrypted backups cannot be restored after a disk loss without the secret key and the recovery key. The kit holds both: download it, keep it offline, and confirm it.",
			Fix: scorecard.ScorecardFix{Action: "download_recovery_kit"}, Run: checkRecoveryKit,

			TitleDE: "Wiederherstellungs-Kit gesichert",
			WhyDE:   "Verschlüsselte Backups lassen sich nach einem Festplattenverlust nur mit dem geheimen Schlüssel und dem Wiederherstellungsschlüssel einspielen. Das Kit enthält beide: herunterladen, offline aufbewahren und bestätigen.",
			FindingsDE: map[string]scorecard.Finding{
				"unconfirmed": scorecard.Plain("Das Wiederherstellungs-Kit wurde noch nicht heruntergeladen und bestätigt. Öffnen Sie dazu die Checkliste im Admin-Bereich."),
				"ok":          scorecard.Format("Ein Admin hat am %v bestätigt, dass das Wiederherstellungs-Kit gesichert ist."),
			},
		}, {
			ID: "email", Title: "E-mail works",
			Why: "Invitations, password resets and alerts need e-mail. A tested configuration is the only proof it works.",
			Fix: scorecard.ScorecardFix{Section: "email", Setting: "DESKDB_SMTP_HOST"}, Run: checkEmail,

			TitleDE: "E-Mail funktioniert",
			WhyDE:   "Einladungen, Passwort-Rücksetzungen und Warnungen brauchen E-Mail. Ein erfolgreicher Test ist der einzige Beweis.",
			FindingsDE: map[string]scorecard.Finding{
				"unset":    scorecard.Plain("Es ist kein SMTP-Server eingerichtet."),
				"untested": scorecard.Format("Der SMTP-Server %v ist eingerichtet, aber es wurde noch keine Testnachricht gesendet."),
				"failed":   scorecard.Format("Die letzte Testnachricht über %v ist fehlgeschlagen: %v"),
				"changed":  scorecard.Plain("Der SMTP-Server hat sich seit dem letzten erfolgreichen Test geändert, senden Sie einen neuen."),
				"ok":       scorecard.Format("Eine Testnachricht über %v war am %v erfolgreich."),
			},
		}, {
			ID: "registration", Title: "Registration is not open to everyone",
			Why: "Anybody on the internet could open an account on an instance with open registration and no domain list.",
			Fix: scorecard.ScorecardFix{Section: "registration", Setting: "DESKDB_REGISTRATION"}, Run: checkRegistration,

			TitleDE: "Registrierung ist nicht für jeden offen",
			WhyDE:   "Jeder im Internet könnte ein Konto anlegen, wenn die Registrierung ohne Domain-Liste offen ist.",
			FindingsDE: map[string]scorecard.Finding{
				"open":           scorecard.Plain("Jeder kann ein Konto anlegen. Beschränken Sie die Registrierung auf Einladungen oder eine Liste von E-Mail-Domains."),
				"open_unlimited": scorecard.Plain("Jeder kann ein Konto anlegen und beliebig viele Arbeitsbereiche mit den Standardlimits erstellen. Beschränken Sie die Registrierung auf Einladungen oder E-Mail-Domains, oder setzen Sie quota.workspaces_per_user."),
				"no_domains":     scorecard.Plain("Die Registrierung ist auf eine Domain-Liste beschränkt, aber die Liste ist leer."),
				"domains":        scorecard.Format("Die Registrierung ist auf %v beschränkt."),
				"closed":         scorecard.Plain("Konten werden nur per Einladung angelegt."),
			},
		}, {
			ID: "admins", Title: "At least two admins or a recovery path",
			Why: "With one admin who loses a password or a device, nobody can administer the instance.",
			Fix: scorecard.ScorecardFix{Section: "users"}, Run: checkAdmins,

			TitleDE: "Mindestens zwei Admins oder ein Wiederherstellungsweg",
			WhyDE:   "Verliert der einzige Admin Passwort oder Gerät, kann niemand die Instanz verwalten.",
			FindingsDE: map[string]scorecard.Finding{
				"two":      scorecard.Format("%v Admins können sich anmelden."),
				"recovery": scorecard.Plain("Ein Admin, und das Zurücksetzen des Passworts per E-Mail funktioniert als Wiederherstellungsweg."),
				"one":      scorecard.Format("Nur %v Admin und keine getestete E-Mail für ein Zurücksetzen des Passworts. Machen Sie eine zweite Person zum Admin."),
			},
		},
	}
}

// PostgresChecks is the row "postgres".
func PostgresChecks() []scorecard.Check {
	return []scorecard.Check{
		{
			ID: "postgres", Title: "PostgreSQL is supported and sized",
			Why: "An unsupported version is untested, and too few connections make the server fail under load.",
			Fix: scorecard.ScorecardFix{Setting: "max_connections"}, Run: checkPostgres,

			TitleDE: "PostgreSQL ist unterstützt und passend dimensioniert",
			WhyDE:   "Eine nicht unterstützte Version ist ungetestet, und zu wenige Verbindungen lassen den Server unter Last scheitern.",
			FindingsDE: map[string]scorecard.Finding{
				"version": scorecard.Format("PostgreSQL %v ist älter als die unterstützte Version %v."),
				"connections": scorecard.Format("max_connections ist %v (%v reserviert), weniger als der Pool von %v plus %v Reserve für das Profil %v. " +
					"Führen Sie `deskdb config --postgres` aus, um Einstellungen vorgeschlagen zu bekommen."),
				"ok": scorecard.Format("PostgreSQL %v, max_connections %v."),
			},
		},
	}
}

// ServerChecks are the rows "disk" and "updates".
func ServerChecks() []scorecard.Check {
	return []scorecard.Check{
		{
			ID: "disk", Title: "Disk space for data and backups",
			Why: "A full disk stops the database, attachments and backups.",
			Fix: scorecard.ScorecardFix{Section: "storage"}, Run: checkDisk,

			TitleDE: "Speicherplatz für Daten und Backups",
			WhyDE:   "Ein voller Datenträger stoppt Datenbank, Anhänge und Backups.",
			FindingsDE: map[string]scorecard.Finding{
				"low": func(a []any) string {
					var parts []string
					for _, d := range disks(a) {
						parts = append(parts, fmt.Sprintf("%s (%s) hat %s%% frei", diskNameDE(d.Name), d.Path, scorecard.Decimal(d.Free*100, 1)))
					}
					return strings.Join(parts, "; ") + ", unter 10 %."
				},
				"unknown": scorecard.Plain("Der freie Speicherplatz kann auf diesem System nicht gelesen werden."),
				"ok": func(a []any) string {
					var parts []string
					for _, d := range disks(a) {
						parts = append(parts, fmt.Sprintf("%s %s %% frei", diskNameDE(d.Name), scorecard.Decimal(d.Free*100, 0)))
					}
					return strings.Join(parts, ", ") + "."
				},
			},
		}, {
			ID: "updates", Title: "Server is the latest release",
			Why: "Releases carry security fixes. Update checks are off unless you enable them, because DeskDB sends no telemetry.",
			Fix: scorecard.ScorecardFix{Action: "enable_update_check", Setting: KeyUpdateCheck}, Run: checkUpdates,

			TitleDE: "Server ist das neueste Release",
			WhyDE:   "Releases enthalten Sicherheitskorrekturen. Die Update-Prüfung ist aus, solange Sie sie nicht einschalten, denn DeskDB sendet keine Telemetrie.",
			FindingsDE: map[string]scorecard.Finding{
				"off":      scorecard.Plain("Die Update-Prüfung ist nicht eingeschaltet, daher kontaktiert DeskDB GitHub nicht. Schalten Sie sie ein, um von neuen Releases zu erfahren."),
				"pending":  scorecard.Plain("Die Update-Prüfung ist eingeschaltet; die erste Prüfung ist noch nicht gelaufen."),
				"error":    scorecard.Format("Die letzte Update-Prüfung ist fehlgeschlagen: %v"),
				"dev":      scorecard.Format("Dies ist ein Entwicklungs-Build (%v); das neueste Release ist %v."),
				"outdated": scorecard.Format("Release %v ist verfügbar; dieser Server läuft mit %v."),
				"ok":       scorecard.Format("Dieser Server läuft mit %v, dem neuesten Release."),
			},
		},
	}
}

func checkPublicOrigin(_ context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	origin := env.Cfg.PublicOrigin
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return scorecard.Found(scorecard.StatusFailing, "no_origin", "The public address is not set.")
	}
	if u.Scheme == "https" {
		return scorecard.Pass("https", origin+" is HTTPS, so cookies are Secure and HSTS is sent.", origin)
	}
	host := u.Hostname()
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return scorecard.Found(scorecard.StatusWarning, "local_http", origin+" is plain HTTP on this machine, fine for trying DeskDB out but not for production.", origin)
	}
	return scorecard.Found(scorecard.StatusFailing, "http", origin+" is plain HTTP: no Secure cookies and no HSTS.", origin)
}

func checkHTTPSRequests(_ context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	if env.Schemes == nil {
		return scorecard.Found(scorecard.StatusSkipped, "offline", "Only a running server can tell; open the setup scorecard in the admin panel.")
	}
	if !env.Cfg.SecureCookies {
		return scorecard.Found(scorecard.StatusSkipped, "not_https", "The public address is not HTTPS, see the first check.")
	}
	s := env.Schemes.Snapshot()
	switch {
	case s.HTTPS > 0:
		return scorecard.Pass("https", fmt.Sprintf("%d requests arrived as HTTPS since the server started.", s.HTTPS), s.HTTPS)
	case s.HTTP > 0:
		hint := "Set DESKDB_TRUSTED_PROXIES to the address of your reverse proxy so that its X-Forwarded-Proto is honoured."
		if len(env.Cfg.TrustedProxies) > 0 {
			hint = "A trusted proxy is configured, so make sure it sends X-Forwarded-Proto: https."
		}
		return scorecard.Found(scorecard.StatusFailing, "plain", fmt.Sprintf("All %d requests since the server started arrived as plain HTTP. %s", s.HTTP, hint), s.HTTP, len(env.Cfg.TrustedProxies) > 0)
	}
	return scorecard.Found(scorecard.StatusWarning, "no_data", "No request has been seen yet.")
}

func checkRecoveryKit(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	st, err := recovery.Status(ctx, env.Pool)
	if errors.Is(err, recovery.ErrNoKey) {
		return scorecard.Found(scorecard.StatusFailing, "unconfirmed", "The recovery kit has not been downloaded and confirmed. Open the admin panel's scorecard to get it.")
	}
	if err != nil {
		return scorecard.Result{}, err
	}
	if !st.Confirmed {
		return scorecard.Found(scorecard.StatusFailing, "unconfirmed", "The recovery kit has not been downloaded and confirmed. Open the admin panel's scorecard to get it.")
	}
	return scorecard.Pass("ok", "An admin confirmed that the recovery kit was saved on "+st.ConfirmedAt.UTC().Format("2006-01-02")+".", st.ConfirmedAt.UTC().Format("2006-01-02"))
}

func checkEmail(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	host := env.Cfg.SMTP.Host
	if !env.Cfg.SMTP.Configured() {
		var err error
		if host, err = env.Settings.String(ctx, KeyMailHost); err != nil {
			return scorecard.Result{}, err
		}
	}
	if host == "" {
		return scorecard.Found(scorecard.StatusWarning, "unset", "No SMTP server is configured.")
	}
	var st emailTestState
	found, err := settings.ReadState(ctx, env.Pool, stateEmailTest, &st)
	if err != nil {
		return scorecard.Result{}, err
	}
	switch {
	case !found:
		return scorecard.Found(scorecard.StatusWarning, "untested", "SMTP server "+host+" is configured, but no test message has been sent.", host)
	case !st.OK:
		return scorecard.Found(scorecard.StatusFailing, "failed", "The last test message through "+st.Host+" failed: "+st.Error, st.Host, st.Error)
	case st.Host != host:
		return scorecard.Found(scorecard.StatusWarning, "changed", "The SMTP server changed since the last successful test, send a new one.")
	}
	return scorecard.Pass("ok", "A test message through "+host+" succeeded on "+st.At.UTC().Format("2006-01-02 15:04 UTC")+".", host, st.At.UTC().Format("2006-01-02 15:04 UTC"))
}

func checkRegistration(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	mode, domains, err := env.Settings.Registration(ctx)
	if err != nil {
		return scorecard.Result{}, err
	}
	switch {
	case mode == settings.RegistrationOpen:
		perUser, err := env.Settings.Int(ctx, settings.KeyQuotaWorkspacesPerUser)
		if err != nil {
			return scorecard.Result{}, err
		}
		if perUser <= 0 {
			return scorecard.Found(scorecard.StatusFailing, "open_unlimited", "Anybody can open an account, and each person may create any number of workspaces, each with the default quotas. Restrict registration to invitations or to a list of e-mail domains, or set quota.workspaces_per_user.")
		}
		return scorecard.Found(scorecard.StatusFailing, "open", "Anybody can open an account. Restrict it to invitations or to a list of e-mail domains.")
	case mode == settings.RegistrationDomains && len(domains) == 0:
		return scorecard.Found(scorecard.StatusWarning, "no_domains", "Registration is limited to a domain list, but the list is empty.")
	case mode == settings.RegistrationDomains:
		return scorecard.Pass("domains", "Registration is limited to "+strings.Join(domains, ", ")+".", strings.Join(domains, ", "))
	}
	return scorecard.Pass("closed", "Accounts are opened by invitation only.")
}

func checkAdmins(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	n, _, err := auth.AdminCounts(ctx, env.Pool)
	if err != nil {
		return scorecard.Result{}, err
	}
	if n >= 2 {
		return scorecard.Pass("two", strconv.Itoa(n)+" admins can sign in.", n)
	}
	// A working, tested mail server is the recovery path: a password reset
	// reaches the one admin.
	var st emailTestState
	found, err := settings.ReadState(ctx, env.Pool, stateEmailTest, &st)
	if err != nil {
		return scorecard.Result{}, err
	}
	if found && st.OK && st.Host != "" {
		return scorecard.Pass("recovery", "One admin, and password reset by e-mail works as the recovery path.")
	}
	return scorecard.Found(scorecard.StatusWarning, "one", fmt.Sprintf("Only %d admin, and no tested e-mail for a password reset. Make a second person an admin.", n), n)
}

func checkPostgres(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	var num, maxConns, reserved int
	var version string
	err := env.Pool.QueryRow(ctx, `SELECT current_setting('server_version_num')::int, current_setting('server_version'),
		current_setting('max_connections')::int, current_setting('superuser_reserved_connections')::int`).Scan(&num, &version, &maxConns, &reserved)
	if err != nil {
		return scorecard.Result{}, fmt.Errorf("read postgres settings: %w", err)
	}
	if num < db.MinServerVersionNum {
		return scorecard.Found(scorecard.StatusFailing, "version", fmt.Sprintf("PostgreSQL %s is older than the supported %d.", version, db.MinServerVersionNum/10000), version, db.MinServerVersionNum/10000)
	}
	need := int(env.Cfg.Limits.DBPoolSize) + kernel.ConnectionHeadroom
	if maxConns-reserved < need {
		return scorecard.Found(scorecard.StatusWarning, "connections", fmt.Sprintf(
			"max_connections is %d (%d reserved), below the pool of %d plus %d spare for the %s profile. Run `deskdb config --postgres` for suggested settings.",
			maxConns, reserved, env.Cfg.Limits.DBPoolSize, kernel.ConnectionHeadroom, env.Cfg.Profile),
			maxConns, reserved, env.Cfg.Limits.DBPoolSize, kernel.ConnectionHeadroom, env.Cfg.Profile)
	}
	return scorecard.Pass("ok", fmt.Sprintf("PostgreSQL %s, max_connections %d.", version, maxConns), version, maxConns)
}

func checkDisk(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	type dir struct{ name, path string }
	dirs := []dir{{"data", env.Cfg.DataDir}}
	target, err := env.Settings.String(ctx, destinations.KeyTarget)
	if err != nil {
		return scorecard.Result{}, err
	}
	if target == "local" {
		bdir, err := env.Settings.String(ctx, destinations.KeyLocalDir)
		if err != nil {
			return scorecard.Result{}, err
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
		return scorecard.Found(scorecard.StatusFailing, "low", strings.Join(low, "; ")+", below 10%.", lowDisks)
	case len(known) == 0:
		return scorecard.Found(scorecard.StatusSkipped, "unknown", "The free disk space cannot be read on this system.")
	}
	return scorecard.Pass("ok", strings.Join(known, ", ")+".", knownDisks)
}

// diskShare is one disk a finding names, for the translated sentence.
type diskShare struct {
	Name, Path string
	Free       float64
}

func checkUpdates(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	on, err := env.Settings.Bool(ctx, KeyUpdateCheck)
	if err != nil {
		return scorecard.Result{}, err
	}
	if !on {
		return scorecard.Found(scorecard.StatusSkipped, "off", "Update checks are not enabled, so DeskDB does not contact GitHub. Enable them to learn about new releases.")
	}
	var st updateState
	found, err := settings.ReadState(ctx, env.Pool, stateUpdate, &st)
	if err != nil {
		return scorecard.Result{}, err
	}
	switch {
	case !found || (st.Latest == "" && st.Error == ""):
		return scorecard.Found(scorecard.StatusWarning, "pending", "Update checks are on; the first check has not run yet.")
	case st.Error != "":
		return scorecard.Found(scorecard.StatusWarning, "error", "The last update check failed: "+st.Error, st.Error)
	case !validRelease(env.Version):
		return scorecard.Found(scorecard.StatusSkipped, "dev", "This is a development build ("+env.Version+"); the latest release is "+st.Latest+".", env.Version, st.Latest)
	case newerRelease(st.Latest, env.Version):
		return scorecard.Found(scorecard.StatusWarning, "outdated", "Release "+st.Latest+" is available; this server runs "+env.Version+".", st.Latest, env.Version)
	}
	return scorecard.Pass("ok", "This server runs "+env.Version+", the latest release.", env.Version)
}

func disks(args []any) []diskShare {
	if len(args) == 0 {
		return nil
	}
	d, _ := args[0].([]diskShare)
	return d
}

func diskNameDE(name string) string {
	if name == "data" {
		return "Daten"
	}
	return "Backups"
}
