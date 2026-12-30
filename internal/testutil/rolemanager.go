package testutil

// PC01: tests of PostgreSQL logins need an owner role that may create roles.
// deskdb_owner is shared by every database of the test server, so its
// attributes are left alone: each test gets a role of its own that has the
// rights of deskdb_owner and CREATEROLE.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

// RoleManagerPool returns a pool for the maintenance process of a test that
// makes PostgreSQL logins (internal/pgconn): a fresh role with everything
// deskdb_owner has on a new install. The roles it makes, their databases and
// the role itself are dropped when the test ends.
func RoleManagerPool(t testing.TB, pool *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := "deskdb_test_manager_" + hex.EncodeToString(b[:])
	id := sqlbuilder.Ident(name)
	admin, err := pgx.Connect(ctx, AdminURL(t, pool))
	if err != nil {
		t.Fatalf("role manager: %v", err)
	}
	defer func() { _ = admin.Close(context.WithoutCancel(ctx)) }()
	t.Cleanup(func() { dropRoleManager(t, AdminURL(t, pool), name) })
	for _, stmt := range []string{
		"CREATE ROLE " + id + " LOGIN CREATEDB CREATEROLE NOSUPERUSER INHERIT PASSWORD " + sqlbuilder.Literal(ownerPassword),
		"GRANT deskdb_owner TO " + id,
		"GRANT SET ON PARAMETER temp_file_limit TO " + id,
		"ALTER ROLE " + id + " SET search_path = deskdb, pg_catalog",
	} {
		if _, err := admin.Exec(ctx, stmt); err != nil {
			t.Fatalf("role manager: %v", err)
		}
	}
	url, err := db.RoleURL(AdminURL(t, pool), name, ownerPassword)
	if err != nil {
		t.Fatal(err)
	}
	p, err := db.Open(ctx, url, 6)
	if err != nil {
		t.Fatalf("role manager: %v", err)
	}
	t.Cleanup(p.Close)
	return p
}

// dropRoleManager removes the role and every role it administers.
func dropRoleManager(t testing.TB, adminURL, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Errorf("drop the role manager: %v", err)
		return
	}
	defer func() { _ = admin.Close(context.WithoutCancel(ctx)) }()
	exec := func(sql string) {
		if _, err := admin.Exec(ctx, sql); err != nil {
			t.Errorf("drop the role manager: %s: %v", sql, err)
		}
	}
	list := func(sql string) []string {
		rows, err := admin.Query(ctx, sql, name)
		if err != nil {
			t.Errorf("drop the role manager: %v", err)
			return nil
		}
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Errorf("drop the role manager: %v", err)
		}
		return names
	}
	const made = `SELECT g.rolname::text FROM pg_auth_members m JOIN pg_roles g ON g.oid = m.roleid JOIN pg_roles u ON u.oid = m.member
		WHERE u.rolname = $1 AND m.admin_option`
	for _, d := range list(`SELECT datname::text FROM pg_database WHERE pg_get_userbyid(datdba) IN (` + made + `)`) {
		exec("DROP DATABASE " + sqlbuilder.Ident(d) + " WITH (FORCE)")
	}
	for _, r := range append(list(made), name) {
		id := sqlbuilder.Ident(r)
		if r == name {
			exec("REASSIGN OWNED BY " + id + " TO deskdb_owner")
		} else {
			exec("ALTER ROLE " + id + " NOLOGIN")
		}
		if _, err := admin.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = $1`, r); err != nil {
			t.Errorf("drop the role manager: %v", err)
		}
		exec("DROP OWNED BY " + id + " CASCADE")
		exec("DROP ROLE " + id)
	}
}
