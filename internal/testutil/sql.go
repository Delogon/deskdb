package testutil

// M6-A15: the login role of read-only SQL for agents. The role is shared by
// every database of the test server, like the other roles; creating it is
// idempotent and nothing here drops it.

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db"
)

// sqlPassword is the password of deskdb_sql on the test server.
const sqlPassword = "deskdb-test-sql"

// SQLRoleURL creates the role deskdb_sql the way db.EnsureRoles does, applies
// the grants of migration 0067 to the test database, and returns the
// role's URL there, for DESKDB_SQL_DATABASE_URL. Call it after DB, which
// migrates the database (in a configure function of a test server, say).
func SQLRoleURL(t testing.TB) string {
	t.Helper()
	adminURL := DatabaseURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	conn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("SQL role: %v", err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	for attempt := 1; ; attempt++ {
		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error { return db.EnsureSQLRole(ctx, tx, sqlPassword) })
		if err == nil {
			break
		}
		if attempt >= 8 {
			t.Fatalf("SQL role: %v", err)
		}
		time.Sleep(time.Duration(attempt) * 100 * time.Millisecond)
	}
	if _, err := conn.Exec(ctx, `SELECT deskdb.sync_sql_grants()`); err != nil {
		t.Fatalf("SQL role grants: %v", err)
	}
	url, err := db.RoleURL(adminURL, db.RoleSQL, sqlPassword)
	if err != nil {
		t.Fatal(err)
	}
	return url
}
