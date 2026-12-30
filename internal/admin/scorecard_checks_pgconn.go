package admin

// PC07: the rows about PostgreSQL connections for other programs
// (docs/POSTGRES.md). They only read: settings, the logins' and app
// databases' rows, and what the check in `deskdb maintain` wrote down.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/pgconn"
	"github.com/Delogon/deskdb/internal/scorecard"
	"github.com/Delogon/deskdb/internal/settings"
)

const (
	// pgStateAge is how old what maintain wrote may be: three of its runs.
	pgStateAge = 15 * time.Minute
	// unusedAfter is when a connection counts as unused.
	unusedAfter = 90 * 24 * time.Hour
	// pgListed is how many names a finding lists.
	pgListed = 10
)

// PgConnChecks are the rows "pg_endpoint", "pg_login_rights", "pg_appdb_size"
// and "pg_unused".
func PgConnChecks() []scorecard.Check {
	return []scorecard.Check{
		{
			ID: "pg_endpoint", Title: "Postgres endpoint accepts only TLS 1.3 and SCRAM",
			Why: "Other programs sign in to PostgreSQL with a password over the network. Without TLS 1.3 and SCRAM it can be read or guessed on the way.",
			Fix: scorecard.ScorecardFix{Setting: "ssl_min_protocol_version"}, Run: checkPgEndpoint,

			TitleDE: "Der Postgres-Zugang nimmt nur TLS 1.3 und SCRAM an",
			WhyDE:   "Andere Programme melden sich über das Netz mit einem Passwort bei PostgreSQL an. Ohne TLS 1.3 und SCRAM kann es unterwegs mitgelesen oder erraten werden.",
			FindingsDE: map[string]scorecard.Finding{
				"off":         scorecard.Plain("PostgreSQL-Verbindungen sind aus, und es gibt keine."),
				"no_network":  scorecard.Plain("PostgreSQL nimmt keine Verbindungen aus dem Netz an."),
				"no_tls":      scorecard.Plain("PostgreSQL läuft ohne TLS (ssl = off), Anmeldungen aus dem Netz sind also nicht verschlüsselt (docs/POSTGRES.md)."),
				"tls_version": scorecard.Format("ssl_min_protocol_version ist %v statt TLSv1.3 (docs/POSTGRES.md)."),
				"rules":       scorecard.Format("pg_hba.conf: %v. Siehe docs/POSTGRES.md."),
				"not_run":     scorecard.Plain("TLS 1.3 ist vorgeschrieben. Die Regeln in pg_hba.conf hat `deskdb maintain` in letzter Zeit nicht geprüft."),
				"not_checked": scorecard.Format("TLS 1.3 ist vorgeschrieben. Die Regeln in pg_hba.conf werden nicht geprüft: %v darf sie nicht lesen. " +
					"Ein Superuser kann das in der Datenbank von DeskDB erlauben: %v"),
				"ok": scorecard.Plain("Anmeldungen aus dem Netz brauchen TLS 1.3 und ein Passwort mit SCRAM."),
			},
		}, {
			ID: "pg_login_rights", Title: "Outside logins have only their own rights",
			Why: "A login handed to another program must reach its views or its database and nothing else.",
			Fix: scorecard.ScorecardFix{Section: "alerts"}, Run: checkPgRights,

			TitleDE: "Zugänge von außen haben nur ihre eigenen Rechte",
			WhyDE:   "Ein Zugang für ein anderes Programm darf nur seine Sichten oder seine Datenbank erreichen und sonst nichts.",
			FindingsDE: map[string]scorecard.Finding{
				"off":   scorecard.Plain("PostgreSQL-Verbindungen sind aus, und es gibt keine."),
				"none":  scorecard.Plain("Es gibt noch keinen Zugang zu prüfen."),
				"stale": scorecard.Plain("Die Zugänge wurden in letzter Zeit nicht geprüft. Läuft `deskdb maintain`?"),
				"open":  scorecard.Format("Die Prüfung hat gefunden: %v. Nicht abgeschaltet: %v."),
				"shut":  scorecard.Format("Die Prüfung hat gefunden und abgeschaltet: %v."),
				"ok":    scorecard.Format("Die Prüfung am %v fand %v Zugänge wie vorgesehen."),
			},
		}, {
			ID: "pg_appdb_size", Title: "App databases are inside their size limits",
			Why: "An app database that grows without bound fills the disk DeskDB runs on.",
			Fix: scorecard.ScorecardFix{Section: "table-health"}, Run: checkPgSizes,

			TitleDE: "App-Datenbanken bleiben in ihren Größenlimits",
			WhyDE:   "Eine App-Datenbank, die unbegrenzt wächst, füllt die Platte, auf der DeskDB läuft.",
			FindingsDE: map[string]scorecard.Finding{
				"none":      scorecard.Plain("Es gibt keine App-Datenbank."),
				"read_only": scorecard.Format("Über 110 %% des Limits und deshalb nur lesbar: %v."),
				"over":      scorecard.Format("Über dem Größenlimit: %v."),
				"disk":      scorecard.Format("Wegen der vollen Platte nur lesbar: %v."),
				"stale":     scorecard.Format("In letzter Zeit nicht gemessen: %v. Läuft `deskdb maintain`?"),
				"ok":        scorecard.Format("%v App-Datenbanken innerhalb ihrer Limits."),
			},
		}, {
			ID: "pg_unused", Title: "Unused Postgres connections",
			Why: "A login nobody uses is a password that may still be lying around.",
			Fix: scorecard.ScorecardFix{Setting: pgconn.KeyEnabled},
			Run: checkPgUnused,

			TitleDE: "Ungenutzte Postgres-Verbindungen",
			WhyDE:   "Ein Zugang, den niemand nutzt, ist ein Passwort, das noch irgendwo liegen kann.",
			FindingsDE: map[string]scorecard.Finding{
				"none":   scorecard.Plain("Es gibt keine eingeschaltete Verbindung."),
				"unused": scorecard.Format("Seit 90 Tagen nicht gesehen (%v): %v. Widerrufen Sie, was nicht mehr gebraucht wird."),
				"ok":     scorecard.Format("Alle %v Verbindungen wurden in den letzten 90 Tagen genutzt oder sind neuer."),
			},
		},
	}
}

// pgUse is whether PostgreSQL connections are switched on, and how many
// logins there are.
func pgUse(ctx context.Context, env *scorecard.CheckEnv) (on bool, logins int, err error) {
	if _, err = settings.ReadState(ctx, env.Pool, pgconn.KeyEnabled, &on); err != nil {
		return
	}
	err = env.Pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.pg_logins`).Scan(&logins)
	return
}

func pgOff() (scorecard.Result, error) {
	return scorecard.Found(scorecard.StatusSkipped, "off", "PostgreSQL connections are switched off and there are none.")
}

func checkPgEndpoint(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	on, logins, err := pgUse(ctx, env)
	if err != nil {
		return scorecard.Result{}, err
	}
	if !on && logins == 0 {
		return pgOff()
	}
	var f endpointFacts
	if err := env.Pool.QueryRow(ctx, `SELECT current_setting('listen_addresses'), current_setting('ssl') = 'on',
		current_setting('ssl_min_protocol_version')`).Scan(&f.Listen, &f.SSL, &f.MinTLS); err != nil {
		return scorecard.Result{}, fmt.Errorf("read the TLS settings: %w", err)
	}
	if f.HBA, f.Checked, err = pgconn.ReadHBAState(ctx, env.Pool); err != nil {
		return scorecard.Result{}, err
	}
	f.Checked = f.Checked && env.At().Sub(f.HBA.At) <= pgStateAge
	return decidePgEndpoint(f)
}

// endpointFacts decide the row "pg_endpoint".
type endpointFacts struct {
	Listen, MinTLS string
	SSL            bool
	HBA            pgconn.HBAState
	Checked        bool // HBA is from a recent check
}

func decidePgEndpoint(f endpointFacts) (scorecard.Result, error) {
	switch {
	case strings.TrimSpace(f.Listen) == "":
		return scorecard.Pass("no_network", "PostgreSQL accepts no connections from the network.")
	case !f.SSL:
		return scorecard.Found(scorecard.StatusFailing, "no_tls", "PostgreSQL runs without TLS (ssl = off), so logins over the network are not encrypted (docs/POSTGRES.md).")
	case f.MinTLS != "TLSv1.3":
		v := f.MinTLS
		if v == "" {
			v = "not set"
		}
		return scorecard.Found(scorecard.StatusFailing, "tls_version", fmt.Sprintf("ssl_min_protocol_version is %s, not TLSv1.3 (docs/POSTGRES.md).", v), v)
	case !f.Checked:
		return scorecard.Found(scorecard.StatusSkipped, "not_run", "TLS 1.3 is required. `deskdb maintain` has not checked the rules of pg_hba.conf lately.")
	case !f.HBA.Readable:
		sql := pgconn.HBAGrantSQL(f.HBA.Role)
		return scorecard.Found(scorecard.StatusSkipped, "not_checked", fmt.Sprintf(
			"TLS 1.3 is required. The rules of pg_hba.conf are not checked: %s may not read them. A superuser can allow it in DeskDB's database: %s",
			f.HBA.Role, sql), f.HBA.Role, sql)
	case len(f.HBA.Problems) > 0:
		list := strings.Join(f.HBA.Problems, "; ")
		return scorecard.Found(scorecard.StatusFailing, "rules", fmt.Sprintf("pg_hba.conf: %s. See docs/POSTGRES.md.", list), list)
	}
	return scorecard.Pass("ok", "Logins over the network need TLS 1.3 and a password checked with SCRAM.")
}

func checkPgRights(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	on, logins, err := pgUse(ctx, env)
	if err != nil {
		return scorecard.Result{}, err
	}
	st, found, err := pgconn.ReadCheckState(ctx, env.Pool)
	if err != nil {
		return scorecard.Result{}, err
	}
	fresh := found && env.At().Sub(st.At) <= pgStateAge
	switch {
	case found && len(st.Open) > 0:
		open := strings.Join(st.Open, ", ")
		return scorecard.Found(scorecard.StatusFailing, "open", fmt.Sprintf("The check found: %s. Not switched off: %s.", st.Text, open), st.Text, open)
	case found && st.Findings > 0:
		return scorecard.Found(scorecard.StatusWarning, "shut", fmt.Sprintf("The check found, and switched off: %s.", st.Text), st.Text)
	case logins == 0 && !on:
		return pgOff()
	case logins == 0:
		return scorecard.Found(scorecard.StatusSkipped, "none", "There is no login to check yet.")
	case !fresh:
		return scorecard.Found(scorecard.StatusWarning, "stale", "The logins have not been checked lately. Is `deskdb maintain` running?")
	}
	at := st.At.UTC().Format("2006-01-02 15:04 UTC")
	return scorecard.Pass("ok", fmt.Sprintf("The check of %s found %d logins as designed.", at, logins), at, logins)
}

func checkPgSizes(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	rows, err := env.Pool.Query(ctx, `
		SELECT slug, COALESCE(size_bytes, 0), COALESCE(size_limit_bytes, 0), read_only_reason,
		       COALESCE(measured_at, created_at)
		FROM deskdb.app_databases WHERE state = 'active' ORDER BY slug`)
	if err != nil {
		return scorecard.Result{}, fmt.Errorf("read the app databases: %w", err)
	}
	var slug, readOnly string
	var size, limit int64
	var at time.Time
	var n int
	var locked, over, disk, stale []string
	if _, err := pgx.ForEachRow(rows, []any{&slug, &size, &limit, &readOnly, &at}, func() error {
		n++
		name := "app_" + slug
		if limit > 0 && size > limit {
			name += fmt.Sprintf(" (%s, limit %s)", kernel.HumanBytes(size), kernel.HumanBytes(limit))
		}
		switch {
		case readOnly == "size":
			locked = append(locked, name)
		case limit > 0 && size > limit:
			over = append(over, name)
		case readOnly == "disk":
			disk = append(disk, name)
		case env.At().Sub(at) > pgStateAge:
			stale = append(stale, name)
		}
		return nil
	}); err != nil {
		return scorecard.Result{}, fmt.Errorf("read the app databases: %w", err)
	}
	found := func(status scorecard.Status, code, format string, names []string) (scorecard.Result, error) {
		list := listed(names)
		return scorecard.Found(status, code, fmt.Sprintf(format, list), list)
	}
	switch {
	case n == 0:
		return scorecard.Found(scorecard.StatusSkipped, "none", "There is no app database.")
	case len(locked) > 0:
		return found(scorecard.StatusFailing, "read_only", "Above 110 %% of the limit and therefore read-only: %s.", append(locked, over...))
	case len(over) > 0:
		return found(scorecard.StatusWarning, "over", "Above the size limit: %s.", over)
	case len(disk) > 0:
		return found(scorecard.StatusWarning, "disk", "Read-only because the disk is nearly full: %s.", disk)
	case len(stale) > 0:
		return found(scorecard.StatusWarning, "stale", "Not measured lately: %s. Is `deskdb maintain` running?", stale)
	}
	return scorecard.Pass("ok", fmt.Sprintf("%d app databases are inside their limits.", n), n)
}

func checkPgUnused(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	// A login that never had a session counts from when it was made or got a
	// new password.
	rows, err := env.Pool.Query(ctx, `
		SELECT COALESCE(l.database_name, 'read connection "' || c.name || '" to ' || b.name, l.role_name),
		       COALESCE(l.last_seen_at, l.rotated_at, l.created_at) < $1
		FROM deskdb.pg_logins l
		LEFT JOIN deskdb.pg_read_connections c ON c.login_id = l.id
		LEFT JOIN deskdb.bases b ON b.id = c.base_id
		WHERE l.state IN ('pending', 'active')
		ORDER BY COALESCE(l.last_seen_at, l.rotated_at, l.created_at), 1`, env.At().Add(-unusedAfter))
	if err != nil {
		return scorecard.Result{}, fmt.Errorf("read the connections: %w", err)
	}
	var name string
	var old bool
	var n int
	var unused []string
	if _, err := pgx.ForEachRow(rows, []any{&name, &old}, func() error {
		n++
		if old {
			unused = append(unused, name)
		}
		return nil
	}); err != nil {
		return scorecard.Result{}, fmt.Errorf("read the connections: %w", err)
	}
	switch {
	case n == 0:
		return scorecard.Found(scorecard.StatusSkipped, "none", "There is no connection that is switched on.")
	case len(unused) > 0:
		list := listed(unused)
		return scorecard.Found(scorecard.StatusWarning, "unused", fmt.Sprintf(
			"Not seen for 90 days (%d): %s. Revoke what is not needed any more.", len(unused), list), len(unused), list)
	}
	return scorecard.Pass("ok", fmt.Sprintf("All %d connections were used in the last 90 days or are newer.", n), n)
}

// listed joins the first names of a list.
func listed(names []string) string {
	if len(names) > pgListed {
		names = append(names[:pgListed:pgListed], "…")
	}
	return strings.Join(names, ", ")
}
