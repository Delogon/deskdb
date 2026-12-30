package integration

// M5-S09: least-privilege database roles. The whole suite runs as the runtime
// role (testutil.DB); these tests prove what that role cannot do, that every
// object of a base belongs to deskdb_bases however it came to be, and that
// backup and restore work as the owner and as serve runs them.

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/snapshots"
	"github.com/Delogon/deskdb/internal/testutil"
)

func TestTheRuntimeRoleCannotReachTheHostOrChangeTheSchema(t *testing.T) {
	pool := testutil.DB(t)
	ctx := context.Background()

	st, err := db.InspectRole(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if st.User != db.RoleApp || st.Superuser || st.CreateRole || st.Replication || st.Bypass || len(st.Dangerous) > 0 || st.OwnsSchema || !st.InBases {
		t.Fatalf("the runtime role = %+v", st)
	}
	// None of the three roles is more than the design says. Only deskdb_owner
	// may create roles (PC01).
	var bad int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_roles r
		WHERE r.rolname IN ('deskdb_owner', 'deskdb_bases', 'deskdb_app')
		  AND (r.rolsuper OR (r.rolcreaterole AND r.rolname <> 'deskdb_owner') OR r.rolreplication OR r.rolbypassrls
		       OR pg_has_role(r.rolname, 'pg_read_server_files', 'USAGE')
		       OR pg_has_role(r.rolname, 'pg_write_server_files', 'USAGE')
		       OR pg_has_role(r.rolname, 'pg_execute_server_program', 'USAGE'))`).Scan(&bad); err != nil || bad != 0 {
		t.Fatalf("%d roles are too powerful (%v)", bad, err)
	}

	for _, c := range []struct{ what, sql string }{
		{"COPY ... PROGRAM", `COPY (SELECT 1) TO PROGRAM 'true'`},
		{"COPY FROM a server file", `CREATE TEMP TABLE probe (l text); COPY probe FROM '/etc/passwd'`},
		{"pg_read_file", `SELECT pg_read_file('/etc/passwd')`},
		{"CREATE ROLE", `CREATE ROLE deskdb_probe`},
		{"ALTER ROLE ... SUPERUSER", `ALTER ROLE deskdb_app SUPERUSER`},
		{"CREATE TABLE in deskdb", `CREATE TABLE deskdb.probe (id int)`},
		{"CREATE FUNCTION in deskdb", `CREATE FUNCTION deskdb.probe() RETURNS int LANGUAGE sql AS 'SELECT 1'`},
		{"ALTER TABLE in deskdb", `ALTER TABLE deskdb.users ADD COLUMN probe int`},
		{"DROP TABLE in deskdb", `DROP TABLE deskdb.users`},
		{"TRUNCATE in deskdb", `TRUNCATE deskdb.users CASCADE`},
		{"a trigger on a deskdb table", `CREATE TRIGGER probe BEFORE INSERT ON deskdb.users FOR EACH ROW EXECUTE FUNCTION deskdb.touch_updated()`},
		{"the migration log", `DELETE FROM deskdb.schema_migrations`},
		{"sync_roles", `SELECT deskdb.sync_roles()`},
		{"CREATE in public", `CREATE TABLE public.probe (id int)`},
		{"SET ROLE deskdb_owner", `SET ROLE deskdb_owner`},
	} {
		if _, err := pool.Exec(ctx, c.sql); err == nil {
			t.Errorf("%s was allowed", c.what)
		} else if !strings.Contains(err.Error(), "permission denied") && !strings.Contains(err.Error(), "must be") {
			t.Errorf("%s failed, but not for lack of privilege: %v", c.what, err)
		}
	}

	// What it must be able to do.
	if _, err := pool.Exec(ctx, `SELECT count(*) FROM deskdb.users`); err != nil {
		t.Fatal(err)
	}
	if err := db.ExecAsBases(ctx, pool, `CREATE SCHEMA b_probe_roles`, `CREATE TABLE b_probe_roles.t (id int)`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE b_probe_roles.t ADD COLUMN x text`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DROP SCHEMA b_probe_roles CASCADE`); err != nil {
		t.Fatal(err)
	}
}

// basesOwnershipViolations lists every object of a base schema that deskdb_bases
// does not own.
func basesOwnershipViolations(t testing.TB, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT 'schema ' || n.nspname || ' owned by ' || pg_get_userbyid(n.nspowner)
		  FROM pg_namespace n WHERE n.nspname LIKE 'b\_%' AND n.nspowner <> 'deskdb_bases'::regrole
		UNION ALL
		SELECT 'relation ' || n.nspname || '.' || c.relname || ' (' || c.relkind::text || ') owned by ' || pg_get_userbyid(c.relowner)
		  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		 WHERE n.nspname LIKE 'b\_%' AND c.relowner <> 'deskdb_bases'::regrole
		UNION ALL
		SELECT 'routine ' || n.nspname || '.' || p.proname || ' owned by ' || pg_get_userbyid(p.proowner)
		  FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		 WHERE n.nspname LIKE 'b\_%' AND p.proowner <> 'deskdb_bases'::regrole
		UNION ALL
		SELECT 'type ' || n.nspname || '.' || t.typname || ' owned by ' || pg_get_userbyid(t.typowner)
		  FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
		 WHERE n.nspname LIKE 'b\_%' AND t.typowner <> 'deskdb_bases'::regrole
		ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func requireBasesOwnEverything(t testing.TB, pool *pgxpool.Pool, when string) {
	t.Helper()
	if v := basesOwnershipViolations(t, pool); len(v) > 0 {
		t.Fatalf("%s: objects of a base schema that deskdb_bases does not own:\n  %s", when, strings.Join(v, "\n  "))
	}
}

// TestEveryObjectInABaseSchemaBelongsToDeskdbBases drives every path that
// creates objects in a base schema (new base and table, fields with identity
// columns and indexes, a duplicate, a type conversion, a snapshot restore, a
// fork) and fails if any object ends up owned by another role.
func TestEveryObjectInABaseSchemaBelongsToDeskdbBases(t *testing.T) {
	in := buildSnapInstance(t)
	admin, s := in.admin, in.s
	requireBasesOwnEverything(t, s.pool, "after building a base")
	if n := s.count(`SELECT count(*) FROM pg_namespace WHERE nspname LIKE 'b\_%'`); n == 0 {
		t.Fatal("the test made no base schema")
	}

	addField(admin, in.tasks.ID, "Number", "autoNumber", nil)
	memo := addField(admin, in.tasks.ID, "Memo", "text", nil)
	var dup struct{ ID string }
	admin.ok(http.MethodPost, url("tables", in.tasks.ID.String(), "duplicate"), map[string]any{"includeRecords": true}, &dup)
	// A type change rewrites a column.
	var p struct{ Token string }
	admin.ok(http.MethodPost, url("fields", memo.ID.String(), "conversion", "preview"), map[string]any{"type": "number"}, &p)
	if r := admin.send(http.MethodPost, url("fields", memo.ID.String(), "conversion"), map[string]any{"type": "number", "token": p.Token}); r.status/100 != 2 {
		t.Fatalf("convert: %d %s", r.status, r.body)
	}
	requireBasesOwnEverything(t, s.pool, "after fields, a duplicate and a conversion")

	snap := in.take("Ownership")
	var run snapshots.SnapshotRun
	admin.ok(http.MethodPost, url("snapshots", snap.ID.String(), "restore"), nil, &run)
	if run = waitSnapRun(t, admin, run.ID); run.State != "done" {
		t.Fatalf("restore run = %+v", run)
	}
	requireBasesOwnEverything(t, s.pool, "after a snapshot restore")

	admin.ok(http.MethodPost, url("snapshots", snap.ID.String(), "fork"), map[string]any{"name": "Fork"}, &run)
	if run = waitSnapRun(t, admin, run.ID); run.State != "done" {
		t.Fatalf("fork run = %+v", run)
	}
	requireBasesOwnEverything(t, s.pool, "after a fork")

	// A purge drops the schema; nothing is left behind.
	admin.ok(http.MethodDelete, url("bases", in.base.ID.String()), nil, nil)
	requireBasesOwnEverything(t, s.pool, "after trashing a base")
}

// TestBackupAndRestoreWorkAsTheOwnerAndAsServeRunsThem takes a backup as the
// owner (deskdb backup), restores the archive into a fresh database as the
// owner (deskdb restore), and checks the result: the base schemas belong to
// deskdb_bases, and the runtime role can use the restored data. A base archive
// written by the runtime role (scheduled backups, snapshots) restores too.
func TestBackupAndRestoreWorkAsTheOwnerAndAsServeRunsThem(t *testing.T) {
	in := buildSnapInstance(t)
	s := in.s
	ctx := context.Background()

	e := s.engine(t.TempDir())
	archive, _ := writeArchive(t, e, backup.Instance())

	scratch := restoreTarget(t, "s09own")
	scratchURL := scratch.Config().ConnString()
	scratch.Close() // a restore refuses a database that another pool of this process has open
	owner := testutil.OwnerPoolOn(t, scratchURL)
	r := &backup.Engine{Pool: owner, Tools: toolsFor(owner), DataDir: t.TempDir()}
	if _, err := r.Restore(ctx, openArchive(t, archive), backup.RestoreOptions{}); err != nil {
		t.Fatalf("restore as the owner: %v", err)
	}
	requireBasesOwnEverything(t, owner, "after restoring an instance archive as the owner")
	// The runtime role reads and writes what was restored.
	appURL, err := db.RoleURL(scratchURL, db.RoleApp, "deskdb-test-app")
	if err != nil {
		t.Fatal(err)
	}
	app, err := db.Open(ctx, appURL, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	var users, tasks int
	if err := app.QueryRow(ctx, `SELECT count(*) FROM deskdb.users`).Scan(&users); err != nil || users == 0 {
		t.Fatalf("the runtime role cannot read the restored users: %d %v", users, err)
	}
	schema, physical := s.physical(in.tasks.ID)
	if err := app.QueryRow(ctx, `SELECT count(*) FROM "`+schema+`"."`+physical+`"`).Scan(&tasks); err != nil || tasks != 2 {
		t.Fatalf("restored tasks: %d %v", tasks, err)
	}
	if _, err := app.Exec(ctx, `UPDATE "`+schema+`"."`+physical+`" SET updated_at = now()`); err != nil {
		t.Fatalf("the runtime role cannot write the restored table: %v", err)
	}
	if _, err := app.Exec(ctx, `ALTER TABLE deskdb.users ADD COLUMN probe int`); err == nil {
		t.Fatal("the runtime role changed the restored schema")
	}

	// Serve's own backups: the runtime role writes the archive.
	ae := s.appEngine(t.TempDir())
	path, _ := writeArchive(t, ae, backup.OneBase(in.base.ID))
	if _, err := ae.Restore(ctx, openArchive(t, path), backup.RestoreOptions{Replace: true}); err != nil {
		t.Fatalf("replace a base as the runtime role: %v", err)
	}
	requireBasesOwnEverything(t, s.pool, "after replacing a base from a base archive")
}
