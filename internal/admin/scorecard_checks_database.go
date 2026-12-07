package admin

// Health checks of the database and its storage (M5-S02, docs/OPERATIONS.md
// "Database health checks"). Each check has two halves: a reader that asks
// PostgreSQL (or the configuration) and a pure decision function that turns
// the facts into a Result, so that the thresholds are tested with made-up
// facts. The checks only read; the alert for checksum failures is raised by
// the scorecard's periodic run (Ops.alertChecksums), never by a check, so
// `deskdb doctor`, which has no alert store, behaves the same.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/scorecard"
)

// Thresholds of the database checks.
const (
	// ageWarn and ageFailing are the transaction-ID and multixact ages (of
	// about 2.1 billion) at which the check warns and fails.
	ageWarn    = 1_000_000_000
	ageFailing = 1_500_000_000
	// longTxAge is how long an open or prepared transaction may last before
	// the check warns.
	longTxAge = time.Hour
	// maxClockSkew is the difference between the database and app clocks
	// that the check tolerates.
	maxClockSkew = 30 * time.Second
)

// KeyChecksumFailures is the alert raised while the database reports
// corrupted pages (a failed checksum).
const KeyChecksumFailures = "database.checksum_failures"

func init() {
	alerts.Define(alerts.Def{
		Key: KeyChecksumFailures, Path: "/admin/scorecard",
		EN: alerts.Text{
			Title: "PostgreSQL found corrupted data pages",
			Body: "PostgreSQL reports {count} page checksum failure(s) in this database (last at {last}). " +
				"The storage may be damaged: restore from the latest backup on healthy hardware, " +
				"and do not delete older backups until the cause is understood.",
		},
		DE: alerts.Text{
			Title: "PostgreSQL hat beschädigte Datenseiten gefunden",
			Body: "PostgreSQL meldet {count} fehlgeschlagene Seitenprüfsumme(n) in dieser Datenbank (zuletzt {last}). " +
				"Der Speicher ist möglicherweise beschädigt: Spielen Sie das letzte Backup auf gesunder Hardware ein " +
				"und löschen Sie ältere Backups erst, wenn die Ursache geklärt ist.",
		},
	})
}

// DatabaseChecks are the rows of M5-S02, the health of the database and
// its storage.
func DatabaseChecks() []scorecard.Check {
	return []scorecard.Check{
		{
			ID: "db_checksums", Title: "Data checksums are on",
			Why: "Page checksums are how PostgreSQL notices a disk or file system that silently damaged data. Without them, corruption is found only when it breaks a query, or never.",
			Fix: scorecard.ScorecardFix{Section: "system"}, Run: checkDBChecksums,

			TitleDE: "Datenprüfsummen sind eingeschaltet",
			WhyDE:   "Seitenprüfsummen sind der Weg, auf dem PostgreSQL erkennt, dass ein Datenträger oder Dateisystem Daten stillschweigend beschädigt hat. Ohne sie fällt Korruption erst auf, wenn eine Abfrage scheitert, oder nie.",
			FindingsDE: map[string]scorecard.Finding{
				"on": scorecard.Plain("Datenprüfsummen sind eingeschaltet."),
				"off": scorecard.Plain("Datenprüfsummen sind aus, daher bleibt stille Datenträgerkorruption unbemerkt. Schalten Sie sie offline ein: PostgreSQL stoppen, " +
					"als Benutzer postgres `pg_checksums --enable -D <Datenverzeichnis>` ausführen, PostgreSQL wieder starten (im laufenden Betrieb geht das nicht). " + dbHealthDocsDE),
				"changing": scorecard.Format("Datenprüfsummen werden gerade umgestellt (%v); prüfen Sie erneut, wenn das fertig ist."),
			},
		},
		{
			ID: "db_checksum_failures", Title: "No checksum failures",
			Why: "A failed checksum means a page read from disk was not what PostgreSQL wrote. The storage is damaged.",
			Fix: scorecard.ScorecardFix{Section: "storage"}, Run: checkDBChecksumFailures,

			TitleDE: "Keine Prüfsummenfehler",
			WhyDE:   "Eine fehlgeschlagene Prüfsumme heißt: Eine von der Platte gelesene Seite ist nicht das, was PostgreSQL geschrieben hat. Der Speicher ist beschädigt.",
			FindingsDE: map[string]scorecard.Finding{
				"unchecked": scorecard.Plain("Datenprüfsummen sind aus, daher kann PostgreSQL keine Fehler zählen; siehe die Prüfung darüber."),
				"none":      scorecard.Plain("PostgreSQL hat in dieser Datenbank keinen Prüfsummenfehler gesehen."),
				"failures": scorecard.Format("PostgreSQL hat in dieser Datenbank %v Prüfsummenfehler gesehen, zuletzt am %v. " +
					"Der Speicher ist beschädigt: Spielen Sie das letzte Backup auf gesunder Hardware ein und prüfen Sie den Datenträger."),
			},
		},
		{
			ID: "db_collation", Title: "Collation versions match",
			Why: "When the C library or ICU behind a collation changes its sorting rules, indexes built with the old rules can be silently wrong, and unique constraints stop being enforced.",
			Fix: scorecard.ScorecardFix{Section: "system", Action: "reindex_collation"}, Run: checkDBCollation,

			TitleDE: "Versionen der Sortierregeln stimmen überein",
			WhyDE:   "Ändert die C-Bibliothek oder ICU hinter einer Sortierung ihre Regeln, können mit den alten Regeln gebaute Indizes stillschweigend falsch sein, und eindeutige Schlüssel werden nicht mehr durchgesetzt.",
			FindingsDE: map[string]scorecard.Finding{
				"no_version": scorecard.Plain("Der Anbieter der Sortierung meldet keine Version, daher gibt es nichts zu vergleichen."),
				"ok":         scorecard.Format("Die gespeicherte Version von %v Sortierung(en) entspricht der verwendeten."),
				"mismatch": scorecard.Format("Die Sortierregeln haben sich seit der Aufzeichnung geändert: %v. Indizes auf Textspalten können falsch sein. " +
					"Führen Sie REINDEX DATABASE aus, danach ALTER DATABASE ... REFRESH COLLATION VERSION (und ALTER COLLATION ... REFRESH VERSION). " + dbHealthDocsDE),
			},
		},
		{
			ID: "db_wraparound", Title: "Transaction ID age is safe",
			Why: "If the transaction-ID or multixact counter wraps around, PostgreSQL stops accepting writes to protect the data. Autovacuum keeps the age low; a rising age means it cannot.",
			Fix: scorecard.ScorecardFix{Section: "system"}, Run: checkDBWraparound,

			TitleDE: "Alter der Transaktions-IDs ist unkritisch",
			WhyDE:   "Läuft der Zähler der Transaktions-IDs oder Multixacts über, nimmt PostgreSQL zum Schutz der Daten keine Schreibzugriffe mehr an. Autovacuum hält das Alter niedrig; ein steigendes Alter heißt, dass es das nicht schafft.",
			FindingsDE: map[string]scorecard.Finding{
				"ok": func(a []any) string { return wraparoundDE(a, "") },
				"rising": func(a []any) string {
					return wraparoundDE(a, " Prüfen Sie auf lange offene Transaktionen und darauf, dass Autovacuum läuft.")
				},
				"high": func(a []any) string {
					return wraparoundDE(a, " Vacuum kommt nicht hinterher: Finden Sie heraus, was es zurückhält (offene oder vorbereitete Transaktionen, Replikationsslots), und führen Sie VACUUM (FREEZE) auf den ältesten Tabellen aus.")
				},
			},
		},
		{
			ID: "db_transactions", Title: "No long-open or abandoned transactions",
			Why: "A transaction left open, or a prepared transaction nobody finished, holds back vacuum, bloats tables and eventually leads to the wraparound stop.",
			Fix: scorecard.ScorecardFix{Section: "system"}, Run: checkDBTransactions,

			TitleDE: "Keine lange offenen oder vergessenen Transaktionen",
			WhyDE:   "Eine offen gelassene oder nie abgeschlossene vorbereitete Transaktion hält Vacuum zurück, bläht Tabellen auf und führt schließlich zum Schreibstopp.",
			FindingsDE: map[string]scorecard.Finding{
				"ok": scorecard.Plain("Keine Transaktion ist länger als eine Stunde offen oder vorbereitet."),
				"prepared": scorecard.Format("%v vorbereitete Transaktion(en) sind älter als eine Stunde (die älteste %v). Niemand hat sie abgeschlossen, und sie halten Vacuum zurück. " +
					"Schließen Sie sie mit COMMIT PREPARED oder ROLLBACK PREPARED ab (siehe pg_prepared_xacts)."),
				"open": scorecard.Format("Eine Transaktion ist seit %v offen. Sie hält Vacuum zurück; finden Sie sie in pg_stat_activity und beenden Sie die Sitzung, wenn sie hängt."),
			},
		},
		{
			ID: "db_replication_slots", Title: "No inactive replication slots",
			Why: "An inactive replication slot makes PostgreSQL keep write-ahead log for a reader that is not there, until the disk is full.",
			Fix: scorecard.ScorecardFix{Section: "storage"}, Run: checkDBReplicationSlots,

			TitleDE: "Keine inaktiven Replikationsslots",
			WhyDE:   "Ein inaktiver Replikationsslot lässt PostgreSQL Write-Ahead-Log für einen Leser aufheben, den es nicht mehr gibt, bis der Datenträger voll ist.",
			FindingsDE: map[string]scorecard.Finding{
				"ok": scorecard.Plain("Kein Replikationsslot ist inaktiv."),
				"inactive": scorecard.Format("%v Replikationsslot(s) sind inaktiv (%v), daher hebt PostgreSQL Write-Ahead-Log für sie auf und der Datenträger füllt sich. " +
					"Bringen Sie den Leser zurück oder löschen Sie den Slot mit pg_drop_replication_slot()."),
			},
		},
		{
			ID: "db_tls", Title: "Database connection is verified",
			Why: "Over a network, an unverified database connection can be read or redirected by anyone on the path, including the password and all data.",
			Fix: scorecard.ScorecardFix{Setting: "DESKDB_DATABASE_URL"}, Run: checkDBTLS,

			TitleDE: "Datenbankverbindung wird überprüft",
			WhyDE:   "Eine ungeprüfte Datenbankverbindung über ein Netzwerk kann von jedem auf dem Weg gelesen oder umgeleitet werden, samt Passwort und allen Daten.",
			FindingsDE: map[string]scorecard.Finding{
				"local":    scorecard.Plain("Die Datenbank liegt auf diesem Rechner (Socket oder Loopback), die Verbindung verlässt ihn nicht."),
				"verified": scorecard.Plain("Die Datenbankverbindung prüft Serverzertifikat und Hostnamen (sslmode=verify-full)."),
				"public": scorecard.Format("Die Datenbank auf %v wird über ein öffentliches Netz mit sslmode=%v erreicht, die Verbindung kann gelesen oder umgeleitet werden. " +
					"Setzen Sie sslmode=verify-full (und sslrootcert) in DESKDB_DATABASE_URL und schalten Sie TLS in PostgreSQL ein."),
				"private": scorecard.Format("Die Datenbank auf %v wird über ein privates Netz mit sslmode=%v erreicht: andere Rechner in diesem Netz können die Verbindung lesen oder umleiten. " +
					"Setzen Sie sslmode=verify-full (und sslrootcert) in DESKDB_DATABASE_URL und schalten Sie TLS in PostgreSQL ein."),
			},
		},
		{
			ID: "db_clock", Title: "Database and app clocks agree",
			Why: "Expiry times, rate limits, schedules and the audit log use both clocks. A large difference makes sessions and tokens expire early or late.",
			Fix: scorecard.ScorecardFix{Section: "system"}, Run: checkDBClock,

			TitleDE: "Uhren von Datenbank und App stimmen überein",
			WhyDE:   "Ablaufzeiten, Ratenbegrenzungen, Zeitpläne und das Audit-Protokoll nutzen beide Uhren. Ein großer Unterschied lässt Sitzungen und Tokens zu früh oder zu spät ablaufen.",
			FindingsDE: map[string]scorecard.Finding{
				"ok": func(a []any) string {
					return fmt.Sprintf("Die Uhren von Datenbank und App weichen um %s Sekunden voneinander ab.", scorecard.Decimal(scorecard.Num(a[0]), 1))
				},
				"skew": func(a []any) string {
					dir := "vor"
					if behind, _ := a[1].(bool); behind {
						dir = "hinter"
					}
					return fmt.Sprintf("Die Uhr der Datenbank geht %s Sekunden %s der Uhr der App (mehr als 30). Gleichen Sie beide Rechner per NTP ab (chrony oder systemd-timesyncd).", scorecard.Decimal(scorecard.Num(a[0]), 0), dir)
				},
			},
		},
	}
}

// ---- data checksums ----

// checksumsSetting is the value of the data_checksums setting.
func decideChecksums(setting string) (scorecard.Result, error) {
	switch setting {
	case "on":
		return scorecard.Pass("on", "Data checksums are on.")
	case "off":
		return scorecard.Found(scorecard.StatusFailing, "off", "Data checksums are off, so silent disk corruption goes unnoticed. "+
			"Enable them offline: stop PostgreSQL, run `pg_checksums --enable -D <data directory>` as the postgres user, start it again "+
			"(PostgreSQL cannot enable them while running). See docs/OPERATIONS.md, \"Database health checks\".")
	}
	return scorecard.Found(scorecard.StatusWarning, "changing", "Data checksums are being switched ("+setting+"); check again when that has finished.", setting)
}

func checkDBChecksums(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	var v string
	if err := env.Pool.QueryRow(ctx, `SELECT current_setting('data_checksums')`).Scan(&v); err != nil {
		return scorecard.Result{}, fmt.Errorf("read data_checksums: %w", err)
	}
	return decideChecksums(v)
}

// ---- checksum failures ----

type checksumFacts struct {
	On       bool
	Failures int64
	Last     *time.Time
}

func decideChecksumFailures(f checksumFacts) (scorecard.Result, error) {
	if !f.On {
		return scorecard.Found(scorecard.StatusSkipped, "unchecked", "Data checksums are off, so PostgreSQL cannot count failures; see the check above.")
	}
	if f.Failures == 0 {
		return scorecard.Pass("none", "PostgreSQL has not seen a checksum failure in this database.")
	}
	last := "an unknown time"
	if f.Last != nil {
		last = f.Last.UTC().Format("2006-01-02 15:04 UTC")
	}
	return scorecard.Found(scorecard.StatusFailing, "failures", fmt.Sprintf(
		"PostgreSQL has seen %d checksum failure(s) in this database, the last at %s. The storage is damaged: restore the latest backup on healthy hardware and check the disk.", f.Failures, last),
		f.Failures, last)
}

func checkDBChecksumFailures(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	var f checksumFacts
	var n *int64
	err := env.Pool.QueryRow(ctx, `
		SELECT current_setting('data_checksums') = 'on', checksum_failures, checksum_last_failure
		FROM pg_stat_database WHERE datname = current_database()`).Scan(&f.On, &n, &f.Last)
	if err != nil {
		return scorecard.Result{}, fmt.Errorf("read checksum failures: %w", err)
	}
	if n != nil {
		f.Failures = *n
	}
	return decideChecksumFailures(f)
}

// alertChecksums raises the critical alert while the checksum-failure row
// says failing and clears it when it passes. A skipped or errored row leaves
// the alert as it is: no news is not good news.
func (o *Ops) alertChecksums(ctx context.Context, rows []scorecard.ScorecardRow) error {
	for _, r := range rows {
		if r.ID != "db_checksum_failures" {
			continue
		}
		switch {
		case r.Status == scorecard.StatusFailing && r.Code == "failures" && len(r.Args) == 2:
			return o.alerts.Raise(ctx, KeyChecksumFailures, alerts.SeverityCritical, map[string]any{"count": r.Args[0], "last": r.Args[1]})
		case r.Status == scorecard.StatusPass:
			return o.alerts.Clear(ctx, KeyChecksumFailures)
		}
	}
	return nil
}

// ---- collation versions ----

type collationMismatch struct {
	Name     string // "database" or the collation name
	Recorded string
	Actual   string
}

func decideCollation(mismatches []collationMismatch, checked int) (scorecard.Result, error) {
	if checked == 0 {
		return scorecard.Found(scorecard.StatusSkipped, "no_version", "The collation provider reports no version, so there is nothing to compare.")
	}
	if len(mismatches) == 0 {
		return scorecard.Pass("ok", fmt.Sprintf("The recorded version of %d collation(s) equals the version in use.", checked), checked)
	}
	var parts []string
	for _, m := range mismatches {
		parts = append(parts, fmt.Sprintf("%s (recorded %s, now %s)", m.Name, m.Recorded, m.Actual))
	}
	list := strings.Join(parts, "; ")
	return scorecard.Found(scorecard.StatusWarning, "mismatch", fmt.Sprintf(
		"The sorting rules changed since these were recorded: %s. Indexes on text columns may be wrong. "+
			"Run REINDEX DATABASE, then ALTER DATABASE ... REFRESH COLLATION VERSION (and ALTER COLLATION ... REFRESH VERSION). See docs/OPERATIONS.md, \"Database health checks\".", list), list)
}

func checkDBCollation(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	var mismatches []collationMismatch
	checked := 0
	var name, rec, act *string
	// The database default collation.
	err := env.Pool.QueryRow(ctx, `
		SELECT datname, datcollversion, pg_database_collation_actual_version(oid)
		FROM pg_database WHERE datname = current_database()`).Scan(&name, &rec, &act)
	if err != nil {
		return scorecard.Result{}, fmt.Errorf("read database collation version: %w", err)
	}
	if rec != nil && act != nil {
		checked++
		if *rec != *act {
			mismatches = append(mismatches, collationMismatch{"database " + *name, *rec, *act})
		}
	}
	// Every other collation a column or index of the application uses.
	rows, err := env.Pool.Query(ctx, `
		SELECT DISTINCT c.collname, c.collversion, pg_collation_actual_version(c.oid)
		FROM pg_attribute a
		JOIN pg_class cl ON cl.oid = a.attrelid AND cl.relkind IN ('r', 'p', 'm', 'i')
		JOIN pg_namespace n ON n.oid = cl.relnamespace
		JOIN pg_collation c ON c.oid = a.attcollation
		WHERE NOT a.attisdropped AND a.attcollation <> 0
		  AND n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'
		  AND c.collversion IS NOT NULL
		ORDER BY 1`)
	if err != nil {
		return scorecard.Result{}, fmt.Errorf("read collation versions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var cn string
		var r, a *string
		if err := rows.Scan(&cn, &r, &a); err != nil {
			return scorecard.Result{}, err
		}
		if r == nil || a == nil {
			continue
		}
		checked++
		if *r != *a {
			mismatches = append(mismatches, collationMismatch{cn, *r, *a})
		}
	}
	if err := rows.Err(); err != nil {
		return scorecard.Result{}, err
	}
	return decideCollation(mismatches, checked)
}

// ---- transaction ID and multixact age ----

type ageFacts struct{ XIDAge, MultixactAge int64 }

func decideWraparound(f ageFacts) (scorecard.Result, error) {
	worst := max(f.XIDAge, f.MultixactAge)
	detail := fmt.Sprintf("Transaction ID age %s, multixact age %s (the stop is at about 2.1 billion).", billions(f.XIDAge), billions(f.MultixactAge))
	switch {
	case worst >= ageFailing:
		return scorecard.Found(scorecard.StatusFailing, "high", detail+" Vacuum cannot keep up: find what holds it back (open or prepared transactions, replication slots) and run VACUUM (FREEZE) on the oldest tables.", f.XIDAge, f.MultixactAge)
	case worst >= ageWarn:
		return scorecard.Found(scorecard.StatusWarning, "rising", detail+" Check for long open transactions and that autovacuum is running.", f.XIDAge, f.MultixactAge)
	}
	return scorecard.Pass("ok", detail, f.XIDAge, f.MultixactAge)
}

func billions(n int64) string { return fmt.Sprintf("%.2f billion", float64(n)/1e9) }

func checkDBWraparound(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	var f ageFacts
	err := env.Pool.QueryRow(ctx, `
		SELECT age(datfrozenxid)::bigint, mxid_age(datminmxid)::bigint FROM pg_database WHERE datname = current_database()`).Scan(&f.XIDAge, &f.MultixactAge)
	if err != nil {
		return scorecard.Result{}, fmt.Errorf("read transaction age: %w", err)
	}
	return decideWraparound(f)
}

// ---- open and prepared transactions ----

type txFacts struct {
	// OldestOpen is the age of the oldest open transaction of another
	// backend, zero when there is none.
	OldestOpen time.Duration
	// OldestPrepared is the age of the oldest prepared transaction, zero when
	// there is none; Prepared counts those older than longTxAge.
	OldestPrepared time.Duration
	Prepared       int
}

func decideTransactions(f txFacts) (scorecard.Result, error) {
	switch {
	case f.Prepared > 0:
		return scorecard.Found(scorecard.StatusWarning, "prepared", fmt.Sprintf(
			"%d prepared transaction(s) are older than an hour (the oldest %s). Nobody finished them, and they hold back vacuum. Finish them with COMMIT PREPARED or ROLLBACK PREPARED (see pg_prepared_xacts).",
			f.Prepared, roundDuration(f.OldestPrepared)), f.Prepared, roundDuration(f.OldestPrepared).String())
	case f.OldestOpen > longTxAge:
		return scorecard.Found(scorecard.StatusWarning, "open", fmt.Sprintf(
			"A transaction has been open for %s. It holds back vacuum; find it in pg_stat_activity and end the session if it is stuck.", roundDuration(f.OldestOpen)),
			roundDuration(f.OldestOpen).String())
	}
	return scorecard.Pass("ok", "No transaction has been open or prepared for more than an hour.")
}

func roundDuration(d time.Duration) time.Duration { return d.Round(time.Minute) }

func checkDBTransactions(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	var f txFacts
	var open, prepared *float64
	// Other sessions' rows are visible to a role with pg_read_all_stats; a
	// plain application role sees only its own, which is all it can check.
	err := env.Pool.QueryRow(ctx, `
		SELECT
		  (SELECT extract(epoch FROM clock_timestamp() - min(xact_start)) FROM pg_stat_activity
		    WHERE xact_start IS NOT NULL AND pid <> pg_backend_pid() AND backend_type = 'client backend'),
		  (SELECT extract(epoch FROM clock_timestamp() - min(prepared)) FROM pg_prepared_xacts),
		  (SELECT count(*) FROM pg_prepared_xacts WHERE prepared < clock_timestamp() - make_interval(secs => $1))`,
		longTxAge.Seconds()).Scan(&open, &prepared, &f.Prepared)
	if err != nil {
		return scorecard.Result{}, fmt.Errorf("read open transactions: %w", err)
	}
	if open != nil {
		f.OldestOpen = time.Duration(*open * float64(time.Second))
	}
	if prepared != nil {
		f.OldestPrepared = time.Duration(*prepared * float64(time.Second))
	}
	return decideTransactions(f)
}

// ---- replication slots ----

func decideReplicationSlots(inactive []string) (scorecard.Result, error) {
	if len(inactive) == 0 {
		return scorecard.Pass("ok", "No replication slot is inactive.")
	}
	list := strings.Join(inactive, ", ")
	return scorecard.Found(scorecard.StatusWarning, "inactive", fmt.Sprintf(
		"%d replication slot(s) are inactive (%s), so PostgreSQL keeps write-ahead log for them and the disk fills. Bring the reader back or drop the slot with pg_drop_replication_slot().", len(inactive), list),
		len(inactive), list)
}

func checkDBReplicationSlots(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	rows, err := env.Pool.Query(ctx, `SELECT slot_name FROM pg_replication_slots WHERE NOT active ORDER BY slot_name`)
	if err != nil {
		return scorecard.Result{}, fmt.Errorf("read replication slots: %w", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return scorecard.Result{}, err
	}
	return decideReplicationSlots(names)
}

// ---- TLS to a remote database ----

// lookupHost resolves a database host name; tests replace it.
var lookupHost = func(ctx context.Context, host string) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// sslRank orders the libpq sslmode values by strength.
var sslRank = map[string]int{"disable": 0, "allow": 1, "prefer": 2, "require": 3, "verify-ca": 4, "verify-full": 5}

// dbEndpoint is where the database URL points.
type dbEndpoint struct {
	Hosts   []string
	SSLMode string
}

// parseDBEndpoint reads hosts and sslmode from a postgres:// URL, falling
// back on PGHOST and PGSSLMODE like libpq does. A host that starts with "/"
// is a Unix socket directory; no host at all means the default socket.
func parseDBEndpoint(raw string, getenv func(string) string) (dbEndpoint, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return dbEndpoint{}, errors.New("the database URL cannot be parsed")
	}
	q := u.Query()
	hostList := u.Host
	if h := q.Get("host"); h != "" {
		hostList = h
	} else if i := strings.LastIndex(hostList, "@"); i >= 0 {
		hostList = hostList[i+1:]
	}
	if hostList == "" {
		hostList = getenv("PGHOST")
	}
	ep := dbEndpoint{SSLMode: q.Get("sslmode")}
	if ep.SSLMode == "" {
		ep.SSLMode = getenv("PGSSLMODE")
	}
	if ep.SSLMode == "" {
		ep.SSLMode = "prefer"
	}
	for _, h := range strings.Split(hostList, ",") {
		h = strings.TrimSpace(h)
		if strings.HasPrefix(h, "[") { // [::1]:5432
			if end := strings.Index(h, "]"); end > 0 {
				h = h[1:end]
			}
		} else if strings.HasPrefix(h, "/") || strings.Count(h, ":") > 1 {
			// socket path or bare IPv6 address: leave as is
		} else if i := strings.LastIndex(h, ":"); i >= 0 {
			h = h[:i]
		}
		if h == "" {
			h = "/var/run/postgresql" // libpq's default socket
		}
		ep.Hosts = append(ep.Hosts, h)
	}
	return ep, nil
}

// hostClass says how far a database host is.
type hostClass int

const (
	hostLocal   hostClass = iota // Unix socket or loopback: traffic stays on this machine
	hostPrivate                  // a private or link-local address: a LAN or a container network
	hostPublic                   // anything else
	hostUnknown                  // does not resolve
)

func isPrivateAddr(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsPrivate() || a.IsLinkLocalUnicast() || netip.MustParsePrefix("100.64.0.0/10").Contains(a)
}

func classifyHost(ctx context.Context, host string) hostClass {
	if strings.HasPrefix(host, "/") || strings.EqualFold(host, "localhost") {
		return hostLocal
	}
	addrs := []netip.Addr(nil)
	if a, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{a}
	} else {
		var lerr error
		if addrs, lerr = lookupHost(ctx, host); lerr != nil || len(addrs) == 0 {
			return hostUnknown
		}
	}
	class := hostLocal
	for _, a := range addrs {
		a = a.Unmap()
		switch {
		case a.IsLoopback():
		case isPrivateAddr(a):
			class = max(class, hostPrivate)
		default:
			class = max(class, hostPublic)
		}
	}
	return class
}

// decideTLS: a socket or loopback host is local and needs no TLS. Any other
// host needs sslmode=verify-full. Short of it, a host on a private network
// (a compose service, a LAN, a VPN) is a warning and a public host is failing,
// because only the latter is reachable by strangers on the path.
func decideTLS(ep dbEndpoint, classes []hostClass) (scorecard.Result, error) {
	worst := hostLocal
	for _, c := range classes {
		worst = max(worst, c)
	}
	mode := ep.SSLMode
	rank, known := sslRank[mode]
	if !known {
		rank = 0
	}
	switch {
	case worst == hostLocal:
		return scorecard.Pass("local", "The database is on this machine (socket or loopback), so the connection does not leave it.")
	case rank >= sslRank["verify-full"]:
		return scorecard.Pass("verified", "The database connection verifies the server certificate and host name (sslmode=verify-full).")
	}
	host := strings.Join(ep.Hosts, ", ")
	hint := fmt.Sprintf("Set sslmode=verify-full (and sslrootcert) in %s and enable TLS on PostgreSQL.", "DESKDB_DATABASE_URL")
	switch worst {
	case hostPublic:
		return scorecard.Found(scorecard.StatusFailing, "public", fmt.Sprintf("The database at %s is reached over a public network with sslmode=%s, so the connection can be read or redirected. %s", host, mode, hint), host, mode)
	default: // private, or unknown: do not fail what cannot be shown to be public
		return scorecard.Found(scorecard.StatusWarning, "private", fmt.Sprintf("The database at %s is reached over a private network with sslmode=%s: other machines on that network can read or redirect it. %s", host, mode, hint), host, mode)
	}
}

func checkDBTLS(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	ep, err := parseDBEndpoint(env.Cfg.DatabaseURL, os.Getenv)
	if err != nil {
		return scorecard.Result{}, err
	}
	classes := make([]hostClass, len(ep.Hosts))
	for i, h := range ep.Hosts {
		classes[i] = classifyHost(ctx, h)
	}
	return decideTLS(ep, classes)
}

// ---- clock ----

// clockNow reads the app clock; tests replace it.
var clockNow = time.Now

// decideClock compares the database clock with the app clock at the middle of
// the round trip. Half the round trip is the most the reading can be off by,
// so it is taken off the difference first.
func decideClock(before, dbTime, after time.Time) (scorecard.Result, error) {
	rtt := after.Sub(before)
	skew := dbTime.Sub(before.Add(rtt / 2))
	abs := skew
	if abs < 0 {
		abs = -abs
	}
	abs = max(0, abs-rtt/2)
	secs := skew.Seconds()
	if abs > maxClockSkew {
		dir := "ahead of"
		if skew < 0 {
			dir = "behind"
		}
		return scorecard.Found(scorecard.StatusWarning, "skew", fmt.Sprintf(
			"The database clock is %.0f seconds %s the app clock (more than 30). Synchronise both machines with NTP (chrony or systemd-timesyncd).", abs.Seconds(), dir), abs.Seconds(), skew < 0)
	}
	return scorecard.Pass("ok", fmt.Sprintf("The database and app clocks differ by %.1f seconds.", secs), secs)
}

func checkDBClock(ctx context.Context, env *scorecard.CheckEnv) (scorecard.Result, error) {
	return clockCheck(ctx, env.Pool)
}

func clockCheck(ctx context.Context, pool *pgxpool.Pool) (scorecard.Result, error) {
	before := clockNow()
	var dbTime time.Time
	if err := pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&dbTime); err != nil {
		return scorecard.Result{}, fmt.Errorf("read the database clock: %w", err)
	}
	return decideClock(before, dbTime, clockNow())
}

// dbHealthDocsDE points the German findings to the documentation.
const dbHealthDocsDE = "Siehe docs/OPERATIONS.md, „Database health checks“."

// wraparoundDE writes the age finding in German, with the hint appended.
func wraparoundDE(a []any, hint string) string {
	return fmt.Sprintf("Alter der Transaktions-ID %s Mrd., Alter der Multixacts %s Mrd. (der Stopp liegt bei etwa 2,1 Mrd.).%s",
		scorecard.Decimal(scorecard.Num(a[0])/1e9, 2), scorecard.Decimal(scorecard.Num(a[1])/1e9, 2), hint)
}
