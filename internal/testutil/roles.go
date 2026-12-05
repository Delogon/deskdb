package testutil

// M5-S09: the test suite runs as the runtime role (deskdb_app); migrations,
// Reset and backups run as deskdb_owner. Everything role-specific lives in
// this file. testutil.go calls prepareRoles (before migrating), registers the
// pools with register, and Reset and Config use rolesOf.
//
// The roles are shared by every database on the server, and test processes
// run in parallel against it: creating them is idempotent, retried when it
// races another process, skipped when they are in order, and nothing here
// ever drops them.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/db"
)

// Test passwords of the two login roles. They exist only in the throwaway
// roles that DB creates on the test server.
const (
	ownerPassword = "deskdb-test-owner"
	appPassword   = "deskdb-test-app"
)

// roles is what DB knows about the connections behind a runtime pool.
type roles struct {
	owner              *pgxpool.Pool
	ownerURL, adminURL string
}

// registry maps the pool DB returned to its roles.
var registry sync.Map

// preparedURLs remembers the databases this process has handed to the roles.
var preparedURLs sync.Map

func rolesOf(t testing.TB, pool *pgxpool.Pool) *roles {
	t.Helper()
	v, ok := registry.Load(pool)
	if !ok {
		t.Fatal("testutil: the pool did not come from testutil.DB")
	}
	return v.(*roles)
}

// OwnerPool returns a pool that connects as deskdb_owner, for the test pool
// from DB: for what only the owner may do (empty the tables, run a backup or a
// restore as `deskdb backup` does).
func OwnerPool(t testing.TB, pool *pgxpool.Pool) *pgxpool.Pool { return rolesOf(t, pool).owner }

// OwnerURL is the connection URL of deskdb_owner on the test database.
func OwnerURL(t testing.TB, pool *pgxpool.Pool) string { return rolesOf(t, pool).ownerURL }

// AdminURL is the bootstrap superuser connection of the test database
// (DESKDB_TEST_DATABASE_URL), for the few tests that need to be one.
func AdminURL(t testing.TB, pool *pgxpool.Pool) string { return rolesOf(t, pool).adminURL }

// prepareRoles creates the roles and hands the database to them, once per
// process and database. conn is the superuser connection that holds the lock.
func prepareRoles(ctx context.Context, t testing.TB, conn *pgx.Conn, adminURL string) (ownerURL, appURL string) {
	t.Helper()
	var err error
	if ownerURL, err = db.RoleURL(adminURL, db.RoleOwner, ownerPassword); err != nil {
		t.Fatal(err)
	}
	if appURL, err = db.RoleURL(adminURL, db.RoleApp, appPassword); err != nil {
		t.Fatal(err)
	}
	if _, done := preparedURLs.Load(adminURL); done {
		return ownerURL, appURL
	}
	if rolesInOrder(ctx, conn, ownerURL, appURL) {
		// Another process made them: no need to touch the shared roles. The
		// database still has to be handed over (idempotent).
		if err := adoptOnce(ctx, conn); err != nil {
			t.Fatalf("test database: %v", err)
		}
		preparedURLs.Store(adminURL, true)
		return ownerURL, appURL
	}
	// The roles are shared by every database of the server, and test binaries
	// of other databases create them at the same time: retry a lost race.
	for attempt := 1; ; attempt++ {
		err = func() error {
			tx, err := conn.Begin(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
			if err := db.EnsureRoles(ctx, tx, db.Passwords{Owner: ownerPassword, App: appPassword}); err != nil {
				return err
			}
			if err := db.Adopt(ctx, tx); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}()
		if err == nil {
			break
		}
		if attempt >= 8 {
			t.Fatalf("test database: create the roles: %v (DESKDB_TEST_DATABASE_URL must be a superuser)", err)
		}
		time.Sleep(time.Duration(attempt) * 100 * time.Millisecond)
	}
	preparedURLs.Store(adminURL, true)
	return ownerURL, appURL
}

// adoptOnce hands the connection's database to the roles.
func adoptOnce(ctx context.Context, conn *pgx.Conn) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := db.Adopt(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// rolesInOrder reports whether the three roles exist with the test passwords.
func rolesInOrder(ctx context.Context, conn *pgx.Conn, ownerURL, appURL string) bool {
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_roles WHERE rolname IN ('deskdb_owner', 'deskdb_bases', 'deskdb_app')`).Scan(&n); err != nil || n != 3 {
		return false
	}
	for _, u := range []string{ownerURL, appURL} {
		c, err := pgx.Connect(ctx, u)
		if err != nil {
			return false
		}
		_ = c.Close(ctx)
	}
	return true
}

// lookupRoles returns the roles of a pool from DB, or nil for any other pool
// (a scratch database that a test made as the superuser).
func lookupRoles(pool *pgxpool.Pool) *roles {
	v, ok := registry.Load(pool)
	if !ok {
		return nil
	}
	return v.(*roles)
}

// ownerURLSetting is the DESKDB_OWNER_DATABASE_URL entry of a test
// configuration, or the same entry as the database URL for a scratch pool.
func ownerURLSetting(pool *pgxpool.Pool) string {
	if r := lookupRoles(pool); r != nil {
		return "DESKDB_OWNER_DATABASE_URL=" + r.ownerURL
	}
	return "DESKDB_OWNER_DATABASE_URL=" + pool.Config().ConnConfig.ConnString()
}

// OwnerPoolOn returns a pool that connects as deskdb_owner to another
// database of the test server, named by its superuser URL (a scratch database
// that a test made). The database is handed to the roles first. The pool must
// come after a call to DB, which creates the roles.
func OwnerPoolOn(t testing.TB, adminURL string) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("scratch database: %v", err)
	}
	if err := adoptOnce(ctx, conn); err != nil {
		_ = conn.Close(ctx)
		t.Fatalf("scratch database: %v", err)
	}
	_ = conn.Close(ctx)
	ownerURL, err := db.RoleURL(adminURL, db.RoleOwner, ownerPassword)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.Open(ctx, ownerURL, 4)
	if err != nil {
		t.Fatalf("scratch database (owner): %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}
