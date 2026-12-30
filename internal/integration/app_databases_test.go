package integration

// PC04: app databases. The admin API runs on a server process, and the test
// runs the jobs of the maintenance process itself.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/app"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/pgconn"
	"github.com/Delogon/deskdb/internal/secrets/secretstest"
	"github.com/Delogon/deskdb/internal/testutil"
)

func init() {
	for _, a := range []audit.Action{
		audit.AppDatabaseCreate, audit.AppDatabaseRotate, audit.AppDatabaseUpdate, audit.AppDatabaseLimitChange,
		audit.AppDatabaseDisable, audit.AppDatabaseRestore, audit.AppDatabaseDrop,
	} {
		auditedElsewhere[a] = "TestAppDatabaseIsItsOwnersAlone and TestAppDatabaseDeletion"
	}
}

type appDBs struct {
	*logins
	c *client // an instance admin
}

// startAppDBs has no backups of its own: a drop just drops, unless the test
// sets some.
func startAppDBs(t *testing.T, configure func(*kernel.Config)) *appDBs {
	t.Helper()
	d := startAppDBsWithBackups(t, configure)
	d.manager.AppDatabases.SetBackups(nil)
	return d
}

func startAppDBsWithBackups(t *testing.T, configure func(*kernel.Config)) *appDBs {
	t.Helper()
	ctx := context.Background()
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	relaxAdminSecondFactor(t, pool)
	owner := testutil.RoleManagerPool(t, pool)
	f := &logins{t: t, pool: pool, owner: owner}
	f.exec(owner, `DELETE FROM deskdb.pgconn_state`)
	f.exec(owner, `DELETE FROM deskdb.instance_alerts`)
	var err error
	if f.admin, err = pgx.Connect(ctx, testutil.DatabaseURL(t)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.admin.Close(ctx) })
	cfg := testutil.Config(t, pool)
	cfg.Limits.RequestsPerMinute, cfg.Limits.UserRequestsPerMinute = 1_000_000, 1_000_000
	if configure != nil {
		configure(cfg)
	}
	build := func(p *pgxpool.Pool, process app.Process) *app.App {
		a, err := app.New(app.Options{Cfg: cfg, Log: testutil.Logger(t), Pool: p, Secrets: secretstest.Keyring(t, 7), Process: process})
		if err != nil {
			t.Fatalf("build the application: %v", err)
		}
		t.Cleanup(a.Close)
		return a
	}
	f.server, f.manager = build(pool, app.ProcessServe), build(owner, app.ProcessMaintain)
	router := httpx.NewServer(cfg, testutil.Logger(t), "test")
	f.server.Routes(router)
	ts := httptest.NewServer(router.Build(f.server.SessionMiddleware()))
	poolsByURL.Store(ts.URL, pool)
	t.Cleanup(func() { poolsByURL.Delete(ts.URL); ts.Close() })
	s := &server{t: t, pool: pool, app: f.server, url: ts.URL, router: router, mailbox: &mailbox{}}
	c, _ := s.admin()
	d := &appDBs{logins: f, c: c}
	if err := f.pool.QueryRow(ctx, `SELECT id FROM deskdb.users WHERE email = $1`, adminEmail).Scan(&d.user.ID); err != nil {
		t.Fatal(err)
	}
	f.set(pgconn.KeyEnabled, true)
	f.check()
	return d
}

// work runs what is queued for a database, as maintain does.
func (d *appDBs) work(id uuid.UUID) error {
	var login uuid.UUID
	if err := d.pool.QueryRow(context.Background(), `SELECT login_id FROM deskdb.app_databases WHERE id = $1`, id).Scan(&login); err != nil {
		d.t.Fatal(err)
	}
	ctx := context.Background()
	if err := d.manager.PgConn.Manager.Apply(ctx, login); err != nil {
		return err
	}
	// A drop goes on after the last backup, another job.
	var waits bool
	if err := d.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deskdb.app_databases WHERE id = $1 AND state = 'dropping')`, id).Scan(&waits); err != nil {
		d.t.Fatal(err)
	}
	if !waits {
		return nil
	}
	if err := d.manager.AppDatabases.BackUpBeforeDrop(ctx, login); err != nil {
		return err
	}
	return d.manager.PgConn.Manager.Apply(ctx, login)
}

func (d *appDBs) mustWork(id uuid.UUID) {
	d.t.Helper()
	if err := d.work(id); err != nil {
		d.t.Fatalf("apply: %v", err)
	}
}

func (d *appDBs) maintain() {
	d.t.Helper()
	if err := d.manager.AppDatabases.Maintain(context.Background()); err != nil {
		d.t.Fatalf("maintain: %v", err)
	}
}

func (d *appDBs) create(body api.AppDatabaseCreate) api.AppDatabaseSecret {
	d.t.Helper()
	if body.Name == "" {
		body.Name = "t" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20]
	}
	var out api.AppDatabaseSecret
	d.c.send(http.MethodPost, url("admin", "app-databases"), body).wantStatus(http.StatusCreated)
	r := d.c.send(http.MethodGet, url("admin", "app-databases"), nil)
	var list api.AppDatabaseList
	r.into(&list)
	for _, x := range list.Databases {
		if x.Name == body.Name {
			d.mustWork(x.ID)
		}
	}
	// A new password, so that the test has one.
	i := slices.IndexFunc(list.Databases, func(x api.AppDatabase) bool { return x.Name == body.Name })
	if i < 0 {
		d.t.Fatalf("%s is not listed: %s", body.Name, r.body)
	}
	d.c.ok(http.MethodPost, url("admin", "app-databases", list.Databases[i].ID.String(), "rotate"), nil, &out)
	keepPassword(out.Database.Role, out.Password)
	d.mustWork(out.Database.ID)
	out.Database = d.one(out.Database.ID)
	return out
}

func (d *appDBs) one(id uuid.UUID) api.AppDatabase {
	d.t.Helper()
	var list api.AppDatabaseList
	d.c.ok(http.MethodGet, url("admin", "app-databases"), nil, &list)
	for _, x := range list.Databases {
		if x.ID == id {
			return x
		}
	}
	d.t.Fatalf("the database %s is not listed", id)
	return api.AppDatabase{}
}

func (d *appDBs) post(x api.AppDatabase, what string, body any) api.AppDatabase {
	d.t.Helper()
	var out api.AppDatabase
	d.c.ok(http.MethodPost, url("admin", "app-databases", x.ID.String(), what), body, &out)
	return out
}

func (d *appDBs) patch(x api.AppDatabase, body api.AppDatabaseUpdate) api.AppDatabase {
	d.t.Helper()
	var out api.AppDatabase
	d.c.ok(http.MethodPatch, url("admin", "app-databases", x.ID.String()), body, &out)
	return out
}

func (d *appDBs) session(x api.AppDatabase) *pgx.Conn {
	d.t.Helper()
	return d.mustConnect(pgconn.Login{Role: x.Role}, x.Database)
}

func (d *appDBs) exists(database string) bool {
	d.t.Helper()
	var ok bool
	if err := d.admin.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, database).Scan(&ok); err != nil {
		d.t.Fatal(err)
	}
	return ok
}

func run(c *pgx.Conn, sql string) error {
	_, err := c.Exec(context.Background(), sql)
	return err
}

func TestAppDatabaseIsItsOwnersAlone(t *testing.T) {
	d := startAppDBs(t, nil)
	ctx := context.Background()

	d.c.send(http.MethodPost, url("admin", "app-databases"), api.AppDatabaseCreate{Name: "Not Ok"}).refused(http.StatusUnprocessableEntity, "")
	made := d.create(api.AppDatabaseCreate{Note: "the shop"})
	x, y := made.Database, d.create(api.AppDatabaseCreate{}).Database
	if x.State != "active" || x.ConnectionLimit != 10 || x.Database != "app_"+x.Name || !strings.Contains(made.ConnectionURL, "/"+x.Database) ||
		!d.passwordIs(x.Role, made.Password) {
		t.Fatalf("%+v %s", x, made.ConnectionURL)
	}
	var list api.AppDatabaseList
	r := d.c.ok(http.MethodGet, url("admin", "app-databases"), nil, &list)
	// Switching the logins off shuts out both databases.
	if list.Endpoint.Logins < 2 {
		t.Errorf("logins: %d", list.Endpoint.Logins)
	}
	if strings.Contains(string(r.body), made.Password) || !list.Available || list.Max != 5 || len(list.Extensions) == 0 {
		t.Errorf("the list: %s", r.body)
	}
	for _, e := range list.Extensions {
		if slices.Contains([]string{"dblink", "postgres_fdw", "pg_stat_statements", "file_fdw"}, e.Name) {
			t.Errorf("%s is offered", e.Name)
		}
	}

	c := d.session(x)
	trusted := list.Extensions[0].Name
	if slices.ContainsFunc(list.Extensions, func(e api.PostgresExtension) bool { return e.Name == "citext" }) {
		trusted = "citext"
	}
	for _, sql := range []string{
		`CREATE SCHEMA shop`,
		`CREATE TABLE shop.items (id serial PRIMARY KEY, name text)`,
		`CREATE TABLE public.plain (n int)`,
		`CREATE FUNCTION shop.one() RETURNS int LANGUAGE sql AS 'SELECT 1'`,
		`CREATE EXTENSION ` + sqlbuilder.Ident(trusted),
	} {
		if err := run(c, sql); err != nil {
			t.Errorf("%s: %v", sql, err)
		}
	}
	for _, sql := range []string{
		`CREATE ROLE pc04_nobody`, `CREATE DATABASE pc04_nothing`, `CREATE EXTENSION dblink`, `CREATE EXTENSION postgres_fdw`,
		`SELECT rolpassword FROM pg_authid`,
	} {
		if err := run(c, sql); err == nil {
			t.Errorf("%s: allowed", sql)
		}
	}
	for _, other := range []string{d.pool.Config().ConnConfig.Database, y.Database} {
		if _, err := d.connect(pgconn.Login{Role: x.Role}, other); err == nil {
			t.Errorf("connected to %s", other)
		}
	}
	var timeout string
	if err := c.QueryRow(ctx, `SELECT reset_val || unit FROM pg_settings WHERE name = 'lock_timeout'`).Scan(&timeout); err != nil || timeout != "60000ms" {
		t.Errorf("lock_timeout %q, %v", timeout, err)
	}
	if got := d.findings(x.Role); len(got) != 0 {
		t.Errorf("findings %v", got)
	}

	// The note and the connection limit.
	note, limit := "the new shop", 2
	got := d.patch(x, api.AppDatabaseUpdate{Note: &note})
	if got.Note != note {
		t.Errorf("note %q", got.Note)
	}
	d.patch(x, api.AppDatabaseUpdate{ConnectionLimit: &limit})
	d.mustWork(x.ID)
	var n int
	if err := d.admin.QueryRow(ctx, `SELECT rolconnlimit FROM pg_roles WHERE rolname = $1`, x.Role).Scan(&n); err != nil || n != 2 {
		t.Errorf("connection limit %d, %v", n, err)
	}
	for _, action := range []audit.Action{audit.AppDatabaseCreate, audit.AppDatabaseRotate, audit.AppDatabaseUpdate, audit.AppDatabaseLimitChange} {
		if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.audit_events WHERE action = $1 AND actor_id = $2`, string(action), d.user.ID).Scan(&n); err != nil || n == 0 {
			t.Errorf("no %s event: %v", action, err)
		}
	}

	// A name is taken once; there are not more than the setting allows.
	d.c.send(http.MethodPost, url("admin", "app-databases"), api.AppDatabaseCreate{Name: x.Name}).refused(http.StatusConflict, "name")
	d.set(pgconn.KeyAppMax, int64(2))
	d.c.send(http.MethodPost, url("admin", "app-databases"), api.AppDatabaseCreate{Name: "third"}).refused(http.StatusConflict, "may have 2")

	// Making, a new password, switching off and dropping need a recent sign-in.
	d.exec(d.pool, `UPDATE deskdb.sessions SET authenticated_at = now() - interval '1 hour'`)
	for what, body := range map[string]any{"rotate": nil, "disable": nil, "drop": api.AppDatabaseDrop{ConfirmDatabase: x.Database}} {
		d.c.send(http.MethodPost, url("admin", "app-databases", x.ID.String(), what), body).refused(http.StatusForbidden, "Confirm")
	}
	d.c.send(http.MethodPost, url("admin", "app-databases"), api.AppDatabaseCreate{Name: "later"}).refused(http.StatusForbidden, "Confirm")
}

func TestAppDatabaseSizeAndDisk(t *testing.T) {
	d := startAppDBs(t, nil)
	ctx := context.Background()
	x := d.create(api.AppDatabaseCreate{}).Database
	c := d.session(x)
	if err := run(c, `CREATE TABLE t (n int)`); err != nil {
		t.Fatal(err)
	}
	writes := func(want bool, reason string) {
		t.Helper()
		err := run(d.session(x), `INSERT INTO t VALUES (1)`)
		if (err == nil) != want || (!want && !strings.Contains(err.Error(), "read-only")) {
			t.Errorf("writing: %v, want writable %v", err, want)
		}
		if got := d.one(x.ID); got.ReadOnly != reason || got.SizeBytes < 1<<20 {
			t.Errorf("read only %q, size %d, want %q", got.ReadOnly, got.SizeBytes, reason)
		}
	}
	alerted := func() bool {
		o, err := d.server.Alerts.List(ctx, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range o.Open {
			if a.Key == pgconn.KeyAppSize {
				return true
			}
		}
		return false
	}
	d.maintain()
	writes(true, "")

	limit := int64(1 << 20) // an empty database is larger
	d.patch(x, api.AppDatabaseUpdate{SizeLimitBytes: &limit})
	d.maintain()
	if err := c.Ping(ctx); err == nil {
		t.Error("a session that may still write goes on")
	}
	writes(false, "size")
	if !alerted() {
		t.Error("no alert")
	}
	d.maintain() // again changes nothing
	writes(false, "size")

	limit = 1 << 30
	d.patch(x, api.AppDatabaseUpdate{SizeLimitBytes: &limit})
	d.maintain()
	writes(true, "")
	if alerted() {
		t.Error("the alert stays")
	}

	// The disk guard, as the server reports it.
	d.server.AppDatabases.NoteDisk(ctx, true)
	d.maintain()
	writes(false, "disk")
	d.server.AppDatabases.NoteDisk(ctx, false)
	d.maintain()
	writes(true, "")

	// A database its owner made read-only stays so.
	if err := run(d.session(x), `ALTER DATABASE `+sqlbuilder.Ident(x.Database)+` SET default_transaction_read_only = on`); err != nil {
		t.Fatal(err)
	}
	d.maintain()
	writes(false, "")
}

func TestAppDatabaseDeletion(t *testing.T) {
	d := startAppDBs(t, nil)
	ctx := context.Background()
	b := &fakeAppBackups{}
	d.manager.AppDatabases.SetBackups(b)
	made := d.create(api.AppDatabaseCreate{})
	x := made.Database
	if err := run(d.session(x), `CREATE TABLE kept (n int); INSERT INTO kept VALUES (7)`); err != nil {
		t.Fatal(err)
	}
	c := d.session(x)

	// Switched off and kept.
	off := d.post(x, "disable", nil)
	d.mustWork(x.ID)
	if off.State != "to_be_deleted" || off.DeleteAfter == nil {
		t.Fatalf("%+v", off)
	}
	d.closed(x.Role)
	if err := c.Ping(ctx); err == nil {
		t.Error("a session goes on")
	}
	d.maintain()
	d.c.send(http.MethodPost, url("admin", "app-databases", x.ID.String(), "rotate"), nil).refused(http.StatusConflict, "Restore")

	// Brought back, with the same password and data.
	d.post(x, "restore", nil)
	d.mustWork(x.ID)
	if got := d.one(x.ID); got.State != "active" || got.DeleteAfter != nil || !d.passwordIs(x.Role, made.Password) {
		t.Fatalf("%+v", got)
	}
	var n int
	if err := d.session(x).QueryRow(ctx, `SELECT n FROM kept`).Scan(&n); err != nil || n != 7 {
		t.Fatalf("%d, %v", n, err)
	}

	// Due: a final backup, then the drop. A failed backup keeps the database.
	d.post(x, "disable", nil)
	d.mustWork(x.ID)
	d.exec(d.pool, `UPDATE deskdb.app_databases SET disabled_at = now() - interval '6 days'`)
	d.maintain()
	if got := d.one(x.ID); got.State != "to_be_deleted" {
		t.Fatalf("dropped early: %s", got.State)
	}
	d.exec(d.pool, `UPDATE deskdb.app_databases SET disabled_at = now() - interval '8 days'`)
	d.maintain()
	if got := d.one(x.ID); got.State != "dropping" {
		t.Fatalf("state %s", got.State)
	}
	d.c.send(http.MethodPost, url("admin", "app-databases", x.ID.String(), "restore"), nil).wantStatus(http.StatusNotFound)
	b.broken = errors.New("no room for the backup")
	if err := d.work(x.ID); err == nil || !d.exists(x.Database) {
		t.Fatalf("dropped without a backup: %v", err)
	}
	if got := d.one(x.ID); got.State != "dropping" || !strings.Contains(got.Error, "no room") {
		t.Errorf("%+v", got)
	}
	b.broken = nil
	d.mustWork(x.ID)
	if d.exists(x.Database) || d.roleExists(x.Role) || !slices.Equal(b.done, []string{x.Database}) {
		t.Fatalf("left: database %v, role %v, backups %v", d.exists(x.Database), d.roleExists(x.Role), b.done)
	}
	var list api.AppDatabaseList
	d.c.ok(http.MethodGet, url("admin", "app-databases"), nil, &list)
	if len(list.Databases) != 0 {
		t.Errorf("still listed: %+v", list.Databases)
	}

	// At once, with the name typed.
	y := d.create(api.AppDatabaseCreate{}).Database
	d.c.send(http.MethodPost, url("admin", "app-databases", y.ID.String(), "drop"), api.AppDatabaseDrop{ConfirmDatabase: y.Name}).
		refused(http.StatusUnprocessableEntity, y.Database)
	d.post(y, "drop", api.AppDatabaseDrop{ConfirmDatabase: y.Database})
	d.mustWork(y.ID)
	if d.exists(y.Database) || d.roleExists(y.Role) || len(b.done) != 2 {
		t.Fatalf("left behind, backups %v", b.done)
	}

	// A drop whose last backup fails can give it up, and that is recorded.
	z := d.create(api.AppDatabaseCreate{}).Database
	b.broken = errors.New("no room for the backup")
	d.post(z, "drop", api.AppDatabaseDrop{ConfirmDatabase: z.Database})
	if err := d.work(z.ID); err == nil || !d.exists(z.Database) {
		t.Fatalf("dropped without a backup: %v", err)
	}
	d.post(z, "drop", api.AppDatabaseDrop{ConfirmDatabase: z.Database, SkipBackup: true})
	d.mustWork(z.ID)
	if d.exists(z.Database) || len(b.done) != 2 {
		t.Fatalf("left behind, backups %v", b.done)
	}
	if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.audit_events
		WHERE action = $1 AND object_id = $2 AND details->>'finalBackup' = 'false'`,
		string(audit.AppDatabaseDrop), z.ID.String()).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d events for the given up backup, %v", n, err)
	}
	for _, action := range []audit.Action{audit.AppDatabaseDisable, audit.AppDatabaseRestore, audit.AppDatabaseDrop} {
		if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.audit_events WHERE action = $1`, string(action)).Scan(&n); err != nil || n == 0 {
			t.Errorf("no %s event: %v", action, err)
		}
	}
}

// What a stop in the middle of a create or a drop leaves is finished, and a
// database that the login does not own is left alone.
func TestAppDatabaseJobsAreRepeatable(t *testing.T) {
	d := startAppDBs(t, nil)
	ctx := context.Background()
	p := d.manager.AppDatabases
	x := d.create(api.AppDatabaseCreate{}).Database
	var login uuid.UUID
	if err := d.pool.QueryRow(ctx, `SELECT login_id FROM deskdb.app_databases`).Scan(&login); err != nil {
		t.Fatal(err)
	}
	l := d.get(login)
	// Stopped after CREATE DATABASE: still open, without timeouts.
	d.exec(d.admin, `GRANT CONNECT ON DATABASE `+sqlbuilder.Ident(x.Database)+` TO PUBLIC`)
	d.exec(d.admin, `ALTER DATABASE `+sqlbuilder.Ident(x.Database)+` RESET ALL`)
	for range 2 {
		if err := p.Provision(ctx, d.owner, l); err != nil {
			t.Fatal(err)
		}
	}
	var open bool
	var settings int
	if err := d.admin.QueryRow(ctx, `SELECT has_database_privilege('public', oid, 'CONNECT'),
		(SELECT cardinality(setconfig) FROM pg_db_role_setting WHERE setdatabase = d.oid AND setrole = 0)
		FROM pg_database d WHERE datname = $1`, x.Database).Scan(&open, &settings); err != nil || open || settings != 3 {
		t.Errorf("open %v, %d settings, %v", open, settings, err)
	}
	other := l
	other.Role = "deskdb_a_aaaaaaaaaaaa"
	if err := p.Deprovision(ctx, d.owner, other); err != nil || !d.exists(x.Database) {
		t.Fatalf("another login's database: %v", err)
	}
	if err := p.Provision(ctx, d.owner, other); err == nil {
		t.Error("another login's database was taken over")
	}
	// Stopped after DROP DATABASE.
	for range 2 {
		if err := p.Deprovision(ctx, d.owner, l); err != nil || d.exists(x.Database) {
			t.Fatalf("drop: %v", err)
		}
	}
}

func TestAppDatabaseRulesOfPgHBA(t *testing.T) {
	file := t.TempDir() + "/pgconn.conf"
	d := startAppDBs(t, func(cfg *kernel.Config) { cfg.PGHBAFile, cfg.PostgresPort = file, 6543 })
	var role string
	if err := d.owner.QueryRow(context.Background(), `SELECT current_user`).Scan(&role); err != nil {
		t.Fatal(err)
	}
	d.exec(d.admin, `GRANT EXECUTE ON FUNCTION pg_catalog.pg_reload_conf() TO `+sqlbuilder.Ident(role))
	read := func() string {
		t.Helper()
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	d.maintain()
	if !strings.Contains(read(), "/^deskdb_c_") || strings.Contains(read(), "deskdb_a_") {
		t.Fatalf("at start:\n%s", read())
	}
	made := d.create(api.AppDatabaseCreate{})
	x := made.Database
	line := "hostssl " + x.Database + " " + x.Role + " all scram-sha-256"
	if !strings.Contains(read(), line) {
		t.Fatalf("after create:\n%s", read())
	}
	// DESKDB_POSTGRES_PORT is the port of connection strings.
	if !strings.Contains(made.ConnectionURL, ":6543/") {
		t.Errorf("url %s", made.ConnectionURL)
	}
	if err := d.server.Settings.Update(context.Background(), d.user.ID, map[string]any{pgconn.KeyPublicPort: 5432}); err == nil {
		t.Error("the port can be changed")
	}
	// A lost file comes back with the next check.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	d.maintain()
	if !strings.Contains(read(), line) {
		t.Fatalf("after the file was lost:\n%s", read())
	}
	d.post(x, "drop", api.AppDatabaseDrop{ConfirmDatabase: x.Database})
	d.mustWork(x.ID)
	if strings.Contains(read(), x.Database) {
		t.Fatalf("after drop:\n%s", read())
	}
}
