// Package sqlaccess is read-only SQL for agents (M6-A15, docs/SQL.md).
//
// A workspace owner can open a base to SQL. Its tables then appear as views
// in a schema of their own (views.go), and the MCP tool deskdb_run_sql runs
// one statement at a time on them (run.go).
//
// The boundary is PostgreSQL's privilege system, not a parser: the statement
// runs on a connection whose login role, deskdb_sql, can read nothing but
// those views, in a read-only transaction with a short timeout. The views
// read rows only while the server holds a lease for that base on that very
// connection, so a statement that names another base's views reads nothing.
// The server keeps a single deskdb_sql connection, so statements run one
// after another and no second session of the role exists to watch.
//
// At startup, and before a base is switched on, a self-check (selfcheck.go)
// proves from the catalog that the role can do no more than that. If it
// fails, SQL is unavailable on the whole instance.
package sqlaccess

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Options builds a Service.
type Options struct {
	// Pool is the server's own pool (deskdb_app).
	Pool *pgxpool.Pool
	// URL is DESKDB_SQL_DATABASE_URL. Empty: SQL is unavailable.
	URL     string
	Profile kernel.Profile
	// Personal tells which fields are personal data (tables.Service.Personal).
	Personal PersonalFields
	// MaxResponseBytes is the response cap of an MCP answer (A08), read
	// before each statement. Nil: the default.
	MaxResponseBytes func(ctx context.Context) int
	Log              *slog.Logger
}

// Service runs statements and keeps the views.
type Service struct {
	opts    Options
	timeout time.Duration

	// slot is held by the statement that uses the connection.
	slot chan struct{}
	conn *pgx.Conn
	pid  uint32

	checkMu  sync.Mutex
	checked  time.Time
	failures []Failure
	checkErr error

	now func() time.Time
}

// recheckAfter is how long a passed self-check is trusted.
const recheckAfter = 5 * time.Minute

// busyWait is how long a statement waits for the connection.
const busyWait = 5 * time.Second

// New creates the service. It connects nothing until the first statement.
func New(opts Options) *Service {
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	s := &Service{opts: opts, timeout: TimeoutFor(opts.Profile), slot: make(chan struct{}, 1), now: time.Now}
	return s
}

// TimeoutFor is the statement timeout of a profile.
func TimeoutFor(p kernel.Profile) time.Duration {
	if p == kernel.ProfilePi {
		return 5 * time.Second
	}
	return 10 * time.Second
}

// Configured reports whether DESKDB_SQL_DATABASE_URL is set.
func (s *Service) Configured() bool { return s != nil && s.opts.URL != "" }

// Start forgets the leases of an earlier run and runs the self-check once.
// A failed check is logged; it does not stop the server.
func (s *Service) Start(ctx context.Context) error {
	if _, err := s.opts.Pool.Exec(ctx, `DELETE FROM deskdb.sql_leases WHERE pid NOT IN (SELECT pid FROM pg_stat_activity WHERE pid IS NOT NULL)`); err != nil {
		return fmt.Errorf("sqlaccess: clear the leases: %w", err)
	}
	if !s.Configured() {
		return nil
	}
	if f, err := s.check(ctx, true); err != nil {
		s.opts.Log.Warn("sqlaccess: the self-check could not run", "err", err)
	} else if len(f) > 0 {
		s.opts.Log.Warn("sqlaccess: SQL access is unavailable: the role deskdb_sql can do more than read the SQL views", "failures", fmt.Sprint(f))
	}
	return nil
}

// Close closes the connection.
func (s *Service) Close() {
	if s == nil {
		return
	}
	select {
	case s.slot <- struct{}{}:
		s.dropConn(context.Background())
		<-s.slot
	case <-time.After(busyWait):
	}
}

// check runs the self-check, or returns the last result while it is fresh.
func (s *Service) check(ctx context.Context, force bool) ([]Failure, error) {
	s.checkMu.Lock()
	defer s.checkMu.Unlock()
	if !force && !s.checked.IsZero() && s.checkErr == nil && s.now().Sub(s.checked) < recheckAfter {
		return s.failures, nil
	}
	f, err := SelfCheck(ctx, s.opts.Pool)
	s.checked, s.failures, s.checkErr = s.now(), f, err
	return f, err
}

// Unavailable says why SQL cannot be used on this instance, or "" when it
// can.
func (s *Service) Unavailable(ctx context.Context) string {
	if !s.Configured() {
		return "SQL access is not set up on this instance: DESKDB_SQL_DATABASE_URL is not set (docs/SQL.md)."
	}
	f, err := s.check(ctx, false)
	if err != nil {
		s.opts.Log.Error("sqlaccess: self-check", "err", err)
		return "SQL access is unavailable: the server could not check the role deskdb_sql."
	}
	if len(f) > 0 {
		return "SQL access is unavailable: the self-check of the role deskdb_sql failed (" + f[0].String() + ")."
	}
	return ""
}

// Setting is the SQL access of one base.
type Setting struct {
	Enabled bool
	// Personal is the option of M6-A21: personal fields in the views.
	Personal bool
}

// settingOf reads a base's setting; a base without a row has SQL off.
func settingOf(ctx context.Context, q db.Querier, baseID uuid.UUID) (Setting, string, error) {
	var st Setting
	var fp string
	err := q.QueryRow(ctx, `SELECT enabled, personal_data, fingerprint FROM deskdb.sql_bases WHERE base_id = $1`, baseID).
		Scan(&st.Enabled, &st.Personal, &fp)
	if errors.Is(err, pgx.ErrNoRows) {
		return Setting{}, "", nil
	}
	if err != nil {
		return Setting{}, "", fmt.Errorf("sqlaccess: read the setting: %w", err)
	}
	return st, fp, nil
}

// EnabledBases lists the bases with SQL on, of those given.
func (s *Service) EnabledBases(ctx context.Context, baseIDs []uuid.UUID) (map[uuid.UUID]bool, error) {
	out := map[uuid.UUID]bool{}
	if len(baseIDs) == 0 {
		return out, nil
	}
	rows, err := s.opts.Pool.Query(ctx, `SELECT base_id FROM deskdb.sql_bases WHERE enabled AND base_id = ANY($1)`, baseIDs)
	if err != nil {
		return nil, fmt.Errorf("sqlaccess: read the settings: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("sqlaccess: read the settings: %w", err)
	}
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// lockKey serialises the build of a base's views with the schema changes
// that drop them.
func lockKey(baseID uuid.UUID) string { return "sqlaccess:" + baseID.String() }

// lockViews takes that lock until tx ends. It comes before the row of the base
// in deskdb.sql_bases, always: taken the other way round, a change of the
// setting and a schema change wait for each other.
func lockViews(ctx context.Context, tx pgx.Tx, baseID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey(baseID)); err != nil {
		return fmt.Errorf("sqlaccess: lock the views: %w", err)
	}
	return nil
}

// ensureViews builds the views of a base when they are stale or missing and
// returns their layout.
func (s *Service) ensureViews(ctx context.Context, baseID uuid.UUID) (*Layout, error) {
	var out *Layout
	err := pgx.BeginFunc(ctx, s.opts.Pool, func(tx pgx.Tx) error {
		if err := lockViews(ctx, tx, baseID); err != nil {
			return err
		}
		st, stored, err := settingOf(ctx, tx, baseID)
		if err != nil {
			return err
		}
		if !st.Enabled {
			return kernel.Forbidden("SQL access is off for this base.")
		}
		l, err := loadLayout(ctx, tx, s.opts.Personal, baseID, st.Personal)
		if err != nil {
			return err
		}
		if l.Deleted {
			return kernel.NotFound("base")
		}
		ddl := l.ddl()
		fp := fingerprint(ddl)
		out = l
		if fp == stored {
			var n int
			err := tx.QueryRow(ctx, `
				SELECT count(*) FROM pg_class c WHERE c.relnamespace = to_regnamespace($1) AND c.relkind = 'v'`, l.Schema).Scan(&n)
			if err != nil {
				return fmt.Errorf("sqlaccess: count the views: %w", err)
			}
			if n == len(l.Views) {
				return nil
			}
		}
		if err := db.ExecAsBases(ctx, tx, ddl...); err != nil {
			return fmt.Errorf("sqlaccess: build the views: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.sql_bases SET fingerprint = $2 WHERE base_id = $1`, baseID, fp); err != nil {
			return fmt.Errorf("sqlaccess: store the fingerprint: %w", err)
		}
		return nil
	})
	return out, err
}

// dropViews drops the views of a base in tx and marks them stale.
func dropViews(ctx context.Context, tx pgx.Tx, baseID uuid.UUID) error {
	var schema string
	var on bool
	err := tx.QueryRow(ctx, `
		SELECT b.schema_name, EXISTS (SELECT 1 FROM deskdb.sql_bases s WHERE s.base_id = b.id)
		FROM deskdb.bases b WHERE b.id = $1`, baseID).Scan(&schema, &on)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("sqlaccess: read the base: %w", err)
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT to_regnamespace($1) IS NOT NULL`, viewSchema(schema)).Scan(&exists); err != nil {
		return fmt.Errorf("sqlaccess: look for the views: %w", err)
	}
	if !on && !exists {
		return nil
	}
	// Wait for a build of the views that is under way, so that what it made
	// is dropped too.
	if err := lockViews(ctx, tx, baseID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DROP SCHEMA IF EXISTS `+sqlbuilder.Ident(viewSchema(schema))+` CASCADE`); err != nil {
		return fmt.Errorf("sqlaccess: drop the views: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE deskdb.sql_bases SET fingerprint = '' WHERE base_id = $1`, baseID); err != nil {
		return fmt.Errorf("sqlaccess: mark the views stale: %w", err)
	}
	return nil
}

// BeforeStorageChange drops a base's views before a column or table they
// read is dropped or retyped (tables.Service.OnStorageChange).
func (s *Service) BeforeStorageChange(ctx context.Context, tx pgx.Tx, baseID uuid.UUID) error {
	return dropViews(ctx, tx, baseID)
}

// BeforePurge drops a base's views when the base is purged
// (bases.Service.OnPurge); the setting goes with the base.
func (s *Service) BeforePurge(ctx context.Context, tx pgx.Tx, baseID uuid.UUID) error {
	return dropViews(ctx, tx, baseID)
}

// Describe returns the layout of a base's views as they are or would be,
// without building them.
func (s *Service) Describe(ctx context.Context, baseID uuid.UUID) (*Layout, error) {
	st, _, err := settingOf(ctx, s.opts.Pool, baseID)
	if err != nil {
		return nil, err
	}
	return loadLayout(ctx, s.opts.Pool, s.opts.Personal, baseID, st.Personal)
}
