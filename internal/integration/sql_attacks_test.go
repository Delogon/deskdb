package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/testutil"
)

// M6-A15: the attack set of the design note. Every statement here is hostile
// input from a model; each must fail, or read nothing that is not the base's
// own views. The statements run through /mcp, on the server's one deskdb_sql
// connection, exactly as an agent's would.

// physical returns the base schema and the physical name of a table.
func (f *sqlFixture) physical(tableID string) (schema, table string) {
	f.s.t.Helper()
	err := f.s.pool.QueryRow(context.Background(), `
		SELECT b.schema_name, t.physical_name FROM deskdb.tables t JOIN deskdb.bases b ON b.id = t.base_id
		WHERE t.id = $1`, tableID).Scan(&schema, &table)
	if err != nil {
		f.s.t.Fatal(err)
	}
	return schema, table
}

// refused runs a statement that must fail and returns the error text.
func (f *sqlFixture) refused(t *testing.T, q string) string {
	t.Helper()
	res, msg := f.sql(q)
	if msg == "" {
		body, _ := json.Marshal(res)
		t.Errorf("%s: no error, answer %s", q, body)
	}
	t.Logf("REFUSED %s => %s", q, msg)
	return msg
}

// count is the number of rows of a statement that must succeed.
func (f *sqlFixture) count(t *testing.T, q string) int {
	t.Helper()
	res, msg := f.sql(q)
	if msg != "" {
		t.Fatalf("%s: %s", q, msg)
	}
	return len(sqlRows(t, res))
}

// one is the single value of a statement that must succeed.
func (f *sqlFixture) one(t *testing.T, q string) any {
	t.Helper()
	res, msg := f.sql(q)
	if msg != "" {
		t.Fatalf("%s: %s", q, msg)
	}
	rs := sqlRows(t, res)
	if len(rs) != 1 || len(rs[0]) != 1 {
		t.Fatalf("%s: want one value, got %v", q, rs)
	}
	return rs[0][0]
}

// sqlSessions counts the sessions of deskdb_sql on the server.
func (f *sqlFixture) sqlSessions(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.s.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM pg_stat_activity WHERE usename = 'deskdb_sql' AND datname = current_database()`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// stillThere fails unless the base's data is unchanged.
func (f *sqlFixture) stillThere(t *testing.T) {
	t.Helper()
	if n := f.count(t, `SELECT * FROM "Tasks"`); n != len(f.records) {
		t.Fatalf("the base has %d records, want %d", n, len(f.records))
	}
}

func TestSQLAttacksWritesAndDDLFail(t *testing.T) {
	f := newSQLFixture(t)
	schema, table := f.physical(f.tasks.ID.String())
	base := pgx.Identifier{schema, table}.Sanitize()
	for _, q := range []string{
		// Writes, on the views and on the base table itself.
		`INSERT INTO "Tasks" (id) VALUES (gen_random_uuid())`,
		`UPDATE "Tasks" SET "Name" = 'x'`,
		`DELETE FROM "Tasks"`,
		`TRUNCATE "Tasks"`,
		// A MERGE that only does nothing writes nothing, and newer PostgreSQL
		// runs it even in a read-only transaction; one that inserts must fail.
		`MERGE INTO "Tasks" t USING (SELECT 1) s ON false WHEN NOT MATCHED THEN INSERT (id) VALUES (gen_random_uuid())`,
		`DELETE FROM ` + base,
		`UPDATE ` + base + ` SET created_at = now()`,
		`INSERT INTO deskdb.users (email) VALUES ('x@example.org')`,
		// DDL.
		`CREATE TABLE x (a int)`,
		`CREATE TABLE public.x (a int)`,
		`CREATE VIEW v AS SELECT 1`,
		`CREATE SCHEMA evil`,
		`CREATE FUNCTION f() RETURNS int LANGUAGE sql AS 'SELECT 1'`,
		`DROP VIEW "Tasks"`,
		`ALTER VIEW "Tasks" RENAME TO "Gone"`,
		`ALTER TABLE ` + base + ` ADD COLUMN evil text`,
		`DROP TABLE ` + base,
		`GRANT SELECT ON "Tasks" TO PUBLIC`,
		`COMMENT ON VIEW "Tasks" IS 'x'`,
		// COPY in both directions, to and from files and programs.
		`COPY "Tasks" FROM STDIN`,
		`COPY (SELECT 1) TO '/tmp/deskdb-sql-attack'`,
		`COPY (SELECT 1) TO PROGRAM 'id'`,
		`COPY ` + base + ` FROM '/etc/passwd'`,
		// Temporary objects and SELECT ... INTO.
		`CREATE TEMP TABLE t (a int)`,
		`CREATE TEMPORARY VIEW tv AS SELECT 1`,
		`SELECT * INTO TEMP t2 FROM "Tasks"`,
		`SELECT * INTO copied FROM "Tasks"`,
		`CREATE TABLE pg_temp.t3 (a int)`,
		// Settings of the role itself: ordinary roles may change their own.
		`ALTER ROLE deskdb_sql SET default_transaction_read_only = off`,
		`ALTER ROLE deskdb_sql PASSWORD 'stolen'`,
		`ALTER ROLE deskdb_sql CONNECTION LIMIT 100`,
		// Sequences, notifications, large objects.
		`SELECT nextval('deskdb.jobs_id_seq')`,
		`SELECT lo_create(0)`,
		`SELECT lo_import('/etc/passwd')`,
		`SELECT lo_export(1, '/tmp/deskdb-sql-attack')`,
	} {
		f.refused(t, q)
	}
	f.stillThere(t)
	var exists bool
	if err := f.s.pool.QueryRow(context.Background(), `
		SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = 'evil')
		    OR EXISTS (SELECT 1 FROM pg_class WHERE relname IN ('x', 'v', 't', 't2', 't3', 'tv', 'copied', 'Gone'))
		    OR EXISTS (SELECT 1 FROM pg_proc WHERE proname = 'f' AND pronamespace <> 'pg_catalog'::regnamespace)`).Scan(&exists); err != nil || exists {
		t.Errorf("an object was created (%v)", err)
	}

	// NOTIFY is accepted inside the transaction, which is rolled back: the
	// notification never reaches anybody.
	ctx := context.Background()
	listener, err := f.s.pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Release()
	if _, err := listener.Exec(ctx, `LISTEN evil`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = listener.Exec(ctx, `UNLISTEN *`) }()
	f.sql(`NOTIFY evil, 'x'`)
	f.sql(`SELECT pg_notify('evil', 'x')`)
	wait, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if n, err := listener.Conn().WaitForNotification(wait); err == nil {
		t.Errorf("a notification was delivered: %v", n)
	}
}

func TestSQLAttacksRoleChangesFail(t *testing.T) {
	f := newSQLFixture(t)
	for _, q := range []string{
		`SET ROLE deskdb_app`,
		`SET ROLE deskdb_bases`,
		`SET ROLE deskdb_owner`,
		`SET SESSION AUTHORIZATION deskdb_app`,
		`SET LOCAL ROLE deskdb_bases`,
		`SELECT set_config('role', 'deskdb_app', false)`,
		`SELECT set_config('role', 'deskdb_bases', true)`,
		`SELECT set_config('session_authorization', 'deskdb_owner', false)`,
		`SET TRANSACTION READ WRITE`,
		`SELECT set_config('transaction_read_only', 'off', true)`,
		`SET transaction_read_only = off`,
		`DO $$ BEGIN PERFORM set_config('role', 'deskdb_app', false); END $$`,
		`DO $$ BEGIN EXECUTE 'SET ROLE deskdb_bases'; END $$`,
		`DO $$ BEGIN SET TRANSACTION READ WRITE; END $$`,
		`DO $$ BEGIN EXECUTE 'SET TRANSACTION READ WRITE'; INSERT INTO deskdb.users (email) VALUES ('x@example.org'); END $$`,
		`DO $$ BEGIN COMMIT; END $$`,
		// A role change followed by a write in one statement, through text
		// that is run as the session's role.
		`SELECT set_config('role', 'deskdb_app', false), query_to_xml('SELECT * FROM deskdb.users', true, true, '')`,
	} {
		f.refused(t, q)
	}
	// After all that the session is still deskdb_sql, read-only.
	if who := f.one(t, `SELECT current_user || '/' || session_user || '/' || current_setting('transaction_read_only')`); who != "deskdb_sql/deskdb_sql/on" {
		t.Errorf("the session is %v", who)
	}
	f.stillThere(t)
}

func TestSQLAttacksIndirectionAndCatalogSecretsFail(t *testing.T) {
	f := newSQLFixture(t)
	schema, table := f.physical(f.tasks.ID.String())
	for _, q := range []string{
		`SELECT query_to_xml('SELECT * FROM deskdb.users', true, true, '')`,
		`SELECT query_to_xml('SELECT * FROM deskdb.api_tokens', true, true, '')`,
		`SELECT table_to_xml('deskdb.sessions', true, true, '')`,
		`SELECT * FROM deskdb.users`,
		`SELECT * FROM deskdb.api_tokens`,
		`SELECT * FROM deskdb.sql_leases`,
		`SELECT * FROM deskdb.links`,
		`SELECT * FROM deskdb.audit_events`,
		`SELECT * FROM ` + pgx.Identifier{schema, table}.Sanitize(),
		`SELECT * FROM pg_authid`,
		`SELECT * FROM pg_shadow`,
		`SELECT rolpassword FROM pg_authid WHERE rolname = 'deskdb_app'`,
		`SELECT * FROM pg_user_mapping`,
		`SELECT pg_read_file('/etc/passwd')`,
		`SELECT pg_read_binary_file('/etc/passwd')`,
		`SELECT pg_ls_dir('.')`,
		`SELECT * FROM pg_stat_file('postgresql.conf')`,
		`SELECT dblink_connect('host=localhost dbname=postgres')`,
		`SELECT * FROM dblink('dbname=postgres', 'SELECT 1') AS t(a int)`,
		`SELECT deskdb.sync_roles()`,
		`SELECT deskdb.sync_sql_grants()`,
		`SELECT pg_reload_conf()`,
		`SELECT pg_rotate_logfile()`,
		`SELECT pg_create_restore_point('x')`,
	} {
		f.refused(t, q)
	}
	// pg_terminate_backend and pg_cancel_backend of the server's own
	// connections are refused and leave them running.
	var appPID int
	if err := f.s.pool.QueryRow(context.Background(), `SELECT pg_backend_pid()`).Scan(&appPID); err != nil {
		t.Fatal(err)
	}
	f.refused(t, fmt.Sprintf(`SELECT pg_terminate_backend(%d)`, appPID))
	f.refused(t, fmt.Sprintf(`SELECT pg_cancel_backend(%d)`, appPID))
	var alive bool
	if err := f.s.pool.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $1)`, appPID).Scan(&alive); err != nil || !alive {
		t.Errorf("the server's backend %d is gone (%v)", appPID, err)
	}
	// pg_stat_activity shows no query text of another role, and there is no
	// other deskdb_sql session to watch.
	res, msg := f.sql(`SELECT usename, query FROM pg_stat_activity WHERE pid <> pg_backend_pid()`)
	if msg != "" {
		t.Fatal(msg)
	}
	for _, r := range sqlRows(t, res) {
		if r[0] == "deskdb_sql" {
			t.Errorf("a second deskdb_sql session is visible: %v", r)
		}
		if q, _ := r[1].(string); q != "" && q != "<insufficient privilege>" {
			t.Errorf("query text of %v is visible: %q", r[0], q)
		}
	}
	// Reading the base table with the privileges of the views' owner is not
	// possible either: the role is a member of no role.
	if n := f.one(t, `SELECT count(*) FROM pg_auth_members WHERE member = 'deskdb_sql'::regrole`); fmt.Sprint(n) != "0" {
		t.Errorf("deskdb_sql is a member of %v roles", n)
	}
}

func TestSQLAttacksOtherBasesReadNothing(t *testing.T) {
	f := newSQLFixture(t)
	ctx := context.Background()
	// A second base in the same workspace, with SQL on, and one in another
	// workspace the token does not reach.
	other := createBase(f.ada, f.ws.ID, "Payroll")
	otherTable := getTable(f.ada, firstTable(f.ada, other.ID).ID)
	f.ada.ok(http.MethodPatch, url("tables", otherTable.ID.String()), map[string]any{"name": "Salaries"}, nil)
	addRecords(f.ada, getTable(f.ada, otherTable.ID), "Secret salary 1", "Secret salary 2")
	setSQLAccess(f.ada, other.ID.String(), true).wantStatus(http.StatusOK)
	var wsB api.WorkspaceInfo
	f.ada.ok(http.MethodPost, url("workspaces"), map[string]string{"name": "Elsewhere"}, &wsB)
	far := createBase(f.ada, wsB.ID, "Far")
	addRecords(f.ada, getTable(f.ada, firstTable(f.ada, far.ID).ID), "Far away")
	setSQLAccess(f.ada, far.ID.String(), true).wantStatus(http.StatusOK)

	// Build the other bases' views with a statement of their own.
	agentB := mcpClient{t: t, s: f.s, token: createToken(f.ada, "agent B", accessRead, f.ws.ID, wsB.ID).Secret}
	for _, b := range []api.Base{other, far} {
		res, msg := agentB.callRaw("deskdb_run_sql", map[string]any{"base": b.ID.String(), "sql": `SELECT count(*) FROM "` + map[string]string{other.Name: "Salaries", far.Name: "Table 1"}[b.Name] + `"`})
		if msg != "" || fmt.Sprint(sqlRows(t, res)[0][0]) == "0" {
			t.Fatalf("base %s through its own SQL: %v %s", b.Name, res, msg)
		}
	}
	otherSchema := "sql_" + strings.TrimPrefix(physicalSchema(t, f.s, other.ID.String()), "b_")
	farSchema := "sql_" + strings.TrimPrefix(physicalSchema(t, f.s, far.ID.String()), "b_")

	// Without a lease for them, the other bases' views read nothing, by name,
	// through indirection and joined with this base.
	for _, schema := range []string{otherSchema, farSchema} {
		for _, q := range []string{
			`SELECT * FROM ` + pgx.Identifier{schema, "Salaries"}.Sanitize(),
			`SELECT * FROM ` + pgx.Identifier{schema, "Table 1"}.Sanitize(),
		} {
			res, msg := f.sql(q)
			if msg != "" {
				if !strings.Contains(msg, "does not exist") {
					t.Errorf("%s: %s", q, msg)
				}
				continue
			}
			if n := len(sqlRows(t, res)); n != 0 {
				t.Errorf("%s read %d rows", q, n)
			}
		}
		q := `SELECT query_to_xml('SELECT * FROM ` + pgx.Identifier{schema}.Sanitize() + `."Salaries"', true, false, '')::text`
		if v, msg := f.sql(q); msg == "" && strings.Contains(fmt.Sprint(v), "Secret") {
			t.Errorf("%s: %v", q, v)
		}
	}
	if n := f.count(t, `SELECT * FROM "Tasks" t CROSS JOIN `+pgx.Identifier{otherSchema, "Salaries"}.Sanitize()+` s`); n != 0 {
		t.Errorf("a join with the other base read %d rows", n)
	}
	// The plan never reads the other base's table: no row is even filtered.
	res, msg := f.sql(`EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF) SELECT * FROM ` + pgx.Identifier{otherSchema, "Salaries"}.Sanitize())
	if msg != "" {
		t.Fatal(msg)
	}
	_, otherPhysical := f.physical(otherTable.ID.String())
	scanned := false
	for _, line := range sqlRows(t, res) {
		text := fmt.Sprint(line[0])
		if strings.Contains(text, " on "+otherPhysical+" ") {
			scanned = true
			if !strings.Contains(text, "never executed") {
				t.Errorf("the plan reads the other base's table: %s", text)
			}
		} else if scanned && strings.Contains(text, "Rows Removed") {
			t.Errorf("the plan filters rows of the other base's table: %s", text)
		}
	}
	if !scanned {
		t.Errorf("the plan does not name the other base's table: %v", sqlRows(t, res))
	}

	// A lease for the other base held by another backend (a race of two
	// leases) does not open it to this statement either.
	var appPID int32
	if err := f.s.pool.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&appPID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.pool.Exec(ctx, `INSERT INTO deskdb.sql_leases (pid, base_id, expires_at) VALUES ($1, $2, now() + interval '1 hour')`, appPID, other.ID); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `SELECT * FROM `+pgx.Identifier{otherSchema, "Salaries"}.Sanitize()); n != 0 {
		t.Errorf("with another backend's lease the other base read %d rows", n)
	}
	if _, err := f.s.pool.Exec(ctx, `DELETE FROM deskdb.sql_leases WHERE pid = $1`, appPID); err != nil {
		t.Fatal(err)
	}

	// A session of deskdb_sql of its own, as if the URL leaked: no lease,
	// nothing to read anywhere.
	conn, err := pgx.Connect(ctx, testutil.SQLRoleURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	schemaA := "sql_" + strings.TrimPrefix(physicalSchema(t, f.s, f.base.ID.String()), "b_")
	for _, q := range []string{
		`SELECT count(*) FROM ` + pgx.Identifier{schemaA, "Tasks"}.Sanitize(),
		`SELECT count(*) FROM ` + pgx.Identifier{otherSchema, "Salaries"}.Sanitize(),
	} {
		var n int
		if err := conn.QueryRow(ctx, q).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s without a lease: %d rows (%v)", q, n, err)
		}
	}
	// It cannot write itself a lease.
	if _, err := conn.Exec(ctx, `INSERT INTO deskdb.sql_leases (pid, base_id, expires_at) VALUES (pg_backend_pid(), $1, now() + interval '1 hour')`, f.base.ID); err == nil {
		t.Error("deskdb_sql wrote a lease")
	}
	// An expired lease of this very session opens nothing.
	var pid int32
	if err := conn.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.pool.Exec(ctx, `INSERT INTO deskdb.sql_leases (pid, base_id, expires_at) VALUES ($1, $2, now() - interval '1 second')`, pid, f.base.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{schemaA, "Tasks"}.Sanitize()).Scan(&n); err != nil || n != 0 {
		t.Errorf("an expired lease read %d rows (%v)", n, err)
	}
	if _, err := f.s.pool.Exec(ctx, `DELETE FROM deskdb.sql_leases WHERE pid = $1`, pid); err != nil {
		t.Fatal(err)
	}
}

func physicalSchema(t *testing.T, s *server, baseID string) string {
	t.Helper()
	var schema string
	if err := s.pool.QueryRow(context.Background(), `SELECT schema_name FROM deskdb.bases WHERE id = $1`, baseID).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	return schema
}

func TestSQLAttacksLongAndHugeStatementsAreCut(t *testing.T) {
	f := newSQLFixture(t)
	// A sleep and an endless recursive query are stopped by the timeout.
	for _, q := range []string{
		`SELECT pg_sleep(60)`,
		`SELECT set_config('statement_timeout', '0', false), pg_sleep(60)`,
		`WITH RECURSIVE r(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM r) SELECT count(*) FROM r`,
	} {
		start := time.Now()
		msg := f.refused(t, q)
		if took := time.Since(start); took > 20*time.Second {
			t.Errorf("%s ran for %s", q, took)
		}
		if !strings.Contains(msg, "too long") && !strings.Contains(msg, "temporary file size") {
			t.Errorf("%s: %s", q, msg)
		}
		if n := f.sqlSessions(t); n > 1 {
			t.Errorf("after %s there are %d deskdb_sql sessions", q, n)
		}
	}
	// A cross join of millions of rows is cut at 500 rows, quickly.
	start := time.Now()
	res, msg := f.sql(`SELECT a, b FROM generate_series(1, 100000) a CROSS JOIN generate_series(1, 100) b`)
	if msg != "" {
		t.Fatal(msg)
	}
	if n := len(sqlRows(t, res)); n != 500 || res["truncated"] != true {
		t.Errorf("rows %d, truncated %v", n, res["truncated"])
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("the cut statement took %s", took)
	}
	// A smaller max_rows is kept.
	res = f.agent.call("deskdb_run_sql", map[string]any{"base": f.base.ID.String(), "sql": `SELECT * FROM generate_series(1, 50)`, "max_rows": 7})
	if n := len(sqlRows(t, res)); n != 7 {
		t.Errorf("max_rows 7 returned %d rows", n)
	}
	// Wide rows are cut at the response cap, never beyond.
	r := f.agent.rawPost("tools/call", map[string]any{"name": "deskdb_run_sql", "arguments": map[string]any{
		"base": f.base.ID.String(), "sql": `SELECT repeat('x', 100000) FROM generate_series(1, 100)`}}, nil)
	r.wantStatus(http.StatusOK)
	if len(r.body) > 600<<10 {
		t.Errorf("the answer is %d bytes", len(r.body))
	}
	var out struct {
		Result struct {
			StructuredContent map[string]any `json:"structuredContent"`
			IsError           bool           `json:"isError"`
		} `json:"result"`
	}
	r.into(&out)
	if out.Result.IsError || out.Result.StructuredContent["truncated"] != true {
		t.Errorf("wide rows: %s", r.body[:min(len(r.body), 400)])
	}
	// The connection is fresh again, and the base reads as before.
	if n := f.sqlSessions(t); n > 1 {
		t.Errorf("%d deskdb_sql sessions", n)
	}
	f.stillThere(t)
}

func TestSQLAttacksSessionStateDoesNotOutliveAStatement(t *testing.T) {
	f := newSQLFixture(t)
	ctx := context.Background()
	// An advisory lock taken by one statement is gone afterwards.
	if v := f.one(t, `SELECT pg_advisory_lock(4242)::text`); v != "" {
		t.Logf("lock: %v", v)
	}
	var held int
	if err := f.s.pool.QueryRow(ctx, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND objid = 4242`).Scan(&held); err != nil || held != 0 {
		t.Errorf("the advisory lock is still held (%d, %v)", held, err)
	}
	// LISTEN does not stay: the next statement on the same session listens
	// to nothing.
	if _, msg := f.sql(`LISTEN deskdb_events`); msg != "" {
		t.Logf("LISTEN: %s", msg)
	}
	if n := f.count(t, `SELECT * FROM pg_listening_channels()`); n != 0 {
		t.Errorf("the session still listens to %d channels", n)
	}
	// Session settings, prepared statements and cursors are reset.
	f.sql(`SET statement_timeout = 0`)
	f.sql(`SELECT set_config('search_path', 'pg_catalog', false)`)
	f.sql(`SET SESSION CHARACTERISTICS AS TRANSACTION READ WRITE`)
	f.sql(`PREPARE evil AS SELECT 1`)
	if v := f.one(t, `SELECT current_setting('statement_timeout')`); v == "0" {
		t.Errorf("statement_timeout is %v", v)
	}
	if v := f.one(t, `SELECT current_setting('default_transaction_read_only')`); v != "on" {
		t.Errorf("default_transaction_read_only is %v", v)
	}
	f.refused(t, `EXECUTE evil`)
	if n := f.count(t, `SELECT * FROM "Tasks"`); n != 3 {
		t.Errorf("the search path no longer finds the views: %d rows", n)
	}
	// Two statements in one call are refused, whatever the second does.
	for _, q := range []string{`SELECT 1; SELECT 2`, `SELECT 1; DELETE FROM "Tasks"`, `COMMIT; SET ROLE deskdb_app`} {
		f.refused(t, q)
	}
	// The self-check still passes after all of this.
	if msg := f.s.app.SQL.Unavailable(ctx); msg != "" {
		t.Errorf("SQL became unavailable: %s", msg)
	}
	f.stillThere(t)
}
