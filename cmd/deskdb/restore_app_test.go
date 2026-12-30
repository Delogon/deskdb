package main

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/testutil"
)

// PC05: one app database, by hand, from a backup of the instance. The owner
// here is a superuser, as in a setup with a single role.
func TestRestoreOneAppDatabase(t *testing.T) {
	env, dir, pool := backupEnv(t)
	ctx := context.Background()
	adminURL := testutil.AdminURL(t, pool)
	env = append(env, "DESKDB_OWNER_DATABASE_URL="+adminURL)
	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(ctx) }()
	exec := func(c *pgx.Conn, sql string, args ...any) {
		t.Helper()
		if _, err := c.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	// Letters only, as a role's name has them.
	suffix := strings.Map(func(r rune) rune { return 'a' + (r-'0')%26 }, strings.ReplaceAll(uuid.NewString(), "-", "")[:12])
	role, slug := "deskdb_a_"+suffix, "cli_"+suffix
	t.Cleanup(func() {
		_, _ = admin.Exec(ctx, `DROP DATABASE IF EXISTS app_`+slug+` WITH (FORCE)`)
		_, _ = admin.Exec(ctx, `DROP ROLE IF EXISTS `+role)
	})
	exec(admin, `CREATE ROLE `+role+` NOINHERIT`)
	exec(admin, `CREATE DATABASE app_`+slug+` OWNER `+role+` TEMPLATE template0`)
	id, login := uuid.New(), uuid.New()
	exec(admin, `INSERT INTO deskdb.pg_logins (id, kind, role_name, database_name, conn_limit, state) VALUES ($1, 'app', $2, $3, 5, 'active')`, login, role, "app_"+slug)
	exec(admin, `INSERT INTO deskdb.app_databases (id, slug, login_id, provisioned_at) VALUES ($1, $2, $3, now())`, id, slug, login)

	inApp := func(sql string) (out string) {
		t.Helper()
		cfg := admin.Config().Copy()
		cfg.Database = "app_" + slug
		c, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close(ctx) }()
		exec(c, `SET ROLE `+role)
		if err := c.QueryRow(ctx, sql).Scan(&out); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return out
	}
	inApp(`WITH x AS (SELECT lo_from_bytea(77, 'before')) SELECT 'ok' FROM x`)

	out := filepath.Join(dir, "a.tar.gz")
	var printed bytes.Buffer
	if err := backupCommand(ctx, []string{"--plain", "-o", out}, env, io.Discard, &printed); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(printed.String(), "With 1 app database(s): app_"+slug) {
		t.Errorf("backup: %s", printed.String())
	}
	inApp(`SELECT lo_unlink(77)::text`)

	printed.Reset()
	restore := func(stdin string, args ...string) error {
		return restoreCommand(ctx, append([]string{"--app-database", slug, out}, args...), env, strings.NewReader(stdin), &printed, &printed)
	}
	if err := restore("no\n"); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Errorf("answered no: %v", err)
	}
	if err := restore("yes\n"); err != nil || !strings.Contains(printed.String(), "Restored app_"+slug) {
		t.Fatalf("%v\n%s", err, printed.String())
	}
	if got := inApp(`SELECT convert_from(lo_get(77), 'UTF8')`); got != "before" {
		t.Errorf("restored %q", got)
	}
	if err := restoreCommand(ctx, []string{"--yes", "--app-database", "nobody", out}, env, strings.NewReader(""), &printed, &printed); err == nil {
		t.Error("restored a database that is not there")
	}
}
