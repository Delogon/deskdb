package db

import (
	"context"
	"fmt"
	"maps"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Check is the outcome of one pre-flight check.
type Check struct {
	Name   string
	OK     bool
	Detail string
}

// Preflight runs the database checks that come before an upgrade and returns
// the pending migrations. It changes nothing. A failed check has OK false; the
// error is for failures to run the checks at all.
//
// Checks: the PostgreSQL version is supported, the role may create objects in
// the DeskDB schema (or the database), no other process holds the migration
// lock, and the database is not newer than this build (a migration or data
// layout that the build does not know).
func (m *Migrations) Preflight(ctx context.Context, pool *pgxpool.Pool) (pending []Migration, checks []Check, err error) {
	var num int
	if err := pool.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&num); err != nil {
		return nil, nil, fmt.Errorf("read PostgreSQL version: %w", err)
	}
	checks = append(checks, Check{
		Name: "PostgreSQL version", OK: num >= MinServerVersionNum,
		Detail: fmt.Sprintf("PostgreSQL %d.%d (%d or newer is required)", num/10000, num%10000/100, MinServerVersionNum/10000),
	})

	var canCreate bool
	if err := pool.QueryRow(ctx, `
		SELECT CASE WHEN to_regnamespace('deskdb') IS NOT NULL
		            THEN has_schema_privilege(current_user, 'deskdb', 'CREATE')
		            ELSE has_database_privilege(current_user, current_database(), 'CREATE') END`).Scan(&canCreate); err != nil {
		return nil, nil, fmt.Errorf("check privileges: %w", err)
	}
	priv := Check{Name: "privileges", OK: canCreate, Detail: "the database role may create and alter objects"}
	if !canCreate {
		priv.Detail = "the database role may not create objects in the deskdb schema (or the database); grant CREATE"
	}
	checks = append(checks, priv)

	free, err := migrationLockFree(ctx, pool)
	if err != nil {
		return nil, nil, err
	}
	lock := Check{Name: "migration lock", OK: free, Detail: "no other process is migrating"}
	if !free {
		lock.Detail = "another process holds the migration lock; wait until its `deskdb migrate` or server start-up has finished"
	}
	checks = append(checks, lock)

	var serr error
	var started bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('deskdb.schema_migrations') IS NOT NULL`).Scan(&started); err != nil {
		return nil, nil, fmt.Errorf("inspect the database: %w", err)
	}
	if started {
		pending, serr = m.Status(ctx, pool)
	} else {
		pending = m.All() // a new database: everything is pending
	}
	newer := Check{Name: "database version", OK: serr == nil, Detail: "the database is not newer than this build"}
	if serr != nil {
		newer.Detail = serr.Error()
	}
	if stored, lerr := StoredLayout(ctx, pool); lerr == nil && stored > LayoutVersion {
		newer.OK = false
		newer.Detail = fmt.Sprintf("the database has data layout %d, this build understands %d; upgrade DeskDB, do not downgrade the data", stored, LayoutVersion)
	}
	checks = append(checks, newer)
	return pending, checks, nil
}

// migrationLockFree reports whether the migration lock can be taken now.
func migrationLockFree(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return false, fmt.Errorf("check the migration lock: %w", err)
	}
	defer conn.Release()
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", migrationLockKey).Scan(&ok); err != nil {
		return false, fmt.Errorf("check the migration lock: %w", err)
	}
	if ok {
		if _, err := conn.Exec(ctx, "SELECT pg_advisory_unlock($1)", migrationLockKey); err != nil {
			return false, fmt.Errorf("release the migration lock: %w", err)
		}
	}
	return ok, nil
}

// DryRun applies every pending migration inside one transaction and rolls it
// back, so that nothing changes. It returns the versions that applied cleanly
// and the first failure, if any. Migrations run in a transaction anyway, so
// none may use CREATE INDEX CONCURRENTLY or anything else that cannot.
func (m *Migrations) DryRun(ctx context.Context, pool *pgxpool.Pool) ([]int64, error) {
	cfg := pool.Config().ConnConfig.Copy()
	cfg.RuntimeParams = maps.Clone(cfg.RuntimeParams)
	cfg.RuntimeParams["statement_timeout"] = "0"
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open migration connection: %w", err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("dry run: %w", err)
	}
	defer func() {
		rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = tx.Rollback(rbCtx)
	}()
	return m.ApplyTx(ctx, tx)
}
