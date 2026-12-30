package pgconn

// PC04: what the job KindAppDB does in maintain. PostgreSQL has no quota per
// database, so the size limit is advisory: above it an alert is raised, above
// 110 % new sessions are read-only by default, which the owner of the
// database could undo.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/settings"
)

// KeyAppSize is the alert of app databases above their size limit.
const KeyAppSize = "pgconn.appdb_size"

func init() {
	alerts.Define(alerts.Def{
		Key: KeyAppSize, Path: "/admin/scorecard",
		EN: alerts.Text{
			Title: "An app database is larger than its limit",
			Body: "Above the size limit: {databases}. Above 110 % of it, new sessions cannot write. " +
				"Delete data or raise the limit (docs/POSTGRES.md).",
		},
		DE: alerts.Text{
			Title: "Eine App-Datenbank ist größer als ihr Limit",
			Body: "Über dem Größenlimit: {databases}. Über 110 % davon können neue Sitzungen nicht schreiben. " +
				"Löschen Sie Daten oder erhöhen Sie das Limit (docs/POSTGRES.md).",
		},
	})
}

// The reasons an app database is read-only.
const (
	readOnlySize = "size"
	readOnlyDisk = "disk"
)

// The disk guard runs in the server, this job in maintain: the server writes
// down what the guard found.
const (
	diskStateKey = "pgconn.state.disk"
	// diskStateAge is how long a report that the disk is nearly full counts.
	// The server writes it again every minute while it holds.
	diskStateAge = 15 * time.Minute
)

type diskState struct {
	Low bool      `json:"low"`
	At  time.Time `json:"at"`
}

// NoteDisk is called by the server after each check of the disk guard. low
// is true from the warning line on, so that app databases stop taking writes
// before DeskDB does at the critical line.
func (a *AppDatabases) NoteDisk(ctx context.Context, low bool) {
	a.diskMu.Lock()
	defer a.diskMu.Unlock()
	now := time.Now()
	first := a.diskWritten.IsZero()
	changed := low != a.diskLow
	if first {
		var st diskState
		if _, err := settings.ReadState(ctx, a.s.pool, diskStateKey, &st); err != nil {
			return
		}
		changed = low != st.Low
		if !low && !st.Low {
			a.diskWritten = now
			return
		}
	}
	// While the disk stays low the report is renewed once a minute.
	renew := low && now.Sub(a.diskWritten) >= time.Minute
	if !changed && !renew {
		return
	}
	if err := settings.WriteState(ctx, a.s.pool, diskStateKey, diskState{Low: low, At: now}); err != nil {
		a.log.Warn("pgconn: could not record the disk's state for app databases", "err", err)
		return
	}
	a.diskLow, a.diskWritten = low, now
	if changed {
		if _, err := a.job.Enqueue(ctx, a.s.pool, struct{}{}); err != nil {
			a.log.Warn("pgconn: could not queue the check of the app databases", "err", err)
		}
	}
}

func (a *AppDatabases) run(ctx context.Context, _ jobs.Job[struct{}]) error {
	err := a.Maintain(ctx)
	if errors.Is(err, ErrNotManager) {
		return jobs.Skip(notManager)
	}
	return err
}

// Maintain writes the include file of pg_hba.conf, drops what is due, and
// measures every database. It is safe to repeat.
func (a *AppDatabases) Maintain(ctx context.Context) error {
	m := a.s.Manager
	if err := a.syncHBA(ctx, m.pool, true); err != nil {
		// Not a failed job: an install that has not run the grant yet would
		// collect one every five minutes.
		a.log.Warn("pgconn: the include file of pg_hba.conf could not be written", "err", err)
	}
	if err := m.ready(ctx); err != nil {
		return err
	}
	errs := []error{m.sweepCopies(ctx), a.expire(ctx)}

	var st diskState
	if _, err := settings.ReadState(ctx, m.pool, diskStateKey, &st); err != nil {
		errs = append(errs, err)
	}
	diskLow := st.Low && time.Since(st.At) < diskStateAge

	ids, err := collect[uuid.UUID](ctx, m.pool, `SELECT id FROM deskdb.app_databases WHERE state <> 'dropping' ORDER BY slug`)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, id := range ids {
		if err := a.measure(ctx, id, diskLow); err != nil {
			errs = append(errs, err)
		}
	}
	errs = append(errs, a.noteSizes(ctx), a.alert(ctx)) // PC07: noteSizes
	return errors.Join(errs...)
}

// expire drops the databases whose seven days are over.
func (a *AppDatabases) expire(ctx context.Context) error {
	const due = `state = 'disabled' AND disabled_at <= now() - $1 * interval '1 second'`
	ids, err := collect[uuid.UUID](ctx, a.s.pool, `SELECT id FROM deskdb.app_databases WHERE `+due, appKeep.Seconds())
	if err != nil {
		return err
	}
	var errs []error
	for _, id := range ids {
		err := pgx.BeginFunc(ctx, a.s.pool, func(tx pgx.Tx) error {
			var login uuid.UUID
			var slug string
			err := tx.QueryRow(ctx, `SELECT login_id, slug FROM deskdb.app_databases WHERE id = $2 AND `+due+` FOR UPDATE`,
				appKeep.Seconds(), id).Scan(&login, &slug)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil // brought back meanwhile
			}
			if err != nil {
				return err
			}
			return a.drop(ctx, tx, id, login, slug, nil, false)
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("pgconn: drop an app database that is due: %w", err))
		}
	}
	return errors.Join(errs...)
}

// drop marks an app database for removal and records it. actor is nil when
// its seven days are over.
func (a *AppDatabases) drop(ctx context.Context, tx pgx.Tx, id, login uuid.UUID, slug string, actor *uuid.UUID, noBackup bool) error {
	if err := a.s.Logins.Drop(ctx, tx, login); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE deskdb.app_databases SET state = 'dropping' WHERE id = $1`, id); err != nil {
		return fmt.Errorf("pgconn: drop the app database: %w", err)
	}
	return recordApp(ctx, tx, audit.AppDatabaseDrop, actor, id, slug, map[string]any{"finalBackup": a.backups != nil && !noBackup})
}

func recordApp(ctx context.Context, tx pgx.Tx, action audit.Action, actor *uuid.UUID, id uuid.UUID, slug string, details map[string]any) error {
	d := map[string]any{"name": slug, "database": "app_" + slug}
	for k, v := range details {
		d[k] = v
	}
	return audit.Record(ctx, tx, audit.Entry{Action: action, ActorID: actor, ObjectType: "app_database", ObjectID: id.String(), Details: d})
}

// measure reads the size of one database and makes it read-only, or lets it
// write again. It holds the login's lock, so that no other job works on the
// login meanwhile.
func (a *AppDatabases) measure(ctx context.Context, id uuid.UUID, diskLow bool) error {
	m := a.s.Manager
	var login uuid.UUID
	err := m.pool.QueryRow(ctx, `SELECT login_id FROM deskdb.app_databases WHERE id = $1`, id).Scan(&login)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = m.withLogin(ctx, login, false, func(conn *pgx.Conn) error {
		l, err := readLogin(ctx, conn, login, "")
		if kernel.AsNotFound(err) {
			return nil
		}
		if err != nil || l.State == StateDropping || l.validate() != nil {
			return err
		}
		if r, err := readRole(ctx, conn, l.Role); err != nil || r == nil || r.foreign != "" {
			return err
		}
		have, err := databaseOwner(ctx, m.pool, l.Database)
		if err != nil || have != l.Role {
			return err // not made yet, or gone: the check says so
		}
		if err := m.openDatabase(ctx, l.Database, l.Role); err != nil {
			return err
		}
		var limit *int64
		var was string
		if err := conn.QueryRow(ctx, `SELECT size_limit_bytes, read_only_reason FROM deskdb.app_databases WHERE id = $1`, id).
			Scan(&limit, &was); err != nil {
			return err
		}
		var size int64
		var on bool
		err = AsLogin(ctx, m.pool, l, func(ctx context.Context, c *pgx.Conn) error {
			return c.QueryRow(ctx, `
				SELECT pg_database_size(d.oid),
				       EXISTS (SELECT 1 FROM pg_db_role_setting s WHERE s.setdatabase = d.oid AND s.setrole = 0
				               AND 'default_transaction_read_only=on' = ANY (s.setconfig))
				FROM pg_database d WHERE d.datname = $1`, l.Database).Scan(&size, &on)
		})
		if err != nil {
			return fmt.Errorf("pgconn: measure %s: %w", l.Database, err)
		}
		want := readOnlyWant(size, limit, was, diskLow)
		// Only what this job set is taken back: the owner may have made the
		// database read-only itself.
		if (want != "" && !on) || (want == "" && was != "" && on) {
			if err := a.setReadOnly(ctx, conn, l, want != ""); err != nil {
				return err
			}
		}
		return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `
				UPDATE deskdb.app_databases SET size_bytes = $2, measured_at = now(), read_only_reason = $3 WHERE id = $1`, id, size, want); err != nil {
				return err
			}
			return m.repairSettings(ctx, tx, l) // the limit on temporary files follows the size
		})
	})
	return err
}

// readOnlyWant says why a database has to be read-only, or "". It becomes so
// above 110 % of the limit and stays until it is no longer above the limit.
func readOnlyWant(size int64, limit *int64, was string, diskLow bool) string {
	switch {
	case diskLow:
		return readOnlyDisk
	case limit == nil:
		return ""
	case size > *limit+*limit/10, was == readOnlySize && size > *limit:
		return readOnlySize
	}
	return ""
}

// setReadOnly changes the database's default and ends the sessions that still
// have the old one.
func (a *AppDatabases) setReadOnly(ctx context.Context, conn *pgx.Conn, l Login, on bool) error {
	d := sqlbuilder.Ident(l.Database)
	stmt := "ALTER DATABASE " + d + " RESET default_transaction_read_only"
	if on {
		stmt = "ALTER DATABASE " + d + " SET default_transaction_read_only = on"
	}
	err := AsLogin(ctx, a.s.Manager.pool, l, func(ctx context.Context, c *pgx.Conn) error {
		if _, err := c.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("pgconn: change whether %s takes writes: %w", l.Database, err)
		}
		_, err := c.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = $1 AND datname = $2`, l.Role, l.Database)
		if err != nil {
			return fmt.Errorf("pgconn: end the sessions of %s: %w", l.Database, err)
		}
		return nil
	})
	if err == nil {
		a.log.Info("pgconn: changed whether an app database takes writes", "database", l.Database, "readOnly", on)
	}
	return err
}

// alert names the databases above their limit, or clears the alert.
func (a *AppDatabases) alert(ctx context.Context) error {
	m := a.s.Manager
	if m.alerts == nil {
		return nil
	}
	rows, err := m.pool.Query(ctx, `
		SELECT slug, size_bytes, size_limit_bytes FROM deskdb.app_databases
		WHERE state <> 'dropping' AND size_bytes > size_limit_bytes ORDER BY slug`)
	if err != nil {
		return err
	}
	var over []string
	var slug string
	var size, limit int64
	if _, err := pgx.ForEachRow(rows, []any{&slug, &size, &limit}, func() error {
		over = append(over, fmt.Sprintf("app_%s (%s, limit %s)", slug, kernel.HumanBytes(size), kernel.HumanBytes(limit)))
		return nil
	}); err != nil {
		return err
	}
	if len(over) == 0 {
		return m.alerts.Clear(ctx, KeyAppSize)
	}
	slices.Sort(over)
	return m.alerts.Raise(ctx, KeyAppSize, alerts.SeverityWarning, map[string]any{"databases": strings.Join(over, ", ")})
}
