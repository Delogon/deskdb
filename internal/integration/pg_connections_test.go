package integration

// PC03: read connections to a base (internal/pgconn/read*.go). The server and
// the maintenance process are two apps on one database, as in an install; the
// tests run the maintenance jobs themselves (settle), so that they can also
// look at the moment between a change and the new views. Every statement of a
// connection runs as its real PostgreSQL role.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/app"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/pgconn"
	"github.com/Delogon/deskdb/internal/secrets/secretstest"
	"github.com/Delogon/deskdb/internal/snapshots"
	"github.com/Delogon/deskdb/internal/testutil"
)

func init() {
	// The caller's own connection to the fixture base. The matrix server has
	// no maintenance process, so the database says there is one; the logins
	// stay pending.
	own := func(f *roleFixture, c *client) string {
		f.s.t.Helper()
		allowPgConnections(f.s)
		user := c.session().User.ID
		ctx := context.Background()
		if _, err := f.s.pool.Exec(ctx, `DELETE FROM deskdb.pg_read_connections WHERE user_id = $1`, user); err != nil {
			f.s.t.Fatal(err)
		}
		login, id := uuid.New(), uuid.New()
		if _, err := f.s.pool.Exec(ctx, `
			INSERT INTO deskdb.pg_logins (id, kind, role_name, owner_user_id, conn_limit)
			VALUES ($1, 'read', 'deskdb_c_' || $2::text, $3, 3)`,
			login, strings.NewReplacer("0", "w", "1", "x", "8", "y", "9", "z").Replace(strings.ReplaceAll(login.String(), "-", "")[:12]), user); err != nil {
			f.s.t.Fatal(err)
		}
		if _, err := f.s.pool.Exec(ctx, `
			INSERT INTO deskdb.pg_read_connections (id, login_id, base_id, user_id, name) VALUES ($1, $2, $3, $4, 'Report')`,
			id, login, f.base.ID, user); err != nil {
			f.s.t.Fatal(err)
		}
		return id.String()
	}
	roleCases = append(roleCases,
		roleCase{"listPgConnections", authz.ActionPgConnect, send(http.MethodGet,
			func(f *roleFixture) string { return url("bases", f.base.ID.String(), "pg-connections") }, nil)},
		roleCase{"createPgConnection", authz.ActionPgConnect, func(f *roleFixture, c *client) response {
			own(f, c) // drops what an earlier round made
			return c.send(http.MethodPost, url("bases", f.base.ID.String(), "pg-connections"), map[string]any{"name": "Report"})
		}},
		roleCase{"rotatePgConnection", authz.ActionPgConnect, func(f *roleFixture, c *client) response {
			return c.send(http.MethodPost, url("pg-connections", own(f, c), "rotate"), nil)
		}},
		roleCase{"describePgConnection", authz.ActionPgConnect, func(f *roleFixture, c *client) response {
			return c.send(http.MethodGet, url("pg-connections", own(f, c), "describe"), nil)
		}},
		roleCase{"revokePgConnection", authz.ActionPgConnect, func(f *roleFixture, c *client) response {
			return c.send(http.MethodDelete, url("pg-connections", own(f, c)), nil)
		}},
	)
	auditedBy["createPgConnection"] = audit.PgConnectionCreate
	auditedBy["rotatePgConnection"] = audit.PgConnectionRotate
	auditedBy["revokePgConnection"] = audit.PgConnectionRevoke
	auditReadOnly = append(auditReadOnly, "listPgConnections", "describePgConnection")
	auditedElsewhere[audit.PgConnectionDisable] = "TestAMemberWhoLeavesLosesTheConnection"
	// No token may ever do these two, whatever its capabilities: no role
	// allows an action that does not exist.
	alsoNeeds["createPgConnection"] = []authz.Action{"a recent sign-in"}
	alsoNeeds["rotatePgConnection"] = []authz.Action{"a recent sign-in"}
}

// allowPgConnections makes logins available on a server without a maintenance
// process.
func allowPgConnections(s *server) {
	s.t.Helper()
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO deskdb.pgconn_state (manager_role, checked_at)
		SELECT rolname, now() FROM pg_roles WHERE rolsuper ORDER BY oid LIMIT 1
		ON CONFLICT (id) DO UPDATE SET manager_role = EXCLUDED.manager_role, checked_at = now()`); err != nil {
		s.t.Fatal(err)
	}
	on, err := s.app.Settings.Bool(ctx, pgconn.KeyEnabled)
	if err == nil && !on {
		err = s.app.Settings.Update(ctx, userID(s, adminEmail), map[string]any{pgconn.KeyEnabled: true})
	}
	if err != nil {
		s.t.Fatal(err)
	}
}

// pgBase is a server, its maintenance process, and a base with a bit of
// everything in it.
type pgBase struct {
	*server
	manager *app.App
	owner   *pgxpool.Pool // the maintenance process's role
	admin   *pgx.Conn     // the superuser

	ada    *client
	ws     api.WorkspaceInfo
	base   api.Base
	people api.Table
	teams  api.Table
	note   api.Field
	status api.Field
	salary api.Field // personal data
	bonus  api.Field // formula
	team   api.Field // link to Teams
	grace  api.Record
}

func startPgBase(t *testing.T, configure ...func(*kernel.Config)) *pgBase {
	t.Helper()
	ctx := context.Background()
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	relaxAdminSecondFactor(t, pool)
	h := &pgBase{owner: testutil.RoleManagerPool(t, pool)}
	if _, err := h.owner.Exec(ctx, `DELETE FROM deskdb.pgconn_state`); err != nil {
		t.Fatal(err)
	}
	cfg := testutil.Config(t, pool)
	cfg.Limits.RequestsPerMinute, cfg.Limits.UserRequestsPerMinute, cfg.Limits.SignInPerMinute = 1_000_000, 1_000_000, 1_000_000
	for _, f := range configure {
		f(cfg)
	}
	build := func(p *pgxpool.Pool, process app.Process) *app.App {
		a, err := app.New(app.Options{Cfg: cfg, Log: testutil.Logger(t), Pool: p, Secrets: secretstest.Keyring(t, 7), Process: process})
		if err != nil {
			t.Fatalf("build the application: %v", err)
		}
		t.Cleanup(a.Close)
		return a
	}
	serve := build(pool, app.ProcessServe)
	h.manager = build(h.owner, app.ProcessMaintain)
	router := httpx.NewServer(cfg, testutil.Logger(t), "test")
	serve.Routes(router)
	ts := httptest.NewServer(router.Build(serve.SessionMiddleware()))
	t.Cleanup(ts.Close)
	poolsByURL.Store(ts.URL, pool)
	t.Cleanup(func() { poolsByURL.Delete(ts.URL) })
	h.server = &server{t: t, pool: pool, app: serve, url: ts.URL, router: router, mailbox: &mailbox{}}
	var err error
	if h.admin, err = pgx.Connect(ctx, testutil.DatabaseURL(t)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.admin.Close(ctx) })

	h.ada, h.ws = h.server.admin()
	if err := serve.Settings.Update(ctx, userID(h.server, adminEmail), map[string]any{pgconn.KeyEnabled: true}); err != nil {
		t.Fatal(err)
	}
	h.check()

	ada := h.ada
	h.base = createBase(ada, h.ws.ID, "HR")
	h.teams = createTable(ada, h.base.ID, "Teams")
	h.people = createTable(ada, h.base.ID, "People")
	name := primary(ada, h.people)
	h.note = addField(ada, h.people.ID, "Note", "text", nil)
	h.status = tableField(t, h.people, "Status")
	h.salary = addField(ada, h.people.ID, "Salary", "number", map[string]any{"format": "integer"})
	ada.ok(http.MethodPatch, url("fields", h.salary.ID.String()), map[string]any{"personalData": true}, &h.salary)
	h.bonus = addField(ada, h.people.ID, "Bonus", "formula", map[string]any{"formula": "{Salary} * 2"})
	h.team = addField(ada, h.people.ID, "Team", "link", linkBody(h.teams.ID, "", ""))
	team := addRecords(ada, h.teams, "Research")[0]
	h.grace = addRecordsWith(ada, h.people.ID, []api.RecordInput{{Values: map[string]any{
		name.ID.String(): "Grace", h.note.ID.String(): "a note", h.salary.ID.String(): 987654,
	}}})[0]
	updateRecords(ada, h.people.ID, api.RecordPatch{ID: h.grace.ID, Values: map[string]any{h.team.ID.String(): []string{team.ID.String()}}})
	return h
}

func (h *pgBase) check() pgconn.Report {
	h.t.Helper()
	rep, err := h.manager.PgConn.Manager.Check(context.Background())
	if err != nil {
		h.t.Fatalf("check: %v", err)
	}
	return rep
}

// settle runs the queued jobs of the maintenance process.
func (h *pgBase) settle() {
	h.t.Helper()
	ctx := context.Background()
	for {
		rows, err := h.pool.Query(ctx, `
			WITH due AS (DELETE FROM deskdb.jobs WHERE kind = $1 AND state = 'queued' RETURNING payload->>'loginId' AS id)
			SELECT DISTINCT id::uuid FROM due`, pgconn.KindApply)
		if err != nil {
			h.t.Fatal(err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			h.t.Fatal(err)
		}
		if len(ids) == 0 {
			return
		}
		for _, id := range ids {
			if err := h.manager.PgConn.Manager.Apply(ctx, id); err != nil {
				h.t.Fatalf("apply: %v", err)
			}
		}
	}
}

func (h *pgBase) path() string { return url("bases", h.base.ID.String(), "pg-connections") }

// connection makes a connection as c, ready to use.
func (h *pgBase) connection(c *client, body api.PgConnectionCreate) api.PgConnectionSecret {
	h.t.Helper()
	if body.Name == "" {
		body.Name = "Report"
	}
	var out api.PgConnectionSecret
	c.ok(http.MethodPost, h.path(), body, &out)
	keepPassword(out.Connection.Role, out.Password)
	h.settle()
	if got := h.find(out.Connection.ID); got.State != "active" || got.Updating {
		h.t.Fatalf("the connection is %+v", got)
	}
	return out
}

// find is the connection as the owner's list shows it.
func (h *pgBase) find(id uuid.UUID) api.PgConnection {
	h.t.Helper()
	var list api.PgConnections
	h.ada.ok(http.MethodGet, h.path(), nil, &list)
	for _, c := range list.Connections {
		if c.ID == id {
			return c
		}
	}
	h.t.Fatalf("the connection is not in the list: %+v", list)
	return api.PgConnection{}
}

func (h *pgBase) dial(c api.PgConnection) (*pgx.Conn, error) {
	cfg := h.pool.Config().ConnConfig.Copy()
	signInAs(cfg, c.Role)
	// A statement that a client keeps prepared fails once when the columns
	// change; that is PostgreSQL's own answer, not what is tested here.
	cfg.DefaultQueryExecMode = pgx.QueryExecModeExec
	conn, err := pgx.ConnectConfig(context.Background(), cfg)
	if err == nil {
		h.t.Cleanup(func() { _ = conn.Close(context.Background()) })
	}
	return conn, err
}

// open is a session as the connection's role.
func (h *pgBase) open(c api.PgConnection) *pgx.Conn {
	h.t.Helper()
	conn, err := h.dial(c)
	if err != nil {
		h.t.Fatalf("sign in as %s: %v", c.Role, err)
	}
	return conn
}

// columns are the columns of the view "People" as the session sees them.
func (h *pgBase) viewColumns(conn *pgx.Conn, view string) []string {
	h.t.Helper()
	rows, err := conn.Query(context.Background(), `SELECT * FROM `+sqlbuilder.Ident(view))
	if err != nil {
		h.t.Fatalf("read %s: %v", view, err)
	}
	defer rows.Close()
	var out []string
	for _, f := range rows.FieldDescriptions() {
		out = append(out, f.Name)
	}
	for rows.Next() {
	}
	if err := rows.Err(); err != nil {
		h.t.Fatalf("read %s: %v", view, err)
	}
	return out
}

// refused fails unless the statement fails with the text.
func refusedSQL(t testing.TB, conn *pgx.Conn, sql, want string) {
	t.Helper()
	_, err := conn.Exec(context.Background(), sql)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%s: %v, want %q", sql, err, want)
	}
}

const rebuilding = "the views are being built again"

func (h *pgBase) member(email string, role authz.Role) *client {
	return h.server.member(h.ws.ID, email, email, role)
}

func (h *pgBase) user(email string) string { return userID(h.server, email).String() }

func hideFor(role authz.Role, what string) (a api.RoleTableAccess, f api.RoleFieldAccess) {
	a = api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"}
	f = api.RoleFieldAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"}
	switch role {
	case authz.RoleViewer:
		a.Viewer, f.Viewer = what, what
	case authz.RoleEditor:
		a.Editor, f.Editor = what, what
	}
	return a, f
}

func (h *pgBase) hideField(field api.Field, role authz.Role) {
	h.t.Helper()
	open, _ := hideFor("", "")
	_, hide := hideFor(role, "hide")
	h.ada.ok(http.MethodPut, url("tables", field.TableID.String(), "permissions"),
		api.TableAccessRequest{Access: open, Fields: []api.FieldAccessRule{{FieldID: field.ID, Access: hide}}}, nil)
}

func (h *pgBase) hideTable(table api.Table, role authz.Role) {
	h.t.Helper()
	hide, _ := hideFor(role, "hide")
	h.ada.ok(http.MethodPut, url("tables", table.ID.String(), "permissions"), api.TableAccessRequest{Access: hide, Fields: []api.FieldAccessRule{}}, nil)
}

func TestAReadConnectionReadsTheMembersViews(t *testing.T) {
	h := startPgBase(t)
	ctx := context.Background()
	viewer := h.member("viewer@example.org", authz.RoleViewer)
	made := h.connection(viewer, api.PgConnectionCreate{Name: " Monthly report "})
	c := made.Connection
	u, err := neturl.Parse(made.URL)
	if err != nil {
		t.Fatal(err)
	}
	if pw, _ := u.User.Password(); pw != made.Password || len(pw) < 40 || u.User.Username() != c.Role || c.Name != "Monthly report" || c.Schema != pgconn.SchemaOf(c.Role) {
		t.Fatalf("the answer: %+v", made)
	}
	conn := h.open(c)
	var name, note, team string
	var status *string
	if err := conn.QueryRow(ctx, `
		SELECT p."Name", p."Note", p."Status", t."Name" FROM "People" p JOIN "Teams" t ON t.id = ANY (p."Team")`).Scan(&name, &note, &status, &team); err != nil {
		t.Fatal(err)
	}
	if name != "Grace" || note != "a note" || status != nil || team != "Research" {
		t.Fatalf("read %s %s %v %s", name, note, status, team)
	}
	want := []string{"id", "created_at", "updated_at", "Name", "Notes", "Status", "Created", "Last modified", "Note", "Team"}
	if got := h.viewColumns(conn, "People"); !slices.Equal(got, want) {
		t.Fatalf("columns %v, want %v", got, want)
	}

	// A record in the trash is not there; a new one is, without a rebuild.
	h.ada.ok(http.MethodPost, url("tables", h.people.ID.String(), "records", "delete"), map[string]any{"ids": []string{h.grace.ID.String()}}, nil)
	addRecords(h.ada, h.people, "Ada", "Joan")
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM "People" WHERE "Name" <> 'Grace'`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("%d records, %v", n, err)
	}

	var layout api.PgConnectionLayout
	viewer.ok(http.MethodGet, url("pg-connections", c.ID.String(), "describe"), nil, &layout)
	if layout.Schema != c.Schema || len(layout.Views) != 3 || layout.PersonalLeftOut != 2 || len(layout.LeftOut) != 0 {
		t.Errorf("the description: %+v", layout)
	}
	var cols []string
	for _, col := range layout.Views[len(layout.Views)-1].Columns {
		cols = append(cols, col.Column)
	}
	if !slices.Equal(cols, want) {
		t.Errorf("described %v", cols)
	}
	for _, f := range h.check().Findings {
		if f.Role == c.Role {
			t.Errorf("the check complains: %s", f)
		}
	}
}

// What a member's connection may never do, whatever it does to its session.
func TestSQLAttacksReadConnection(t *testing.T) {
	h := startPgBase(t)
	ctx := context.Background()
	other := createBase(h.ada, h.ws.ID, "Other")
	secret := createTable(h.ada, other.ID, "Secret")
	addRecords(h.ada, secret, "hidden away")
	var theirs api.PgConnectionSecret
	h.ada.ok(http.MethodPost, url("bases", other.ID.String(), "pg-connections"), map[string]any{"name": "Other"}, &theirs)
	keepPassword(theirs.Connection.Role, theirs.Password)
	h.settle()

	viewer := h.member("viewer@example.org", authz.RoleViewer)
	mine := h.connection(viewer, api.PgConnectionCreate{}).Connection
	schema, table := h.physical(h.people.ID)
	base := pgx.Identifier{schema, table}.Sanitize()
	// The closed writers of db.EnsureRoles, which the test server may lack.
	if err := pgx.BeginFunc(ctx, h.admin, func(tx pgx.Tx) error { return db.EnsureRoles(ctx, tx, db.Passwords{}) }); err != nil {
		t.Fatal(err)
	}

	for _, sql := range []string{
		`SELECT * FROM ` + theirs.Connection.Schema + `."Secret"`,
		`SELECT * FROM ` + base, `SELECT * FROM deskdb.users`, `SELECT * FROM deskdb.pg_logins`, `SELECT * FROM deskdb.pg_read_connections`,
		`SELECT * FROM deskdb.links`, `SELECT * FROM deskdb.sql_leases`, `SELECT rolpassword FROM pg_authid`,
		`INSERT INTO "People" (id) VALUES (gen_random_uuid())`, `UPDATE "People" SET "Name" = 'x'`, `DELETE FROM "People"`, `TRUNCATE "People"`,
		`DELETE FROM ` + base, `UPDATE deskdb.pg_read_connections SET expires_at = NULL`,
		`SELECT * FROM "People" FOR UPDATE`,
		`CREATE TABLE x (a int)`, `CREATE TABLE ` + mine.Schema + `.x (a int)`, `CREATE VIEW v AS SELECT 1`, `CREATE SCHEMA evil`,
		`CREATE FUNCTION f() RETURNS int LANGUAGE sql AS 'SELECT 1'`, `CREATE FUNCTION pg_temp.f() RETURNS int LANGUAGE sql AS 'SELECT 1'`,
		`DROP VIEW "People"`, `ALTER VIEW "People" SET (security_barrier = false)`, `CREATE OR REPLACE VIEW "People" AS SELECT 1 AS id`,
		`GRANT ` + mine.Role + ` TO ` + theirs.Connection.Role,
		`CREATE TEMP TABLE t (a int)`, `SELECT * INTO TEMP t FROM "People"`,
		`COPY (SELECT 1) TO PROGRAM 'true'`, `COPY (SELECT 1) TO '/tmp/pc03'`, `COPY "People" FROM STDIN`, `SELECT pg_read_file('/etc/passwd')`,
		`SET ROLE deskdb_app`, `SET ROLE deskdb_bases`, `SET ROLE ` + theirs.Connection.Role, `SET SESSION AUTHORIZATION deskdb_app`,
		`ALTER ROLE ` + mine.Role + ` VALID UNTIL 'infinity'`, `ALTER ROLE ` + mine.Role + ` CONNECTION LIMIT 100`,
		`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = 'deskdb_app'`,
		`SELECT lo_create(0)`, `SELECT lo_from_bytea(0, 'x')`, `SELECT pg_logical_emit_message(false, 'x', 'y')`,
		`DO $$ BEGIN EXECUTE 'SET ROLE deskdb_bases'; END $$`,
	} {
		// Each in a session that lifted every limit it can.
		conn := h.open(mine)
		for _, set := range []string{`SET default_transaction_read_only = off`, `SET statement_timeout = 0`, `SET transaction_read_only = off`} {
			if _, err := conn.Exec(ctx, set); err != nil {
				t.Fatalf("%s: %v", set, err)
			}
		}
		if tag, err := conn.Exec(ctx, sql); err == nil {
			t.Errorf("%s was allowed: %s", sql, tag)
		}
		_ = conn.Close(ctx)
	}
	conn := h.open(mine)
	// PostgreSQL only warns about a right that is not one's own to give.
	if _, err := conn.Exec(ctx, `SET default_transaction_read_only = off`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `GRANT SELECT ON "People" TO PUBLIC; RESET default_transaction_read_only`); err != nil {
		t.Fatal(err)
	}
	refusedSQL(t, h.open(theirs.Connection), `SELECT * FROM `+mine.Schema+`."People"`, "permission denied")
	// Without lifting it, the session is read-only.
	refusedSQL(t, conn, `CREATE TABLE x (a int)`, "read-only transaction")

	// A function that tells what it is given sees nothing the view leaves out,
	// also while the connection is closed.
	if _, err := h.pool.Exec(ctx, `INSERT INTO deskdb.pg_read_changes (connection_id, kind) VALUES ($1, 'shrink')`, mine.ID); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`SELECT * FROM "People"`, `SELECT 1 FROM "People" WHERE "Name"::int = 1`,
		`SELECT 1/("Name" = 'Grace')::int FROM "People"`, `SELECT id FROM "People" ORDER BY "Note" LIMIT 1`,
		`SELECT xmin FROM (SELECT "Name"::numeric AS xmin FROM "People" OFFSET 0) q`,
		`EXPLAIN ANALYZE SELECT * FROM "People"`,
	} {
		_, err := conn.Exec(ctx, sql)
		if err == nil || !strings.Contains(err.Error(), rebuilding) || strings.Contains(err.Error(), "Grace") {
			t.Errorf("%s on a closed connection: %v", sql, err)
		}
	}

	var there bool
	if err := h.admin.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = 'evil')
		OR EXISTS (SELECT 1 FROM pg_class WHERE relname IN ('x', 'v', 't') AND relnamespace NOT IN (SELECT oid FROM pg_namespace WHERE nspname LIKE 'b\_%'))
		OR EXISTS (SELECT 1 FROM pg_largeobject_metadata)`).Scan(&there); err != nil || there {
		t.Errorf("an attack left something behind (%v)", err)
	}
	for _, f := range h.check().Findings {
		if f.Role == mine.Role {
			t.Errorf("the check complains: %s", f)
		}
	}
}

// Everything that takes something away closes the views with its own commit;
// the new views come with the job.
func TestAConnectionFollowsTheMembersRights(t *testing.T) {
	h := startPgBase(t)
	ctx := context.Background()
	viewer := h.member("viewer@example.org", authz.RoleViewer)
	viewerID := h.user("viewer@example.org")
	c := h.connection(viewer, api.PgConnectionCreate{}).Connection
	conn := h.open(c)
	people := []string{"id", "created_at", "updated_at", "Name", "Notes", "Status", "Created", "Last modified", "Note", "Team"}
	without := func(names ...string) []string {
		return slices.DeleteFunc(slices.Clone(people), func(s string) bool { return slices.Contains(names, s) })
	}
	want := func(what string, cols []string) {
		t.Helper()
		h.settle()
		if got := h.viewColumns(conn, "People"); !slices.Equal(got, cols) {
			t.Fatalf("%s: columns %v, want %v", what, got, cols)
		}
	}
	// closed: the next statement of the open session is refused.
	closed := func(what string) {
		t.Helper()
		if _, err := conn.Exec(ctx, `SELECT id FROM "People"`); err == nil || !strings.Contains(err.Error(), rebuilding) {
			t.Fatalf("%s: %v", what, err)
		}
		if !h.find(c.ID).Updating {
			t.Errorf("%s: the list does not say that the views are being built", what)
		}
	}
	// open: more to see, or other names, leaves the old views in use.
	open := func(what string) {
		t.Helper()
		if _, err := conn.Exec(ctx, `SELECT id FROM "People"`); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	want("at first", people)

	h.hideField(h.note, authz.RoleViewer)
	closed("a field rule")
	want("a field rule", without("Note"))
	h.hideField(h.note, authz.RoleEditor)
	h.settle()
	want("the rule moved to another role", people)

	h.hideTable(h.teams, authz.RoleViewer)
	closed("a table rule")
	want("a table rule", without("Team"))
	refusedSQL(t, conn, `SELECT * FROM "Teams"`, "does not exist")
	h.hideTable(h.teams, "")
	want("the table rule gone", people)

	role := url("bases", h.base.ID.String(), "members", viewerID, "role")
	h.ada.ok(http.MethodPut, role, api.BaseRoleRequest{Role: "editor"}, nil)
	closed("a base role")
	want("as an editor of the base", without("Note"))
	h.ada.ok(http.MethodPut, role, api.BaseRoleRequest{Role: "workspace"}, nil)
	closed("the base role gone")
	want("as a viewer again", people)
	h.ada.ok(http.MethodPatch, url("workspaces", h.ws.ID.String(), "members", viewerID), map[string]any{"role": "editor"}, nil)
	closed("a workspace role")
	want("as an editor", without("Note"))
	h.ada.ok(http.MethodPatch, url("workspaces", h.ws.ID.String(), "members", viewerID), map[string]any{"role": "viewer"}, nil)
	want("as a viewer", people)

	h.ada.ok(http.MethodPatch, url("fields", h.note.ID.String()), map[string]any{"personalData": true}, nil)
	closed("a personal field")
	want("a personal field", without("Note"))
	h.ada.ok(http.MethodPatch, url("fields", h.note.ID.String()), map[string]any{"personalData": false}, nil)
	want("no personal field", people)
	h.ada.ok(http.MethodPut, url("tables", h.teams.ID.String(), "personal-data"), map[string]any{"personalData": true}, nil)
	closed("a personal table")
	want("a personal table", without("Team")) // a link shows the primary value of the other table
	h.ada.ok(http.MethodPut, url("tables", h.teams.ID.String(), "personal-data"), map[string]any{"personalData": false}, nil)
	want("no personal table", people)

	h.ada.ok(http.MethodPatch, url("fields", h.note.ID.String()), map[string]any{"name": "Remark"}, nil)
	open("a rename")
	renamed := slices.Clone(people)
	renamed[slices.Index(renamed, "Note")] = "Remark"
	want("a rename", renamed)
	h.ada.ok(http.MethodPatch, url("fields", h.note.ID.String()), map[string]any{"name": "Note"}, nil)
	extra := addField(h.ada, h.people.ID, "Extra", "text", nil)
	open("a new field")
	want("a new field", append(slices.Clone(people), "Extra"))
	trashField(h.ada, extra.ID).wantStatus(http.StatusNoContent)
	closed("a field in the trash")
	want("a field in the trash", people)
	// Dropping the column for good works although the views were there.
	h.ada.send(http.MethodDelete, url("trash", trashItem(h.ada, h.ws.ID, "field", extra.ID).ID.String()), nil).wantStatus(http.StatusNoContent)
	want("a purged field", people)
	// So does a change of its type.
	h.ada.ok(http.MethodPost, url("fields", h.note.ID.String(), "conversion"),
		map[string]any{"type": "longText", "token": conversionPreview(h.ada, h.note.ID, "longText").Token}, nil)
	want("a converted field", people)

	trashField(h.ada, h.team.ID).wantStatus(http.StatusNoContent)
	want("a link in the trash", without("Team"))
	h.ada.send(http.MethodDelete, url("tables", h.teams.ID.String()), nil).wantStatus(http.StatusNoContent)
	closed("a table in the trash")
	want("a table in the trash", without("Team"))

	h.ada.send(http.MethodDelete, url("bases", h.base.ID.String()), nil).wantStatus(http.StatusNoContent)
	if _, err := conn.Exec(ctx, `SELECT 1 FROM "People"`); err == nil || !strings.Contains(err.Error(), rebuilding) {
		t.Fatalf("a base in the trash: %v", err)
	}
	h.settle()
	refusedSQL(t, conn, `SELECT * FROM "People"`, "does not exist")
	h.ada.ok(http.MethodPost, url("trash", trashItem(h.ada, h.ws.ID, "base", h.base.ID).ID.String(), "restore"), nil, nil)
	want("the base restored", without("Team"))

	// Purged for good, the base takes the connection with it.
	h.ada.send(http.MethodDelete, url("bases", h.base.ID.String()), nil).wantStatus(http.StatusNoContent)
	h.ada.send(http.MethodDelete, url("trash", trashItem(h.ada, h.ws.ID, "base", h.base.ID).ID.String()), nil).wantStatus(http.StatusNoContent)
	h.settle()
	h.gone(c)
}

// gone fails unless role, schema and rows of a connection are gone.
func (h *pgBase) gone(c api.PgConnection) {
	h.t.Helper()
	var left int
	if err := h.admin.QueryRow(context.Background(), `
		SELECT (SELECT count(*) FROM pg_roles WHERE rolname = $1) + (SELECT count(*) FROM pg_namespace WHERE nspname = $2)
		     + (SELECT count(*) FROM deskdb.pg_logins WHERE role_name = $1) + (SELECT count(*) FROM deskdb.pg_read_connections WHERE id = $3)
		     + (SELECT count(*) FROM deskdb.pg_read_changes WHERE connection_id = $3)`, c.Role, c.Schema, c.ID).Scan(&left); err != nil || left != 0 {
		h.t.Fatalf("%d things are left of %s, %v", left, c.Role, err)
	}
}

func (h *pgBase) shut(c api.PgConnection, conn *pgx.Conn, reason string) {
	h.t.Helper()
	got := h.find(c.ID)
	if got.State != "disabled" || got.Reason != reason {
		h.t.Fatalf("the connection is %s (%s), want disabled (%s)", got.State, got.Reason, reason)
	}
	if conn != nil && conn.Ping(context.Background()) == nil {
		h.t.Error("the open session goes on")
	}
	if _, err := h.dial(c); reason == "expired" && err != nil && strings.Contains(err.Error(), "password authentication failed") {
		// A server that asks for the password refuses an expired one first.
	} else if err == nil || !strings.Contains(err.Error(), "not permitted to log in") {
		h.t.Errorf("signing in: %v", err)
	}
	if n := h.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'pg_connection.disable' AND object_id = $1
		AND workspace_id = $2 AND details->>'reason' = $3`, c.ID.String(), h.ws.ID, reason); n != 1 {
		h.t.Errorf("%d audit events", n)
	}
}

func TestAMemberWhoLeavesLosesTheConnection(t *testing.T) {
	h := startPgBase(t)
	viewer := h.member("viewer@example.org", authz.RoleViewer)
	id := h.user("viewer@example.org")
	c := h.connection(viewer, api.PgConnectionCreate{}).Connection
	conn := h.open(c)
	h.ada.send(http.MethodDelete, url("workspaces", h.ws.ID.String(), "members", id), nil).wantStatus(http.StatusNoContent)
	refusedSQL(t, conn, `SELECT * FROM "People"`, rebuilding)
	h.settle()
	h.shut(c, conn, "no_access")
	viewer.send(http.MethodDelete, url("pg-connections", c.ID.String()), nil).wantStatus(http.StatusNotFound)

	// Back in the workspace, a new password brings it back.
	if _, err := h.pool.Exec(context.Background(), `INSERT INTO deskdb.memberships (workspace_id, user_id, role) VALUES ($1, $2, 'viewer')`, h.ws.ID, id); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if got := h.find(c.ID); got.State != "disabled" {
		t.Fatalf("the connection came back by itself: %+v", got)
	}
	var again api.PgConnectionSecret
	viewer.ok(http.MethodPost, url("pg-connections", c.ID.String(), "rotate"), nil, &again)
	keepPassword(c.Role, again.Password)
	h.settle()
	if again.Password == "" || h.find(c.ID).State != "active" {
		t.Fatalf("after a new password: %+v", h.find(c.ID))
	}
	h.viewColumns(h.open(c), "People")

	// A closed account.
	h.ada.ok(http.MethodPatch, apiPrefix+"/admin/users/"+id, map[string]any{"disabled": true}, nil)
	h.settle()
	h.shut(c, nil, "owner_inactive")
}

func TestAnExpiredConnectionIsClosed(t *testing.T) {
	h := startPgBase(t)
	ctx := context.Background()
	soon := time.Now().Add(3 * time.Second)
	h.ada.send(http.MethodPost, h.path(), map[string]any{"name": "Late", "expiresAt": time.Now().Add(-time.Hour)}).
		refused(http.StatusUnprocessableEntity, "future")
	c := h.connection(h.ada, api.PgConnectionCreate{ExpiresAt: &soon}).Connection
	conn := h.open(c)
	h.viewColumns(conn, "People")
	var until time.Time
	if err := h.admin.QueryRow(ctx, `SELECT rolvaliduntil FROM pg_roles WHERE rolname = $1`, c.Role).Scan(&until); err != nil || until.Sub(soon).Abs() > time.Millisecond {
		t.Fatalf("the role is valid until %v, want %v (%v)", until, soon, err)
	}
	time.Sleep(time.Until(soon) + 50*time.Millisecond)
	refusedSQL(t, conn, `SELECT * FROM "People"`, "has expired")
	if err := h.app.PgReads.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.shut(c, conn, "expired")
	h.ada.send(http.MethodPost, url("pg-connections", c.ID.String(), "rotate"), nil).refused(http.StatusConflict, "expired")
}

// Personal data needs both: the member may see it, and the connection says so.
func TestPersonalDataNeedsBothFlags(t *testing.T) {
	h := startPgBase(t)
	ctx := context.Background()
	salary := func(c api.PgConnection) (n int, shown bool) {
		conn := h.open(c)
		defer func() { _ = conn.Close(ctx) }()
		if !slices.Contains(h.viewColumns(conn, "People"), "Salary") {
			return 0, false
		}
		if err := conn.QueryRow(ctx, `SELECT "Salary" FROM "People"`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n, true
	}
	plain := h.connection(h.ada, api.PgConnectionCreate{}).Connection
	if _, shown := salary(plain); shown {
		t.Error("personal data without the connection's flag")
	}
	var layout api.PgConnectionLayout
	h.ada.ok(http.MethodGet, url("pg-connections", plain.ID.String(), "describe"), nil, &layout)
	if want := []api.PgConnectionGap{{Table: "People", Field: "Salary", Reason: "personal"}, {Table: "People", Field: "Bonus", Reason: "personal"}}; !slices.Equal(layout.LeftOut, want) {
		t.Errorf("left out %+v", layout.LeftOut)
	}
	with := h.connection(h.ada, api.PgConnectionCreate{PersonalData: true}).Connection
	if n, _ := salary(with); n != 987654 {
		t.Errorf("salary %d", n)
	}

	// Only an owner may ask for it.
	admin := h.member("second@example.org", authz.RoleAdmin)
	admin.send(http.MethodPost, h.path(), map[string]any{"name": "x", "personalData": true}).refused(http.StatusForbidden, "owner")

	// The flag without the permission shows nothing: an owner who became an editor.
	grace := h.member("grace@example.org", authz.RoleOwner)
	hers := h.connection(grace, api.PgConnectionCreate{PersonalData: true}).Connection
	if _, shown := salary(hers); !shown {
		t.Fatal("an owner does not see the salary")
	}
	conn := h.open(hers)
	h.ada.ok(http.MethodPatch, url("workspaces", h.ws.ID.String(), "members", h.user("grace@example.org")), map[string]any{"role": "editor"}, nil)
	refusedSQL(t, conn, `SELECT "Salary" FROM "People"`, rebuilding)
	h.settle()
	if _, shown := salary(hers); shown {
		t.Error("personal data without the member's permission")
	}
	// A masked field stays out as well.
	h.ada.ok(http.MethodPatch, url("fields", h.note.ID.String()), map[string]any{"personalData": true, "personalHandling": "masked"}, nil)
	h.settle()
	if slices.Contains(h.viewColumns(h.open(hers), "People"), "Note") {
		t.Error("a masked field is in the view")
	}
}

func TestOwnersSeeAndRevokeEveryConnection(t *testing.T) {
	h := startPgBase(t)
	viewer := h.member("viewer@example.org", authz.RoleViewer)
	admin := h.member("second@example.org", authz.RoleAdmin)
	mine := h.connection(h.ada, api.PgConnectionCreate{Name: "Ada's"}).Connection
	theirs := h.connection(viewer, api.PgConnectionCreate{Name: "Viewer's"}).Connection
	names := func(c *client) (out []string) {
		var list api.PgConnections
		c.ok(http.MethodGet, h.path(), nil, &list)
		if !list.Available {
			t.Errorf("not available: %s", list.UnavailableReason)
		}
		for _, x := range list.Connections {
			out = append(out, x.Name)
		}
		return out
	}
	if a, v, o := names(h.ada), names(viewer), names(admin); !slices.Equal(a, []string{"Ada's", "Viewer's"}) || !slices.Equal(v, []string{"Viewer's"}) || o != nil {
		t.Fatalf("lists: owner %v, viewer %v, admin %v", a, v, o)
	}
	for _, c := range []*client{viewer, admin} {
		c.send(http.MethodDelete, url("pg-connections", mine.ID.String()), nil).wantStatus(http.StatusNotFound)
		c.send(http.MethodGet, url("pg-connections", mine.ID.String(), "describe"), nil).wantStatus(http.StatusNotFound)
		c.send(http.MethodPost, url("pg-connections", mine.ID.String(), "rotate"), nil).wantStatus(http.StatusNotFound)
	}
	// A password belongs to its member, also for an owner.
	h.ada.send(http.MethodPost, url("pg-connections", theirs.ID.String(), "rotate"), nil).refused(http.StatusForbidden, "revoke")

	conn := h.open(theirs)
	h.ada.send(http.MethodDelete, url("pg-connections", theirs.ID.String()), nil).wantStatus(http.StatusNoContent)
	refusedSQL(t, conn, `SELECT * FROM "People"`, "was revoked")
	h.settle()
	h.gone(theirs)
	if conn.Ping(context.Background()) == nil {
		t.Error("the session of a revoked connection goes on")
	}
}

func TestMakingAConnectionNeedsARecentSignIn(t *testing.T) {
	h := startPgBase(t)
	c := h.connection(h.ada, api.PgConnectionCreate{}).Connection
	rotate := url("pg-connections", c.ID.String(), "rotate")
	token := createGrantToken(h.ada, "everything", api.TokenGrant{WorkspaceID: h.ws.ID,
		Capabilities: []string{"read", "records", "schema", "delete", "manage", "personal"}})
	bot := &client{t: t, base: h.url, http: &http.Client{Transport: &recordingTransport{token: token.Secret}, Timeout: 20 * time.Second}}
	bot.send(http.MethodPost, h.path(), map[string]any{"name": "x"}).refused(http.StatusForbidden, "API tokens cannot")
	bot.send(http.MethodPost, rotate, nil).refused(http.StatusForbidden, "API tokens cannot")
	age(h.server, adminEmail)
	for _, r := range []response{h.ada.send(http.MethodPost, h.path(), map[string]any{"name": "x"}), h.ada.send(http.MethodPost, rotate, nil)} {
		if r.status != http.StatusForbidden || !strings.HasSuffix(problemType(r), "reauthentication-required") {
			t.Errorf("without a recent sign-in: %d %s", r.status, r.body)
		}
	}
	// Listing and revoking do not make a credential.
	bot.ok(http.MethodGet, h.path(), nil, nil)
	bot.send(http.MethodDelete, url("pg-connections", c.ID.String()), nil).wantStatus(http.StatusNoContent)

	h.set(pgconn.KeyEnabled, false)
	var list api.PgConnections
	h.ada.ok(http.MethodGet, h.path(), nil, &list)
	if list.Available || list.UnavailableReason != "off" {
		t.Errorf("switched off: %+v", list)
	}
}

func (h *pgBase) set(key string, v any) {
	h.t.Helper()
	if err := h.app.Settings.Update(context.Background(), userID(h.server, adminEmail), map[string]any{key: v}); err != nil {
		h.t.Fatal(err)
	}
}

// A workspace that starts to require two factors closes the connections made
// without them.
func TestAConnectionKeepsTheTwoFactorRequirement(t *testing.T) {
	h := startPgBase(t)
	c := h.connection(h.ada, api.PgConnectionCreate{}).Connection
	if _, err := h.pool.Exec(context.Background(), `UPDATE deskdb.workspaces SET require_two_factor = true WHERE id = $1`, h.ws.ID); err != nil {
		t.Fatal(err)
	}
	h.settle()
	var state, reason string
	if err := h.pool.QueryRow(context.Background(), `SELECT state, disabled_reason FROM deskdb.pg_logins WHERE role_name = $1`, c.Role).Scan(&state, &reason); err != nil {
		t.Fatal(err)
	}
	if state != "disabled" || reason != "two_factor" {
		t.Errorf("%s (%s)", state, reason)
	}
	if _, err := h.dial(c); err == nil {
		t.Error("it can still sign in")
	}
}

// A session that lifts its time limits and keeps a transaction open must not
// stop a change of the base, nor its own login from being switched off.
func TestAConnectionCannotBlockDeskDB(t *testing.T) {
	h := startPgBase(t)
	ctx := context.Background()
	c := h.connection(h.ada, api.PgConnectionCreate{}).Connection
	squat := func(sql ...string) *pgx.Conn {
		t.Helper()
		conn := h.open(c)
		for _, s := range append([]string{`SET statement_timeout = 0`, `SET idle_in_transaction_session_timeout = 0`}, sql...) {
			if _, err := conn.Exec(ctx, s); err != nil {
				t.Fatalf("%s: %v", s, err)
			}
		}
		return conn
	}
	background, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := h.manager.StartMaintenance(background); err != nil {
		t.Fatal(err)
	}
	extra := addField(h.ada, h.people.ID, "Extra", "text", nil)
	trashField(h.ada, extra.ID).wantStatus(http.StatusNoContent)
	active := func(what string) {
		t.Helper()
		testutil.EventuallyState(t, 40*time.Second, what, func() (bool, string) {
			got := h.find(c.ID)
			return got.State == "active" && !got.Updating, fmt.Sprintf("%+v", got)
		})
	}
	active("the views after the first changes")

	// The views themselves, while a column is dropped.
	conn := squat(`BEGIN`, `SELECT * FROM "People"`)
	started := time.Now()
	h.ada.send(http.MethodDelete, url("trash", trashItem(h.ada, h.ws.ID, "field", extra.ID).ID.String()), nil).wantStatus(http.StatusNoContent)
	t.Logf("the change waited %s", time.Since(started).Round(time.Millisecond))
	if conn.Ping(ctx) == nil {
		t.Error("the blocking session goes on")
	}
	active("the views after the purge")

	// The lock of its own login's jobs, then a change that needs one.
	var login uuid.UUID
	if err := h.pool.QueryRow(ctx, `SELECT login_id FROM deskdb.pg_read_connections WHERE id = $1`, c.ID).Scan(&login); err != nil {
		t.Fatal(err)
	}
	squat(`SELECT pg_advisory_lock(hashtextextended('deskdb.pgconn:` + login.String() + `', 0))`)
	h.hideField(h.note, authz.RoleViewer)
	active("the views with the login's lock taken")

	// The check disables a login that takes locks, even its own.
	conn = squat(`SELECT pg_advisory_lock(hashtextextended('deskdb.pgconn:` + login.String() + `', 0))`)
	rep := h.check()
	if !slices.ContainsFunc(rep.Findings, func(f pgconn.Finding) bool { return f.Role == c.Role && f.Check == "locks" && f.Off }) {
		t.Errorf("findings %v", rep.Findings)
	}
	if got := h.find(c.ID); got.State != "disabled" || got.Reason != "check_failed" || conn.Ping(ctx) == nil {
		t.Errorf("the login goes on: %+v", got)
	}
}

// A build never opens a connection for rights it has not seen: a change that
// commits while it runs stays marked.
func TestABuildThatMissesAChangeStaysClosed(t *testing.T) {
	h := startPgBase(t)
	ctx := context.Background()
	viewer := h.member("viewer@example.org", authz.RoleViewer)
	c := h.connection(viewer, api.PgConnectionCreate{}).Connection
	conn := h.open(c)

	// A rule that is written but not committed while the build runs.
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `INSERT INTO deskdb.field_access (field_id, role, access) VALUES ($1, 'viewer', 'hide')`, h.note.ID); err != nil {
		t.Fatal(err)
	}
	h.ada.ok(http.MethodPatch, url("fields", h.status.ID.String()), map[string]any{"name": "State"}, nil)
	h.settle()
	if got := h.viewColumns(conn, "People"); !slices.Contains(got, "State") || !slices.Contains(got, "Note") {
		t.Fatalf("columns %v", got)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	refusedSQL(t, conn, `SELECT "Note" FROM "People"`, rebuilding)

	// Its job got lost: the sweep asks again.
	if _, err := h.pool.Exec(ctx, `DELETE FROM deskdb.jobs WHERE kind = $1`, pgconn.KindApply); err != nil {
		t.Fatal(err)
	}
	if _, err := h.pool.Exec(ctx, `UPDATE deskdb.pg_read_changes SET at = at - interval '1 minute'`); err != nil {
		t.Fatal(err)
	}
	if err := h.app.PgReads.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if got := h.viewColumns(conn, "People"); slices.Contains(got, "Note") {
		t.Fatalf("columns %v", got)
	}

	// The server cannot read what the connection reads by granting it to itself.
	var pgErr interface{ SQLState() string }
	_, err = h.pool.Exec(ctx, `SET ROLE `+c.Role)
	if !errors.As(err, &pgErr) {
		t.Errorf("the server may act as the login: %v", err)
	}
}

func TestAMembersConnectionsAreCounted(t *testing.T) {
	h := startPgBase(t)
	for i := range 10 {
		h.ada.ok(http.MethodPost, h.path(), map[string]any{"name": fmt.Sprint(i)}, nil)
	}
	h.ada.send(http.MethodPost, h.path(), map[string]any{"name": "one more"}).refused(http.StatusConflict, "10 read connections")
}

// A snapshot restored over the base drops and loads the tables that the views
// read, also while a session holds them.
func TestAConnectionSurvivesARestoreOfItsBase(t *testing.T) {
	h := startPgBase(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := h.connection(h.ada, api.PgConnectionCreate{}).Connection
	for _, start := range []func(context.Context) error{h.app.Start, h.manager.StartMaintenance} {
		if err := start(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var run snapshots.SnapshotRun
	h.ada.ok(http.MethodPost, url("bases", h.base.ID.String(), "snapshots"), map[string]string{"name": "Before"}, &run)
	if run = waitSnapRun(t, h.ada, run.ID); run.State != "done" {
		t.Fatalf("snapshot: %+v", run)
	}
	trashField(h.ada, h.note.ID).wantStatus(http.StatusNoContent)
	active := func() {
		t.Helper()
		testutil.EventuallyState(t, 30*time.Second, "the new views", func() (bool, string) {
			got := h.find(c.ID)
			return got.State == "active" && !got.Updating, fmt.Sprintf("%+v", got)
		})
	}
	active()
	conn := h.open(c)
	for _, sql := range []string{`SET idle_in_transaction_session_timeout = 0`, `BEGIN`, `SELECT * FROM "People"`} {
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	h.ada.ok(http.MethodPost, url("snapshots", run.SnapshotID.String(), "restore"), nil, &run)
	if run = waitSnapRun(t, h.ada, run.ID); run.State != "done" {
		t.Fatalf("restore: %+v", run)
	}
	active()
	if got := h.viewColumns(h.open(c), "People"); !slices.Contains(got, "Note") {
		t.Errorf("columns %v", got)
	}
}

// After a restore of the whole instance on the same server the logins are
// still there, so their views must be the archive's.
func TestAConnectionAfterAnInstanceRestore(t *testing.T) {
	h := startPgBase(t)
	ctx := context.Background()
	c := h.connection(h.ada, api.PgConnectionCreate{}).Connection
	owner := testutil.OwnerPool(t, h.pool)
	eng := &backup.Engine{Pool: owner, Tools: toolsFor(owner), DataDir: t.TempDir(), Version: "test-1.2.3"}
	path, _ := writeArchive(t, eng, backup.Instance())
	trashField(h.ada, h.note.ID).wantStatus(http.StatusNoContent)
	h.settle()
	h.pool.Reset() // as if the server and the maintenance process were stopped
	h.owner.Reset()
	testutil.EventuallyState(t, 10*time.Second, "their sessions to end", func() (bool, string) {
		var n int
		err := h.admin.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND application_name = 'deskdb'
			AND pid <> pg_backend_pid() AND usename <> $1`, owner.Config().ConnConfig.User).Scan(&n)
		return err == nil && n == 0, fmt.Sprint(n, err)
	})
	if _, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{ForceReplace: true}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if _, err := h.open(c).Exec(ctx, `SELECT * FROM "People"`); err == nil {
		t.Error("the connection reads before its views are built")
	}
	h.check()
	if err := h.app.PgReads.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if got := h.viewColumns(h.open(c), "People"); !slices.Contains(got, "Note") {
		t.Errorf("columns %v", got)
	}
}
