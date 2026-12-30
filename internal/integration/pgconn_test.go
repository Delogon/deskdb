package integration

// PC01: PostgreSQL logins (internal/pgconn). The tests run the maintenance
// side as a role of their own that has the rights of deskdb_owner and
// CREATEROLE (testutil.RoleManagerPool), because the roles of the test server
// are shared.

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/app"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/pgconn"
	"github.com/Delogon/deskdb/internal/secrets/secretstest"
	"github.com/Delogon/deskdb/internal/sqlaccess"
	"github.com/Delogon/deskdb/internal/testutil"
)

func init() {
	auditedElsewhere[audit.PgLoginDisable] = "TestAnExtraRightClosesTheLogin"
	auditedElsewhere[audit.PgLoginRecreate] = "TestLoginsAndBackups"
}

// viewProvisioner is a small read provisioner: a schema with one view. It
// notes what it saw, to prove the order of the steps.
type viewProvisioner struct {
	t     testing.TB
	mu    sync.Mutex
	steps []string
	fail  error
	// during runs inside Provision.
	during func(l pgconn.Login)
}

func (p *viewProvisioner) note(ctx context.Context, owner *pgxpool.Pool, step string, l pgconn.Login) {
	var can *bool
	if err := owner.QueryRow(ctx, `SELECT (SELECT rolcanlogin FROM pg_roles WHERE rolname = $1)`, l.Role).Scan(&can); err != nil {
		p.t.Error(err)
	}
	login := "no role"
	if can != nil {
		login = map[bool]string{true: "open", false: "closed"}[*can]
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.steps = append(p.steps, step+" "+login)
}

func (p *viewProvisioner) Provision(ctx context.Context, owner *pgxpool.Pool, l pgconn.Login) error {
	p.note(ctx, owner, "provision", l)
	if p.during != nil {
		p.during(l)
	}
	if p.fail != nil {
		return p.fail
	}
	schema, role := sqlbuilder.Ident(l.Schema()), sqlbuilder.Ident(l.Role)
	return pgx.BeginFunc(ctx, owner, func(tx pgx.Tx) error {
		return db.ExecAsBases(ctx, tx,
			"CREATE SCHEMA IF NOT EXISTS "+schema,
			"CREATE OR REPLACE VIEW "+schema+".numbers AS SELECT 42 AS n",
			"GRANT USAGE ON SCHEMA "+schema+" TO "+role,
			"GRANT SELECT ON "+schema+".numbers TO "+role)
	})
}

func (p *viewProvisioner) Deprovision(ctx context.Context, owner *pgxpool.Pool, l pgconn.Login) error {
	p.note(ctx, owner, "deprovision", l)
	if p.fail != nil {
		return p.fail
	}
	_, err := owner.Exec(ctx, "DROP SCHEMA IF EXISTS "+sqlbuilder.Ident(l.Schema())+" CASCADE")
	return err
}

// logins is an instance with both processes, whose jobs the test runs itself.
type logins struct {
	t               *testing.T
	pool, owner     *pgxpool.Pool
	admin           *pgx.Conn // the superuser
	server, manager *app.App
	views           *viewProvisioner
	user            testutil.User
}

func startLogins(t *testing.T) *logins {
	t.Helper()
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	return startLoginsOn(t, pool, testutil.RoleManagerPool(t, pool))
}

func startLoginsOn(t *testing.T, pool, owner *pgxpool.Pool) *logins {
	t.Helper()
	ctx := context.Background()
	f := &logins{t: t, pool: pool, owner: owner, views: &viewProvisioner{t: t}}
	f.exec(owner, `DELETE FROM deskdb.pgconn_state`)
	f.exec(owner, `DELETE FROM deskdb.instance_settings`)
	f.exec(owner, `DELETE FROM deskdb.instance_alerts`)
	var err error
	if f.admin, err = pgx.Connect(ctx, testutil.DatabaseURL(t)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.admin.Close(ctx) })
	build := func(p *pgxpool.Pool, process app.Process) *app.App {
		a, err := app.New(app.Options{Cfg: testutil.Config(t, pool), Log: testutil.Logger(t), Pool: p, Secrets: secretstest.Keyring(t, 7), Process: process})
		if err != nil {
			t.Fatalf("build the application: %v", err)
		}
		a.PgConn.ReplaceProvisioner(pgconn.KindRead, f.views)
		t.Cleanup(a.Close)
		return a
	}
	f.server, f.manager = build(pool, app.ProcessServe), build(owner, app.ProcessMaintain)
	f.user = testutil.NewUser(t, pool, "ada@example.org", "Ada")
	f.set(pgconn.KeyEnabled, true)
	f.check()
	return f
}

func (f *logins) set(key string, v any) {
	f.t.Helper()
	if err := f.server.Settings.Update(context.Background(), f.user.ID, map[string]any{key: v}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *logins) exec(p interface {
	db.Execer
}, sql string, args ...any) {
	f.t.Helper()
	if _, err := p.Exec(context.Background(), sql, args...); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
}

func (f *logins) check() pgconn.Report {
	f.t.Helper()
	rep, err := f.manager.PgConn.Manager.Check(context.Background())
	if err != nil {
		f.t.Fatalf("check: %v", err)
	}
	return rep
}

// findings are the check's findings about one role. Other tests of the same
// server may leave roles, which are not this test's business.
func (f *logins) findings(role string) []string {
	f.t.Helper()
	var out []string
	for _, x := range f.check().Findings {
		if x.Role == role {
			out = append(out, x.Check)
		}
	}
	return out
}

func (f *logins) tx(fn func(tx pgx.Tx) error) error {
	return pgx.BeginFunc(context.Background(), f.pool, fn)
}

func (f *logins) apply(id uuid.UUID) {
	f.t.Helper()
	if err := f.manager.PgConn.Manager.Apply(context.Background(), id); err != nil {
		f.t.Fatalf("apply: %v", err)
	}
}

func (f *logins) newRead() (l pgconn.Login, password string) {
	f.t.Helper()
	return f.create(pgconn.NewLogin{Kind: pgconn.KindRead, OwnerUserID: &f.user.ID})
}

func (f *logins) newApp() (l pgconn.Login, password string) {
	f.t.Helper()
	name, err := pgconn.DatabaseName("t" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20])
	if err != nil {
		f.t.Fatal(err)
	}
	return f.create(pgconn.NewLogin{Kind: pgconn.KindApp, Database: name})
}

func (f *logins) create(n pgconn.NewLogin) (l pgconn.Login, password string) {
	f.t.Helper()
	err := f.tx(func(tx pgx.Tx) (err error) {
		l, password, err = f.server.PgConn.Logins.Create(context.Background(), tx, n)
		return err
	})
	if err != nil {
		f.t.Fatalf("create: %v", err)
	}
	keepPassword(l.Role, password)
	f.apply(l.ID)
	return f.want(l.ID, pgconn.StateActive, ""), password
}

func (f *logins) get(id uuid.UUID) pgconn.Login {
	f.t.Helper()
	l, err := f.server.PgConn.Logins.Get(context.Background(), f.pool, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return l
}

func (f *logins) want(id uuid.UUID, state pgconn.State, reason string) pgconn.Login {
	f.t.Helper()
	l := f.get(id)
	if l.State != state || l.DisabledReason != reason {
		f.t.Fatalf("the login is %s (%s, %s), want %s (%s)", l.State, l.DisabledReason, l.LastError, state, reason)
	}
	return l
}

// loginPasswords are the passwords of the logins the tests made, by role. Roles
// are never made twice with one name. A test server may trust local
// connections; one that asks for a password (as in CI) also proves that.
var loginPasswords sync.Map

func keepPassword(role, password string) { loginPasswords.Store(role, password) }

// signInAs changes a connection's settings to those of a login.
func signInAs(cfg *pgx.ConnConfig, role string) {
	password, _ := loginPasswords.Load(role)
	cfg.User = role
	cfg.Password, _ = password.(string)
	delete(cfg.RuntimeParams, "options")
}

// connect opens a session as the login.
func (f *logins) connect(l pgconn.Login, database string) (*pgx.Conn, error) {
	cfg := f.pool.Config().ConnConfig.Copy()
	signInAs(cfg, l.Role)
	if database != "" {
		cfg.Database = database
	}
	c, err := pgx.ConnectConfig(context.Background(), cfg)
	if err == nil {
		f.t.Cleanup(func() { _ = c.Close(context.Background()) })
	}
	return c, err
}

func (f *logins) mustConnect(l pgconn.Login, database string) *pgx.Conn {
	f.t.Helper()
	c, err := f.connect(l, database)
	if err != nil {
		f.t.Fatalf("connect as %s: %v", l.Role, err)
	}
	return c
}

// closed fails unless the role exists, cannot log in and has no session.
func (f *logins) closed(role string) {
	f.t.Helper()
	var can bool
	var sessions int
	if err := f.admin.QueryRow(context.Background(), `
		SELECT rolcanlogin, (SELECT count(*) FROM pg_stat_activity WHERE usename = $1) FROM pg_roles WHERE rolname = $1`, role).
		Scan(&can, &sessions); err != nil {
		f.t.Fatal(err)
	}
	if can || sessions != 0 {
		f.t.Fatalf("%s: login %v, %d sessions", role, can, sessions)
	}
}

func (f *logins) roleExists(role string) bool {
	f.t.Helper()
	var ok bool
	if err := f.admin.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, role).Scan(&ok); err != nil {
		f.t.Fatal(err)
	}
	return ok
}

// passwordIs compares a password with the verifier PostgreSQL stores.
func (f *logins) passwordIs(role, password string) bool {
	f.t.Helper()
	var stored *string
	if err := f.admin.QueryRow(context.Background(), `SELECT rolpassword FROM pg_authid WHERE rolname = $1`, role).Scan(&stored); err != nil {
		f.t.Fatal(err)
	}
	if stored == nil {
		return false
	}
	head, keys, _ := strings.Cut(strings.TrimPrefix(*stored, "SCRAM-SHA-256$"), "$")
	iter, saltText, _ := strings.Cut(head, ":")
	n, err := strconv.Atoi(iter)
	if err != nil {
		f.t.Fatalf("not a SCRAM verifier: %q", *stored)
	}
	salt, _ := base64.StdEncoding.DecodeString(saltText)
	salted, err := pbkdf2.Key(sha256.New, password, salt, n, 32)
	if err != nil {
		f.t.Fatal(err)
	}
	h := hmac.New(sha256.New, salted)
	h.Write([]byte("Server Key"))
	_, server, _ := strings.Cut(keys, ":")
	return server == base64.StdEncoding.EncodeToString(h.Sum(nil))
}

func (f *logins) alertOpen() (alerts.Alert, bool) {
	f.t.Helper()
	o, err := f.server.Alerts.List(context.Background(), 0)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, a := range o.Open {
		if a.Key == pgconn.KeyLogins {
			return a, true
		}
	}
	return alerts.Alert{}, false
}

func TestAReadLoginIsMadeAsDesigned(t *testing.T) {
	f := startLogins(t)
	l, password := f.newRead()
	ctx := context.Background()

	var flags string
	var limit int
	var config []string
	if err := f.admin.QueryRow(ctx, `
		SELECT concat_ws(' ', rolcanlogin, rolsuper, rolcreatedb, rolcreaterole, rolinherit, rolreplication, rolbypassrls), rolconnlimit, rolconfig
		FROM pg_roles WHERE rolname = $1`, l.Role).Scan(&flags, &limit, &config); err != nil {
		t.Fatal(err)
	}
	slices.Sort(config)
	if flags != "t f f f f f f" || limit != 3 || strings.Join(config, ";") != "default_transaction_read_only=on;"+
		"idle_in_transaction_session_timeout=30s;search_path="+l.Schema()+", pg_catalog;statement_timeout=15s;temp_file_limit=64MB;work_mem=4MB" {
		t.Fatalf("the role has %s, limit %d, %v", flags, limit, config)
	}
	if !f.passwordIs(l.Role, password) || f.passwordIs(l.Role, password+"x") {
		t.Fatal("PostgreSQL does not hold the verifier of the password")
	}
	c := f.mustConnect(l, "")
	var n int
	if err := c.QueryRow(ctx, `SELECT n FROM numbers`).Scan(&n); err != nil || n != 42 {
		t.Fatalf("the view: %d %v", n, err)
	}
	for _, sql := range []string{
		`SELECT * FROM deskdb.users`, `CREATE TABLE x (a int)`, `CREATE TEMP TABLE x (a int)`, `CREATE ROLE x`, `SET ROLE deskdb_app`,
		`ALTER ROLE ` + l.Role + ` CONNECTION LIMIT 50`, `SET temp_file_limit = -1`,
	} {
		if _, err := c.Exec(ctx, `SET default_transaction_read_only = off`); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Exec(ctx, sql); err == nil {
			t.Errorf("%s was allowed", sql)
		}
	}
	if got := f.findings(l.Role); len(got) != 0 {
		t.Fatalf("a login as designed has findings: %v", got)
	}
	if f.get(l.ID).LastSeenAt == nil {
		t.Error("the open session was not noted")
	}

	// The manager administers the role but does not act as it.
	if _, err := f.owner.Exec(ctx, `SET ROLE `+l.Role); err == nil {
		t.Error("the owner role may act as a login")
	}
	u, err := f.server.PgConn.Logins.ConnectionURL(ctx, l, password)
	if err != nil || !strings.Contains(u, l.Role+":"+password+"@localhost:5432/") || !strings.HasSuffix(u, "?sslmode=verify-full") {
		t.Errorf("connection string %q %v", u, err)
	}
}

func TestAnAppLoginOwnsItsDatabaseAndNothingElse(t *testing.T) {
	f := startLogins(t)
	l, _ := f.newApp()
	other, _ := f.newApp()
	read, _ := f.newRead()
	ctx := context.Background()
	c := f.mustConnect(l, l.Database)
	if _, err := c.Exec(ctx, `CREATE SCHEMA s; CREATE TABLE s.t (a int); INSERT INTO s.t VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{`CREATE ROLE x`, `CREATE DATABASE x`, `COPY s.t TO PROGRAM 'true'`} {
		if _, err := c.Exec(ctx, sql); err == nil {
			t.Errorf("%s was allowed", sql)
		}
	}
	for _, d := range []string{"", other.Database} {
		if _, err := f.connect(l, d); err == nil || !strings.Contains(err.Error(), "permission denied for database") {
			t.Errorf("the app login reached the database %q: %v", d, err)
		}
	}
	if _, err := f.connect(read, l.Database); err == nil {
		t.Error("a read login reached an app database")
	}
	for _, x := range []pgconn.Login{l, other, read} {
		if got := f.findings(x.Role); len(got) != 0 {
			t.Errorf("%s has findings: %v", x.Role, got)
		}
	}

	if err := f.tx(func(tx pgx.Tx) error { return f.server.PgConn.Logins.Drop(ctx, tx, l.ID) }); err != nil {
		t.Fatal(err)
	}
	f.apply(l.ID)
	var left int
	if err := f.admin.QueryRow(ctx, `SELECT count(*) FROM pg_database WHERE datname = $1`, l.Database).Scan(&left); err != nil || left != 0 || f.roleExists(l.Role) {
		t.Fatalf("after the drop: %d databases, role %v, %v", left, f.roleExists(l.Role), err)
	}
}

// The hooks run at the promised moments, are repeated after a failure, and a
// login whose hook fails never opens.
func TestTheProvisionerHooks(t *testing.T) {
	f := startLogins(t)
	ctx := context.Background()
	svc := f.server.PgConn.Logins
	var l pgconn.Login
	var password string
	if err := f.tx(func(tx pgx.Tx) (err error) {
		l, password, err = svc.Create(ctx, tx, pgconn.NewLogin{Kind: pgconn.KindRead, OwnerUserID: &f.user.ID})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	keepPassword(l.Role, password)
	f.views.fail = errors.New("no views today")
	for range 2 {
		if err := f.manager.PgConn.Manager.Apply(ctx, l.ID); err == nil || !strings.Contains(err.Error(), "no views today") {
			t.Fatalf("apply: %v", err)
		}
	}
	f.closed(l.Role)
	f.views.fail = nil
	f.apply(l.ID)
	f.apply(l.ID) // a repeat changes nothing
	if err := f.tx(func(tx pgx.Tx) error { return svc.Refresh(ctx, tx, l.ID) }); err != nil {
		t.Fatal(err)
	}
	f.apply(l.ID)
	if err := f.tx(func(tx pgx.Tx) error { return svc.Drop(ctx, tx, l.ID) }); err != nil {
		t.Fatal(err)
	}
	f.views.fail = errors.New("busy")
	if err := f.manager.PgConn.Manager.Apply(ctx, l.ID); err == nil {
		t.Fatal("a drop went on without its hook")
	}
	f.closed(l.Role)
	f.views.fail = nil
	f.apply(l.ID)
	f.apply(l.ID) // the row is gone
	want := []string{"provision closed", "provision closed", "provision closed", "provision open", "provision open", "deprovision closed", "deprovision closed"}
	if !slices.Equal(f.views.steps, want) {
		t.Errorf("the hooks saw %v, want %v", f.views.steps, want)
	}
	if f.roleExists(l.Role) {
		t.Error("the role is still there")
	}
	if _, err := svc.Get(ctx, f.pool, l.ID); !kernel.AsNotFound(err) {
		t.Errorf("the row is still there: %v", err)
	}
}

// Every right that somebody adds by hand is found and closes the login.
func TestAnExtraRightClosesTheLogin(t *testing.T) {
	f := startLogins(t)
	ctx := context.Background()
	f.exec(f.owner, `CREATE SCHEMA b_pc01probe; CREATE TABLE b_pc01probe.t (a int, b int)`)
	t.Cleanup(func() { f.exec(f.owner, `DROP SCHEMA IF EXISTS b_pc01probe CASCADE`) })
	here := sqlbuilder.Ident(f.pool.Config().ConnConfig.Database)
	other, _ := f.newRead()
	for _, c := range []struct{ name, sql, undo, want string }{
		{"a table", `GRANT SELECT ON b_pc01probe.t TO %R`, "", "grant"},
		{"a column", `GRANT SELECT (b) ON b_pc01probe.t TO %R`, "", "grant"},
		{"a schema", `GRANT USAGE ON SCHEMA deskdb TO %R`, "", "grant"},
		{"a function", `GRANT EXECUTE ON FUNCTION deskdb.sync_roles() TO %R`, "", "grant"},
		{"another login's schema", `GRANT USAGE ON SCHEMA ` + other.Schema() + ` TO %R`, "", "grant"},
		// Only a superuser can take this one back, so without that the drop waits.
		{"a parameter", `GRANT SET ON PARAMETER log_statement TO %R`, `REVOKE SET ON PARAMETER log_statement FROM %R`, "grant"},
		{"default privileges", `ALTER DEFAULT PRIVILEGES FOR ROLE deskdb_owner IN SCHEMA deskdb GRANT SELECT ON TABLES TO %R`,
			`ALTER DEFAULT PRIVILEGES FOR ROLE deskdb_owner IN SCHEMA deskdb REVOKE SELECT ON TABLES FROM %R`, "grant"},
		{"writing its view", `GRANT INSERT ON %S.numbers TO %R`, "", "privilege"},
		{"the grant option", `GRANT SELECT ON %S.numbers TO %R WITH GRANT OPTION`, "", "privilege"},
		{"creating in its schema", `GRANT CREATE ON SCHEMA %S TO %R`, "", "privilege"},
		{"temporary tables", `GRANT TEMPORARY ON DATABASE ` + here + ` TO %R`, "", "privilege"},
		{"a function in its schema", `CREATE FUNCTION %S.f() RETURNS int LANGUAGE sql AS 'SELECT 1'`, "", "function"},
		{"a table of its own", `ALTER TABLE b_pc01probe.t OWNER TO %R`, `ALTER TABLE b_pc01probe.t OWNER TO deskdb_owner`, "owns"},
		{"a group", `GRANT pg_read_all_data TO %R`, "", "member_of"},
		{"DeskDB's own role", `GRANT deskdb_bases TO %R`, "", "member_of"},
		{"somebody who may act as it", `GRANT %R TO deskdb_app`, "", "members"},
		{"CREATEDB", `ALTER ROLE %R CREATEDB`, "", "attributes"},
		{"CREATEROLE", `ALTER ROLE %R CREATEROLE`, "", "attributes"},
		{"INHERIT", `ALTER ROLE %R INHERIT`, "", "attributes"},
		{"BYPASSRLS", `ALTER ROLE %R BYPASSRLS`, "", "attributes"},
		{"REPLICATION", `ALTER ROLE %R REPLICATION`, "", "attributes"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := *f
			f.t = t
			l, _ := f.newRead()
			f.mustConnect(l, "")
			fill := strings.NewReplacer("%R", l.Role, "%S", l.Schema())
			f.exec(f.admin, fill.Replace(c.sql))
			if got := f.findings(l.Role); !slices.Equal(got, []string{c.want}) {
				t.Errorf("findings %v, want %s", got, c.want)
			}
			f.closed(l.Role)
			got := f.want(l.ID, pgconn.StateDisabled, pgconn.ReasonCheck)
			if got.LastError == "" {
				t.Error("the row does not say why")
			}
			a, open := f.alertOpen()
			if !open || !strings.Contains(fmt.Sprint(a.Args), l.Role) {
				t.Errorf("no alert names the role: %+v", a)
			}
			var n int
			if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.audit_events WHERE action = 'pg_login.disable' AND object_id = $1`, l.ID.String()).Scan(&n); err != nil || n != 1 {
				t.Errorf("%d audit events, %v", n, err)
			}
			// Switching it on again does not help while the right is there.
			if err := f.tx(func(tx pgx.Tx) error { return f.server.PgConn.Logins.Enable(ctx, tx, l.ID) }); err != nil {
				t.Fatal(err)
			}
			f.apply(l.ID)
			f.want(l.ID, pgconn.StateDisabled, pgconn.ReasonCheck)
			f.closed(l.Role)
			if c.undo != "" {
				f.exec(f.admin, fill.Replace(c.undo))
			}
			if err := f.tx(func(tx pgx.Tx) error { return f.server.PgConn.Logins.Drop(ctx, tx, l.ID) }); err != nil {
				t.Fatal(err)
			}
			f.apply(l.ID)
			if f.roleExists(l.Role) {
				t.Error("the login could not be dropped")
			}
		})
	}
	if got := f.findings(other.Role); len(got) != 0 {
		t.Errorf("the other login was blamed: %v", got)
	}
	f.want(other.ID, pgconn.StateActive, "")
}

func TestTheAlertGoesWhenTheRightIsTakenBack(t *testing.T) {
	f := startLogins(t)
	l, password := f.newRead()
	f.exec(f.admin, `GRANT SELECT ON deskdb.users TO `+l.Role)
	f.check()
	f.want(l.ID, pgconn.StateDisabled, pgconn.ReasonCheck)
	f.exec(f.admin, `REVOKE SELECT ON deskdb.users FROM `+l.Role)
	if got := f.findings(l.Role); len(got) != 0 {
		t.Fatalf("findings %v", got)
	}
	// Taking the right back does not switch the login on by itself.
	f.closed(l.Role)
	ctx := context.Background()
	if err := f.tx(func(tx pgx.Tx) error { return f.server.PgConn.Logins.Enable(ctx, tx, l.ID) }); err != nil {
		t.Fatal(err)
	}
	f.apply(l.ID)
	f.want(l.ID, pgconn.StateActive, "")
	if !f.passwordIs(l.Role, password) {
		t.Error("the password changed")
	}
	f.mustConnect(l, "")
}

// What a login can do to itself: its settings go back to the design, and an
// object it made (a large object needs no right) closes it.
func TestWhatALoginDoesToItself(t *testing.T) {
	f := startLogins(t)
	ctx := context.Background()
	l, _ := f.newRead()
	c := f.mustConnect(l, "")
	for _, sql := range []string{
		`SET default_transaction_read_only = off`, `ALTER ROLE ` + l.Role + ` SET default_transaction_read_only = off`,
		`ALTER ROLE ` + l.Role + ` SET statement_timeout = 0`, `ALTER ROLE ` + l.Role + ` SET work_mem = '1GB'`, `ALTER ROLE ` + l.Role + ` SET enable_seqscan = off`,
		`ALTER ROLE ` + l.Role + ` IN DATABASE ` + sqlbuilder.Ident(f.pool.Config().ConnConfig.Database) + ` SET statement_timeout = 0`,
	} {
		if _, err := c.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	if got := f.findings(l.Role); len(got) != 0 {
		t.Fatalf("findings %v", got)
	}
	var settings string
	if err := f.admin.QueryRow(ctx, `SELECT string_agg(k, ' ' ORDER BY k) FROM pg_db_role_setting s, unnest(setconfig) k WHERE setrole = to_regrole($1)`, l.Role).Scan(&settings); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(settings, "statement_timeout=15s") || !strings.Contains(settings, "read_only=on") || strings.Contains(settings, "enable_seqscan") ||
		strings.Count(settings, "statement_timeout") != 1 {
		t.Errorf("settings %s", settings)
	}
	// As on a server where no superuser closed the large objects (db.EnsureRoles).
	f.exec(f.admin, `GRANT EXECUTE ON FUNCTION lo_from_bytea(oid, bytea) TO PUBLIC`)
	t.Cleanup(func() { f.exec(f.admin, `REVOKE EXECUTE ON FUNCTION lo_from_bytea(oid, bytea) FROM PUBLIC`) })
	if _, err := c.Exec(ctx, `SELECT lo_from_bytea(0, 'x')`); err != nil {
		t.Fatal(err)
	}
	if got := f.findings(l.Role); !slices.Equal(got, []string{"owns"}) {
		t.Fatalf("findings %v", got)
	}
	f.closed(l.Role)
}

// PUBLIC is every role, so an open schema concerns every read login.
func TestARightOfPublicClosesReadLogins(t *testing.T) {
	f := startLogins(t)
	l, _ := f.newRead()
	a, _ := f.newApp()
	f.exec(f.owner, `CREATE SCHEMA pc01open; GRANT USAGE ON SCHEMA pc01open TO PUBLIC`)
	t.Cleanup(func() { f.exec(f.owner, `DROP SCHEMA pc01open`) })
	if got := f.findings(l.Role); !slices.Equal(got, []string{"public"}) {
		t.Fatalf("findings %v", got)
	}
	f.closed(l.Role)
	f.want(a.ID, pgconn.StateActive, "")
	// PUBLIC on the database itself is simply closed again.
	f.exec(f.admin, `GRANT CONNECT, TEMPORARY ON DATABASE `+sqlbuilder.Ident(f.pool.Config().ConnConfig.Database)+` TO PUBLIC`)
	if got := f.findings(a.Role); len(got) != 0 {
		t.Fatalf("findings %v", got)
	}
	if _, err := f.connect(a, ""); err == nil {
		t.Error("the app login may connect to DeskDB's database")
	}
}

// The owner of an app database may grant things in it to any role name it
// sees. That must not switch off the login named, only the one that opened
// its database.
func TestAnAppCannotGetAnotherLoginDisabled(t *testing.T) {
	f := startLogins(t)
	ctx := context.Background()
	attacker, _ := f.newApp()
	victim, _ := f.newApp()
	reader, _ := f.newRead()
	c := f.mustConnect(attacker, attacker.Database)
	for _, r := range []string{victim.Role, reader.Role} {
		if _, err := c.Exec(ctx, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS public.bait (a int); GRANT ALL ON public.bait TO %s;
			ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO %s; GRANT CONNECT ON DATABASE %s TO %s`, r, r, attacker.Database, r)); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.findings(attacker.Role); !slices.Equal(got, []string{"shared"}) {
		t.Errorf("the attacker's findings: %v", got)
	}
	f.closed(attacker.Role)
	f.want(victim.ID, pgconn.StateActive, "")
	f.want(reader.ID, pgconn.StateActive, "")

	// Nor may it keep the others from being removed, also when it closes its
	// database or has another login of its own pass the grant on.
	f.exec(f.owner, `UPDATE deskdb.pg_logins SET state = 'pending', disabled_at = NULL, disabled_reason = '' WHERE id = $1`, attacker.ID)
	f.exec(f.owner, `ALTER ROLE `+attacker.Role+` LOGIN`)
	friend, _ := f.newApp()
	c = f.mustConnect(attacker, attacker.Database)
	for _, sql := range []string{
		`GRANT CONNECT ON DATABASE ` + attacker.Database + ` TO ` + friend.Role,
		`CREATE TABLE passed_on (a int)`,
		`GRANT SELECT ON passed_on TO ` + friend.Role + ` WITH GRANT OPTION`,
		`CREATE POLICY p ON bait TO ` + victim.Role + ` USING (true)`,
		`GRANT CREATE ON SCHEMA public TO ` + victim.Role,
	} {
		f.exec(c, sql)
	}
	f.exec(f.mustConnect(friend, attacker.Database), `GRANT SELECT ON passed_on TO `+victim.Role)
	f.exec(f.mustConnect(victim, attacker.Database), `CREATE TABLE left_there AS SELECT 1 AS n`)
	for _, sql := range []string{
		`ALTER DATABASE ` + attacker.Database + ` SET role = ` + attacker.Role,
		`ALTER DATABASE ` + attacker.Database + ` SET local_preload_libraries = 'no_such_library'`,
		`ALTER DATABASE ` + attacker.Database + ` CONNECTION LIMIT 0`,
	} {
		f.exec(c, sql)
	}
	for _, l := range []pgconn.Login{victim, reader} {
		if err := f.tx(func(tx pgx.Tx) error { return f.server.PgConn.Logins.Drop(ctx, tx, l.ID) }); err != nil {
			t.Fatal(err)
		}
		f.apply(l.ID)
		if f.roleExists(l.Role) {
			t.Errorf("%s is still there", l.Role)
		}
	}
	// What the victim made there belongs to the owner of the database now.
	var n int
	if err := c.QueryRow(ctx, `SELECT n FROM left_there`).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d %v", n, err)
	}
	f.want(friend.ID, pgconn.StateActive, "")
	var helpers int
	if err := f.admin.QueryRow(ctx, `SELECT count(*) FROM pg_auth_members m JOIN pg_roles u ON u.oid = m.member
		WHERE m.roleid = to_regrole($1) AND u.rolname ~ '^deskdb_t_'`, attacker.Role).Scan(&helpers); err != nil || helpers != 0 {
		t.Errorf("%d temporary logins are left, %v", helpers, err)
	}
}

// A process that stops between the new password and the end of the old
// sessions leaves them to the check, and to the next run of the job.
func TestSessionsOfAnOldPasswordEndAfterACrash(t *testing.T) {
	f := startLogins(t)
	ctx := context.Background()
	l, _ := f.newRead()
	finish := map[string]func(){
		"check": func() { f.check() },
		"job":   func() { f.apply(l.ID) },
	}
	for name, run := range finish {
		c := f.mustConnect(l, "")
		var second string
		if err := f.tx(func(tx pgx.Tx) (err error) { second, err = f.server.PgConn.Logins.Rotate(ctx, tx, l.ID); return err }); err != nil {
			t.Fatal(err)
		}
		keepPassword(l.Role, second)
		// Ending sessions needs a membership for a moment. The lock keeps the
		// job there until its time is over.
		tx, err := f.admin.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		f.exec(tx, `LOCK TABLE pg_auth_members IN SHARE MODE`)
		short, cancel := context.WithTimeout(ctx, 3*time.Second)
		err = f.manager.PgConn.Manager.Apply(short, l.ID)
		cancel()
		if rerr := tx.Rollback(ctx); rerr != nil {
			t.Fatal(rerr)
		}
		if err == nil || !f.passwordIs(l.Role, second) || c.Ping(ctx) != nil {
			t.Fatalf("%s: the job did not stop between the two: %v", name, err)
		}
		run()
		if c.Ping(ctx) == nil {
			t.Errorf("%s: a session with the old password goes on", name)
		}
		c = f.mustConnect(l, "")
		run()
		if err := c.Ping(ctx); err != nil {
			t.Errorf("%s: a session with the new password was ended: %v", name, err)
		}
	}
}

func TestARoleWithoutARowIsClosed(t *testing.T) {
	f := startLogins(t)
	ctx := context.Background()
	name := "deskdb_c_hand" + strings.ReplaceAll(uuid.NewString(), "-", "")[:6]
	// Made with the manager's rights: it can be closed.
	f.exec(f.owner, `CREATE ROLE `+name+` LOGIN PASSWORD 'by hand'`)
	keepPassword(name, "by hand")
	f.exec(f.owner, `GRANT CONNECT ON DATABASE `+sqlbuilder.Ident(f.pool.Config().ConnConfig.Database)+` TO `+name)
	f.mustConnect(pgconn.Login{Role: name}, "")
	if got := f.findings(name); !slices.Equal(got, []string{"orphan"}) {
		t.Fatalf("findings %v", got)
	}
	f.closed(name)
	// Made by a superuser: DeskDB may not touch it, and says so.
	strong := "deskdb_a_hand" + strings.ReplaceAll(uuid.NewString(), "-", "")[:6]
	f.exec(f.admin, `CREATE ROLE `+strong+` LOGIN SUPERUSER`)
	t.Cleanup(func() { f.exec(f.admin, `DROP ROLE `+strong) })
	if got := f.findings(strong); !slices.Equal(got, []string{"orphan"}) {
		t.Fatalf("findings %v", got)
	}
	if a, ok := f.alertOpen(); !ok || a.Severity != alerts.SeverityCritical || !strings.Contains(fmt.Sprint(a.Args["open"]), strong) {
		t.Errorf("alert %+v", a)
	}

	// The login of another DeskDB database on the same server is left alone.
	mate := "deskdb_c_mate" + strings.ReplaceAll(uuid.NewString(), "-", "")[:6]
	f.exec(f.owner, `CREATE ROLE `+mate+` LOGIN`)
	f.exec(f.owner, `COMMENT ON ROLE `+mate+` IS 'DeskDB login of database postgres'`)
	if got := f.findings(mate); len(got) != 0 {
		t.Fatalf("findings %v", got)
	}
	var can bool
	if err := f.admin.QueryRow(ctx, `SELECT rolcanlogin FROM pg_roles WHERE rolname = $1`, mate).Scan(&can); err != nil || !can {
		t.Fatalf("another instance's login was closed: %v", err)
	}
	f.exec(f.owner, `GRANT USAGE ON SCHEMA deskdb TO `+mate)
	if got := f.findings(mate); !slices.Equal(got, []string{"orphan"}) {
		t.Fatalf("findings %v", got)
	}
	f.closed(mate)
}

// recorder notes everything a pool sends to PostgreSQL.
type recorder struct {
	mu   sync.Mutex
	text strings.Builder
}

func (r *recorder) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Fprintf(&r.text, "%s %v\n", d.SQL, d.Args)
	return ctx
}
func (r *recorder) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (r *recorder) holds(s string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Contains(r.text.String(), s)
}

// The password is in nothing that either process sends to PostgreSQL, so in
// no server log, statement statistic, table, job, audit event or backup.
func TestAPasswordLeavesNoTrace(t *testing.T) {
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, testutil.DatabaseURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(ctx) }()
	here := sqlbuilder.Ident(pool.Config().ConnConfig.Database)
	if _, err := admin.Exec(ctx, `ALTER DATABASE `+here+` SET log_statement = 'all'`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, err := pgx.Connect(ctx, testutil.DatabaseURL(t))
		if err == nil {
			_, err = c.Exec(ctx, `ALTER DATABASE `+here+` RESET log_statement`)
			_ = c.Close(ctx)
		}
		if err != nil {
			t.Error(err)
		}
	})
	rec := &recorder{}
	traced := func(p *pgxpool.Pool) *pgxpool.Pool {
		cfg := p.Config()
		cfg.ConnConfig.Tracer = rec
		out, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(out.Close)
		return out
	}
	// The traced server pool is what the application gets; testutil knows pool.
	f := startLoginsOn(t, pool, traced(testutil.RoleManagerPool(t, pool)))
	server := traced(pool)
	a, err := app.New(app.Options{Cfg: testutil.Config(t, pool), Log: testutil.Logger(t), Pool: server, Secrets: secretstest.Keyring(t, 7), Process: app.ProcessServe})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	f.server, f.pool = a, server

	l, first := f.newRead()
	f.views.fail = errors.New("failed on purpose")
	var second string
	if err := f.tx(func(tx pgx.Tx) (err error) { second, err = a.PgConn.Logins.Rotate(ctx, tx, l.ID); return err }); err != nil {
		t.Fatal(err)
	}
	keepPassword(l.Role, second)
	_ = f.manager.PgConn.Manager.Apply(ctx, l.ID)
	f.views.fail = nil
	f.apply(l.ID)
	if !f.passwordIs(l.Role, second) {
		t.Fatal("the new password is not set")
	}
	if !rec.holds("SCRAM-SHA-256$") || !rec.holds(l.Role) {
		t.Fatal("the recorder saw nothing")
	}

	var tables []string
	rows, err := admin.Query(ctx, `SELECT format('%I.%I', schemaname, tablename) FROM pg_tables WHERE schemaname = 'deskdb'`)
	if err != nil {
		t.Fatal(err)
	}
	if tables, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		t.Fatal(err)
	}
	for name, password := range map[string]string{"created": first, "rotated": second} {
		if rec.holds(password) {
			t.Errorf("the %s password was sent to PostgreSQL", name)
		}
		for _, table := range tables {
			var n int
			if err := admin.QueryRow(ctx, `SELECT count(*) FROM `+table+` x WHERE strpos(x::text, $1) > 0`, password[:20]).Scan(&n); err != nil || n != 0 {
				t.Errorf("%s holds the %s password (%d rows, %v)", table, name, n, err)
			}
		}
	}
	// And no verifier stays behind once it is used.
	var n int
	if err := admin.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM deskdb.pg_logins x WHERE x::text LIKE '%SCRAM%') + (SELECT count(*) FROM deskdb.jobs x WHERE x::text LIKE '%SCRAM%')
		     + (SELECT count(*) FROM deskdb.audit_events x WHERE x::text LIKE '%SCRAM%')`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d rows hold a verifier (%v)", n, err)
	}
	// The server's own log, where the test server writes one that a
	// superuser can read.
	var log string
	if err := admin.QueryRow(ctx, `SELECT convert_from(pg_read_binary_file(COALESCE(pg_current_logfile(), 'log')), 'SQL_ASCII')`).Scan(&log); err != nil {
		t.Logf("the server's log cannot be read here: %v", err)
		return
	}
	if !strings.Contains(log, l.Role) {
		t.Fatal("statement logging was not on")
	}
	if strings.Contains(log, first) || strings.Contains(log, second) {
		t.Error("a password is in the server's log")
	}
}

// Neither the server's role nor the SQL role can do the maintenance
// process's work, whatever code runs in the server.
func TestTheServerCannotMakeLogins(t *testing.T) {
	f := startLogins(t)
	ctx := context.Background()
	if err := f.server.PgConn.Manager.Apply(ctx, uuid.New()); !errors.Is(err, pgconn.ErrNotManager) {
		t.Errorf("the server's Apply: %v", err)
	}
	if _, err := f.server.PgConn.Manager.Check(ctx); !errors.Is(err, pgconn.ErrNotManager) {
		t.Errorf("the server's Check: %v", err)
	}
	for _, k := range []string{pgconn.KindApply, pgconn.KindCheck} {
		if !slices.Contains(app.MaintenanceKinds(), k) {
			t.Errorf("%s is not left to the maintenance process", k)
		}
	}
	l, _ := f.newRead()
	sql, err := pgxpool.New(ctx, testutil.SQLRoleURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer sql.Close()
	for name, p := range map[string]*pgxpool.Pool{"deskdb_app": f.pool, "deskdb_sql": sql} {
		for _, s := range []string{
			`CREATE ROLE deskdb_c_aaaaaaaaaaaa LOGIN`, `ALTER ROLE ` + l.Role + ` CREATEDB`, `ALTER ROLE ` + l.Role + ` PASSWORD 'x'`, `DROP ROLE ` + l.Role,
			`GRANT ` + l.Role + ` TO ` + name, `SET ROLE ` + l.Role, `ALTER ROLE ` + name + ` CREATEROLE`,
		} {
			err := pgx.BeginTxFunc(ctx, p, pgx.TxOptions{AccessMode: pgx.ReadWrite}, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, s); err != nil {
					return err
				}
				return errors.New("allowed")
			})
			if err == nil || !strings.Contains(err.Error(), "permission denied") {
				t.Errorf("%s: %s: %v", name, s, err)
			}
		}
	}
	// Rows that name other roles are refused by the table, and, should its
	// constraints be gone, by the maintenance process.
	insert := func(role string) error {
		_, err := f.pool.Exec(ctx, `INSERT INTO deskdb.pg_logins (id, kind, role_name, conn_limit, state) VALUES ($1, 'read', $2, 3, 'dropping')`, kernel.NewID(), role)
		return err
	}
	for _, r := range []string{"deskdb_app", "deskdb_owner", "postgres", `deskdb_c_x" SUPERUSER --`} {
		if insert(r) == nil {
			t.Errorf("a row for the role %q was accepted", r)
		}
	}
	victim := "pc01_victim_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	f.exec(f.owner, `CREATE ROLE `+victim+` LOGIN PASSWORD 'by hand'`)
	keepPassword(victim, "by hand")
	f.exec(f.owner, `ALTER TABLE deskdb.pg_logins DROP CONSTRAINT pg_logins_role_name`)
	t.Cleanup(func() {
		f.exec(f.owner, `DELETE FROM deskdb.pg_logins`)
		f.exec(f.owner, `ALTER TABLE deskdb.pg_logins ADD CONSTRAINT pg_logins_role_name CHECK (
			role_name ~ CASE kind WHEN 'read' THEN '^deskdb_c_[a-z2-7]{12}$' ELSE '^deskdb_a_[a-z2-7]{12}$' END)`)
	})
	if err := insert(victim); err != nil {
		t.Fatal(err)
	}
	var id uuid.UUID
	if err := f.pool.QueryRow(ctx, `SELECT id FROM deskdb.pg_logins WHERE role_name = $1`, victim).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := f.manager.PgConn.Manager.Apply(ctx, id); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("a planted row: %v", err)
	}
	if got := f.findings(victim); !slices.Equal(got, []string{"row"}) {
		t.Errorf("findings %v", got)
	}
	f.mustConnect(pgconn.Login{Role: victim}, "postgres") // still there, still open
}

func TestDisableRotateAndEnable(t *testing.T) {
	f := startLogins(t)
	ctx := context.Background()
	svc := f.server.PgConn.Logins
	l, first := f.newRead()
	c := f.mustConnect(l, "")

	var second string
	rotate := func() {
		t.Helper()
		if err := f.tx(func(tx pgx.Tx) (err error) { second, err = svc.Rotate(ctx, tx, l.ID); return err }); err != nil {
			t.Fatal(err)
		}
		keepPassword(l.Role, second)
		f.apply(l.ID)
	}
	rotate()
	if f.want(l.ID, pgconn.StateActive, "").RotatedAt == nil || f.passwordIs(l.Role, first) || !f.passwordIs(l.Role, second) {
		t.Error("the password was not changed")
	}
	if err := c.Ping(ctx); err == nil {
		t.Error("a session with the old password goes on")
	}

	f.mustConnect(l, "")
	if err := f.tx(func(tx pgx.Tx) error { return svc.Disable(ctx, tx, l.ID, "by_admin") }); err != nil {
		t.Fatal(err)
	}
	f.apply(l.ID)
	f.closed(l.Role)
	// A new password is no way around being disabled.
	rotate()
	f.want(l.ID, pgconn.StateDisabled, "by_admin")
	f.closed(l.Role)
	if err := f.tx(func(tx pgx.Tx) error { return svc.Enable(ctx, tx, l.ID) }); err != nil {
		t.Fatal(err)
	}
	f.apply(l.ID)
	f.want(l.ID, pgconn.StateActive, "")
	if !f.passwordIs(l.Role, second) {
		t.Error("the password set while disabled is not there")
	}

	// A database that was renamed stays the login's own: the mark follows.
	f.exec(f.owner, `COMMENT ON ROLE `+l.Role+` IS 'DeskDB login of database pc01_no_such_database'`)
	if got := f.findings(l.Role); len(got) != 0 {
		t.Errorf("findings %v", got)
	}
	var mark string
	if err := f.admin.QueryRow(ctx, `SELECT shobj_description(to_regrole($1), 'pg_authid')`, l.Role).Scan(&mark); err != nil ||
		!strings.HasSuffix(mark, " "+f.pool.Config().ConnConfig.Database) {
		t.Errorf("mark %q %v", mark, err)
	}

	// Somebody switched the role off by hand: it stays off.
	f.exec(f.admin, `ALTER ROLE `+l.Role+` NOLOGIN`)
	if err := f.tx(func(tx pgx.Tx) error { return svc.Refresh(ctx, tx, l.ID) }); err != nil {
		t.Fatal(err)
	}
	f.apply(l.ID)
	f.closed(l.Role)
	f.want(l.ID, pgconn.StateDisabled, pgconn.ReasonCheck)
	// Somebody switched it on by hand: it goes off.
	f.exec(f.owner, `DELETE FROM deskdb.jobs`)
	f.exec(f.admin, `ALTER ROLE `+l.Role+` LOGIN`)
	if got := f.findings(l.Role); !slices.Equal(got, []string{"login"}) {
		t.Errorf("findings %v", got)
	}
	f.closed(l.Role)

	// An owner without an account has no login.
	l, _ = f.newRead()
	f.exec(f.pool, `UPDATE deskdb.users SET disabled_at = now() WHERE id = $1`, f.user.ID)
	f.check()
	f.closed(l.Role)
	f.want(l.ID, pgconn.StateDisabled, pgconn.ReasonOwner)
}

// A wish that arrives while the job works wins: a login that is disabled
// while its views are built never opens.
func TestDisablingDuringTheJobWins(t *testing.T) {
	f := startLogins(t)
	ctx := context.Background()
	svc := f.server.PgConn.Logins
	once := sync.Once{}
	f.views.during = func(l pgconn.Login) {
		once.Do(func() {
			if err := f.tx(func(tx pgx.Tx) error { return svc.Disable(ctx, tx, l.ID, "by_admin") }); err != nil {
				t.Error(err)
			}
		})
	}
	var l pgconn.Login
	var password string
	if err := f.tx(func(tx pgx.Tx) (err error) {
		l, password, err = svc.Create(ctx, tx, pgconn.NewLogin{Kind: pgconn.KindRead, OwnerUserID: &f.user.ID})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	keepPassword(l.Role, password)
	f.apply(l.ID)
	f.want(l.ID, pgconn.StateDisabled, "by_admin")
	f.closed(l.Role)
}

// Roles are not in a backup. After a restore the logins are there again,
// closed, until somebody sets a new password; and the other checks of roles
// and backups are content with logins around.
func TestLoginsAndBackups(t *testing.T) {
	f := startLogins(t)
	ctx := context.Background()
	testutil.SQLRoleURL(t)
	l, first := f.newRead()
	off, _ := f.newRead()
	svc := f.server.PgConn.Logins
	if err := f.tx(func(tx pgx.Tx) error { return svc.Disable(ctx, tx, off.ID, "by_admin") }); err != nil {
		t.Fatal(err)
	}
	f.apply(off.ID)
	if failures, err := sqlaccess.SelfCheck(ctx, f.pool); err != nil || len(failures) != 0 {
		t.Errorf("the self-check of read-only SQL: %v %v", failures, err)
	}
	if st, err := db.InspectRole(ctx, f.pool); err != nil || len(st.RoleMakers) != 0 || st.CreateRole {
		t.Errorf("the runtime role: %+v %v", st, err)
	}
	owner := testutil.OwnerPool(t, f.pool)
	path, _ := writeArchive(t, &backup.Engine{Pool: owner, Tools: toolsFor(owner), DataDir: t.TempDir(), Version: "test-1.2.3"}, backup.Instance())

	// A copy next to the live database leaves the live logins alone.
	copyAdmin := restoreTarget(t, "pc01copy")
	copyURL := copyAdmin.Config().ConnString()
	copyAdmin.Close()
	copyOwner := testutil.OwnerPoolOn(t, copyURL)
	r := &backup.Engine{Pool: copyOwner, Tools: toolsFor(copyOwner), DataDir: t.TempDir()}
	if _, err := r.Restore(ctx, openArchive(t, path), backup.RestoreOptions{}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	mcfg := f.owner.Config()
	mcfg.ConnConfig.Database = copyOwner.Config().ConnConfig.Database
	cm, err := pgxpool.NewWithConfig(ctx, mcfg)
	if err != nil {
		t.Fatal(err)
	}
	defer cm.Close()
	ca, err := app.New(app.Options{Cfg: testutil.Config(t, f.pool), Log: testutil.Logger(t), Pool: cm, Secrets: secretstest.Keyring(t, 7), Process: app.ProcessMaintain})
	if err != nil {
		t.Fatal(err)
	}
	defer ca.Close()
	if _, err := ca.PgConn.Manager.Check(ctx); err != nil {
		t.Fatal(err)
	}
	f.mustConnect(l, "")
	f.want(l.ID, pgconn.StateActive, "")
	if got, err := ca.PgConn.Logins.Get(ctx, cm, l.ID); err != nil || got.State != pgconn.StateDisabled || got.DisabledReason != pgconn.ReasonRestored {
		t.Errorf("the login in the copy: %+v %v", got, err)
	}

	// The same database on a server without the roles.
	for _, x := range []pgconn.Login{l, off} {
		f.exec(f.admin, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = $1`, x.Role)
		f.exec(f.admin, `DROP OWNED BY `+x.Role)
		f.exec(f.admin, `DROP ROLE `+x.Role)
	}
	f.exec(f.owner, `DROP SCHEMA `+l.Schema()+` CASCADE`)
	if rep := f.check(); rep.Recreated != 2 {
		t.Errorf("%d logins made again, want 2", rep.Recreated)
	}
	var events int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.audit_events WHERE action = $1`, string(audit.PgLoginRecreate)).Scan(&events); err != nil || events != 2 {
		t.Errorf("%d audit events, %v", events, err)
	}
	f.closed(l.Role)
	f.closed(off.Role)
	if got := f.want(l.ID, pgconn.StateDisabled, pgconn.ReasonRestored); !got.NeedsPassword {
		t.Error("the login does not say that it needs a password")
	}
	f.want(off.ID, pgconn.StateDisabled, "by_admin")
	if err := f.tx(func(tx pgx.Tx) error { return svc.Enable(ctx, tx, l.ID) }); err == nil || !strings.Contains(err.Error(), "new password") {
		t.Errorf("enabling without a password: %v", err)
	}
	var second string
	if err := f.tx(func(tx pgx.Tx) (err error) { second, err = svc.Rotate(ctx, tx, l.ID); return err }); err != nil {
		t.Fatal(err)
	}
	keepPassword(l.Role, second)
	f.apply(l.ID)
	f.want(l.ID, pgconn.StateActive, "")
	if f.passwordIs(l.Role, first) || !f.passwordIs(l.Role, second) {
		t.Error("the new password is not set")
	}
	var n int
	if err := f.mustConnect(l, "").QueryRow(ctx, `SELECT n FROM numbers`).Scan(&n); err != nil || n != 42 {
		t.Errorf("the view after the restore: %v", err)
	}

	// Lost views are built again without a person.
	f.exec(f.owner, `DELETE FROM deskdb.jobs`)
	f.exec(f.owner, `DROP SCHEMA `+l.Schema()+` CASCADE`)
	f.check()
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.jobs WHERE kind = $1`, pgconn.KindApply).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d jobs queued, %v", n, err)
	}
}

func TestAvailability(t *testing.T) {
	f := startLogins(t)
	ctx := context.Background()
	reason := func(want string) {
		t.Helper()
		f.server.Settings.Reload()
		if av := f.server.PgConn.Logins.Available(ctx); av.Reason != want || av.OK != (want == "") {
			t.Errorf("availability %+v, want %q", av, want)
		}
	}
	refused := func(about string) {
		t.Helper()
		err := f.tx(func(tx pgx.Tx) error {
			_, _, err := f.server.PgConn.Logins.Create(ctx, tx, pgconn.NewLogin{Kind: pgconn.KindRead, OwnerUserID: &f.user.ID})
			return err
		})
		var c *kernel.ConflictError
		if !errors.As(err, &c) || !strings.Contains(c.Reason, about) {
			t.Errorf("create: %v", err)
		}
	}
	reason("")
	l, _ := f.newRead()

	// As on a managed service whose owner role may not create roles.
	manager := f.owner.Config().ConnConfig.User
	f.exec(f.admin, `ALTER ROLE `+manager+` NOCREATEROLE`)
	reason(pgconn.ReasonNoCreateRole)
	refused("may not create roles")
	rep, err := f.manager.PgConn.Manager.Check(ctx)
	if err != nil || len(rep.Findings) != 1 || rep.Findings[0].Check != "manager" {
		t.Errorf("logins that cannot be managed any more: %+v %v", rep, err)
	}
	if a, ok := f.alertOpen(); !ok || a.Severity != alerts.SeverityCritical {
		t.Errorf("alert %+v", a)
	}
	f.exec(f.admin, `ALTER ROLE `+manager+` CREATEROLE`)
	reason("")

	f.exec(f.owner, `UPDATE deskdb.pgconn_state SET checked_at = now() - interval '1 hour'`)
	reason(pgconn.ReasonNoMaintain)
	refused("maintenance process")
	f.check()
	f.set(pgconn.KeyEnabled, false)
	reason(pgconn.ReasonOff)
	refused("switched off")
	// Taking access away works all the same.
	if err := f.tx(func(tx pgx.Tx) error { return f.server.PgConn.Logins.Drop(ctx, tx, l.ID) }); err != nil {
		t.Error(err)
	}
	f.apply(l.ID)
	f.set(pgconn.KeyEnabled, true)
	f.manager.Settings.Reload()
	if av := f.manager.PgConn.Logins.Available(ctx); av.Reason != pgconn.ReasonSingleRole {
		t.Errorf("one role for everything: %+v", av)
	}
}

// Both processes with their queues: a request in the server, the work in the
// maintenance process, and a login that fails for good is closed.
func TestLoginsThroughTheJobs(t *testing.T) {
	f := startLogins(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := f.server.Jobs.Start(ctx); err != nil {
		t.Fatal(err)
	}
	svc := f.server.PgConn.Logins
	var l pgconn.Login
	var password string
	if err := f.tx(func(tx pgx.Tx) (err error) {
		l, password, err = svc.Create(ctx, tx, pgconn.NewLogin{Kind: pgconn.KindRead, OwnerUserID: &f.user.ID})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	keepPassword(l.Role, password)
	time.Sleep(1500 * time.Millisecond) // more than a poll interval of the server
	if f.roleExists(l.Role) || f.get(l.ID).State != pgconn.StatePending {
		t.Fatal("the server ran the job")
	}
	if err := f.manager.StartMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
	state := func(want pgconn.State) func() (bool, string) {
		return func() (bool, string) {
			got := f.get(l.ID)
			return got.State == want, string(got.State) + " " + got.LastError
		}
	}
	testutil.EventuallyState(t, 30*time.Second, "the login to open", state(pgconn.StateActive))
	f.mustConnect(l, "")

	// The last attempt fails: closed, not left with the old password.
	f.views.fail = errors.New("broken")
	if err := f.tx(func(tx pgx.Tx) error {
		if _, err := svc.Rotate(ctx, tx, l.ID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE deskdb.jobs SET max_attempts = 1 WHERE kind = $1 AND state = 'queued'`, pgconn.KindApply)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	testutil.EventuallyState(t, 30*time.Second, "the login to fail", state(pgconn.StateFailed))
	testutil.Eventually(t, 10*time.Second, "its sessions to end", func() bool {
		var n int
		err := f.admin.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE usename = $1`, l.Role).Scan(&n)
		return err == nil && n == 0
	})
	f.closed(l.Role)
}

// EnsureRoles gives CREATEROLE to deskdb_owner alone. It runs in a
// transaction that is rolled back, because the roles are shared.
func TestOnlyTheOwnerRoleMayCreateRoles(t *testing.T) {
	testutil.DB(t)
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, testutil.DatabaseURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(ctx) }()
	tx, err := admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := db.EnsureRoles(ctx, tx, db.Passwords{}); err != nil {
		t.Fatal(err)
	}
	var may string
	var limit bool
	if err := tx.QueryRow(ctx, `
		SELECT string_agg(rolname, ' ' ORDER BY rolname), has_parameter_privilege('deskdb_owner', 'temp_file_limit', 'SET') AND has_function_privilege('deskdb_owner', 'pg_catalog.pg_reload_conf()', 'EXECUTE')
		FROM pg_roles WHERE rolname IN ('deskdb_owner', 'deskdb_bases', 'deskdb_app', 'deskdb_sql') AND rolcreaterole`).Scan(&may, &limit); err != nil {
		t.Fatal(err)
	}
	if may != "deskdb_owner" || !limit {
		t.Errorf("may create roles: %s; temp_file_limit and pg_reload_conf %v", may, limit)
	}
}
