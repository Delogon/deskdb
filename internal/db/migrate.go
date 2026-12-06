package db

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/migrations"
)

// Migration is one versioned SQL file.
type Migration struct {
	Version  int64
	Name     string
	Checksum string
}

// Migrations is the ordered set of embedded migrations.
type Migrations struct {
	list []Migration
	sql  map[int64]string
}

// LoadMigrations reads and orders every embedded migration. It fails on a
// duplicate version number, which would make the schema ambiguous.
func LoadMigrations() (*Migrations, error) {
	return load(migrations.FS)
}

// LoadMigrationsFrom reads migrations from fsys instead of the embedded set.
// Tests use it to apply a set of their own.
func LoadMigrationsFrom(fsys fs.FS) (*Migrations, error) { return load(fsys) }

func load(fsys fs.FS) (*Migrations, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	m := &Migrations{sql: map[int64]string{}}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".sql") {
			continue
		}
		versionText, _, ok := strings.Cut(name, "_")
		if !ok {
			return nil, fmt.Errorf("migration %s: name must be NNNN_description.sql", name)
		}
		version, err := strconv.ParseInt(versionText, 10, 64)
		if err != nil || version < 1 {
			return nil, fmt.Errorf("migration %s: version must be a positive number", name)
		}
		if _, dup := m.sql[version]; dup {
			return nil, fmt.Errorf("migration %s: version %d is used twice", name, version)
		}
		body, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("migration %s: %w", name, err)
		}
		sum := sha256.Sum256(body)
		m.sql[version] = string(body)
		m.list = append(m.list, Migration{
			Version:  version,
			Name:     strings.TrimSuffix(name, ".sql"),
			Checksum: hex.EncodeToString(sum[:]),
		})
	}
	if len(m.list) == 0 {
		return nil, errors.New("no migrations found")
	}
	sort.Slice(m.list, func(i, j int) bool { return m.list[i].Version < m.list[j].Version })
	return m, nil
}

// UpTo returns the migrations with a version of at most max. Tests use it to
// build the schema of an earlier release.
func (m *Migrations) UpTo(max int64) *Migrations {
	out := &Migrations{sql: map[int64]string{}}
	for _, mig := range m.list {
		if mig.Version <= max {
			out.list = append(out.list, mig)
			out.sql[mig.Version] = m.sql[mig.Version]
		}
	}
	return out
}

// All returns the migrations in order.
func (m *Migrations) All() []Migration { return m.list }

// migrationLockKey identifies this application's schema lock. Any int64 would
// do, as long as every process that migrates uses the same one.
const migrationLockKey int64 = 0x6465736B64623031

const bootstrapSQL = `CREATE SCHEMA IF NOT EXISTS deskdb;
CREATE TABLE IF NOT EXISTS deskdb.schema_migrations (
    version    bigint PRIMARY KEY,
    name       text NOT NULL,
    checksum   text NOT NULL,
    applied_at timestamptz NOT NULL DEFAULT now()
);`

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// applied returns the migrations recorded in the database.
func applied(ctx context.Context, q querier) (map[int64]Migration, error) {
	rows, err := q.Query(ctx, "SELECT version, name, checksum FROM deskdb.schema_migrations")
	if err != nil {
		return nil, fmt.Errorf("read applied migrations: %w", err)
	}
	defer rows.Close()
	out := map[int64]Migration{}
	for rows.Next() {
		var mig Migration
		if err := rows.Scan(&mig.Version, &mig.Name, &mig.Checksum); err != nil {
			return nil, fmt.Errorf("read applied migrations: %w", err)
		}
		out[mig.Version] = mig
	}
	return out, rows.Err()
}

// Status compares the embedded migrations with the database and returns the
// ones not yet applied, in order. It is an error if the database knows a
// migration this build does not, or if an applied file has changed since.
func (m *Migrations) Status(ctx context.Context, pool *pgxpool.Pool) (pending []Migration, err error) {
	done, err := applied(ctx, pool)
	if err != nil {
		return nil, err
	}
	for _, known := range done {
		if _, ours := m.sql[known.Version]; !ours {
			return nil, fmt.Errorf("database has migration %d (%s) that this build does not know; refusing to run against a newer schema",
				known.Version, known.Name)
		}
	}
	for _, mig := range m.list {
		rec, ok := done[mig.Version]
		if !ok {
			pending = append(pending, mig)
			continue
		}
		if rec.Checksum != mig.Checksum {
			return nil, fmt.Errorf("migration %d (%s) was changed after it was applied", mig.Version, mig.Name)
		}
	}
	return pending, nil
}

// Apply runs every pending migration and returns the versions it applied. Each
// migration runs in its own transaction, and a session lock keeps other
// processes from migrating at the same time.
func (m *Migrations) Apply(ctx context.Context, pool *pgxpool.Pool) (appliedVersions []int64, err error) {
	// A dedicated connection: migrations may run longer than the pool's
	// statement timeout, and the session lock must live on one connection.
	cfg := pool.Config().ConnConfig.Copy()
	cfg.RuntimeParams = maps.Clone(cfg.RuntimeParams)
	cfg.RuntimeParams["statement_timeout"] = "0"
	// The database's default lock timeout (migration 0047) must not cut short
	// the wait for another migrating process.
	cfg.RuntimeParams["lock_timeout"] = "0"
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open migration connection: %w", err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()

	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", migrationLockKey); err != nil {
		return nil, fmt.Errorf("lock migrations: %w", err)
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, uerr := conn.Exec(unlockCtx, "SELECT pg_advisory_unlock($1)", migrationLockKey); uerr != nil && err == nil {
			err = fmt.Errorf("unlock migrations: %w", uerr)
		}
	}()

	if _, err := conn.Exec(ctx, bootstrapSQL); err != nil {
		return nil, fmt.Errorf("prepare migrations table: %w", err)
	}
	done, err := applied(ctx, conn)
	if err != nil {
		return nil, err
	}

	var highest int64
	for v := range done {
		highest = max(highest, v)
	}
	for _, mig := range m.list {
		rec, ok := done[mig.Version]
		if ok {
			if rec.Checksum != mig.Checksum {
				return appliedVersions, fmt.Errorf("migration %d (%s) was changed after it was applied", mig.Version, mig.Name)
			}
			continue
		}
		if mig.Version < highest {
			// Applied after a higher version: a release was skipped or
			// numbers were reused. Say so, so that nobody finds out later.
			slog.Default().Warn("applying a migration that is older than one already applied",
				"version", mig.Version, "name", mig.Name, "highestApplied", highest)
		}
		if err := applyOne(ctx, conn, mig, m.sql[mig.Version]); err != nil {
			return appliedVersions, err
		}
		appliedVersions = append(appliedVersions, mig.Version)
	}
	// M5-S09: the grants follow the schema, however it got here.
	if err := SyncRoles(ctx, conn); err != nil {
		return appliedVersions, err
	}
	return appliedVersions, nil
}

func applyOne(ctx context.Context, conn *pgx.Conn, mig Migration, file string) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("migration %d: begin: %w", mig.Version, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Unqualified names in a migration resolve inside our schema.
	if _, err := tx.Exec(ctx, "SET LOCAL search_path = deskdb"); err != nil {
		return fmt.Errorf("migration %d: %w", mig.Version, err)
	}
	if _, err := tx.Exec(ctx, file); err != nil {
		return fmt.Errorf("migration %d (%s): %w", mig.Version, mig.Name, err)
	}
	if _, err := tx.Exec(ctx,
		"INSERT INTO deskdb.schema_migrations (version, name, checksum) VALUES ($1, $2, $3)",
		mig.Version, mig.Name, mig.Checksum); err != nil {
		return fmt.Errorf("migration %d: record: %w", mig.Version, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("migration %d: commit: %w", mig.Version, err)
	}
	return nil
}
