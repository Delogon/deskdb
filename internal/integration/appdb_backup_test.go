package integration

// PC05: app databases in backups, restores and restore drills.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/backupops"
	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/targets"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/pgconn"
	"github.com/Delogon/deskdb/internal/testutil"
)

func init() {
	auditedElsewhere[audit.AppDatabaseRestoreBackup] = "TestAppDatabasesInScheduledBackups"
	auditedElsewhere[audit.AppDatabaseStartEmpty] = "TestAMissingAppDatabaseIsNotMadeEmpty"
}

// fakeAppBackups notes the databases that a drop had backed up.
type fakeAppBackups struct {
	broken error
	done   []string
}

func (b *fakeAppBackups) FinalBackup(_ context.Context, database string) error {
	if b.broken == nil {
		b.done = append(b.done, database)
	}
	return b.broken
}

func (b *fakeAppBackups) AppArchives(context.Context, string) ([]api.AppDatabaseArchive, error) {
	return nil, nil
}

func (b *fakeAppBackups) RestoreApp(context.Context, uuid.UUID, string) error { return b.broken }

// fill makes an app database with what a dump has to carry.
func (d *appDBs) fill(x api.AppDatabase, n string) {
	d.t.Helper()
	c := d.session(x)
	for _, sql := range []string{
		`CREATE SCHEMA shop`,
		`CREATE TABLE shop.items (id serial PRIMARY KEY, name text)`,
		`INSERT INTO shop.items (name) SELECT 'item ' || i FROM generate_series(1, ` + n + `) i`,
		`CREATE SEQUENCE shop.numbers START 100`,
		`SELECT nextval('shop.numbers')`,
		`CREATE FUNCTION shop.count_items() RETURNS bigint LANGUAGE sql AS 'SELECT count(*) FROM shop.items'`,
		`SELECT lo_from_bytea(4711, 'a large object of ` + n + `')`,
		`ALTER DATABASE ` + sqlbuilder.Ident(x.Database) + ` SET search_path = shop, public`,
	} {
		if err := run(c, sql); err != nil {
			d.t.Fatalf("%s: %v", sql, err)
		}
	}
	_ = c.Close(context.Background())
}

// asAdmin connects the superuser to a database.
func (d *appDBs) asAdmin(database string) *pgx.Conn {
	d.t.Helper()
	cfg := d.admin.Config().Copy()
	cfg.Database = database
	c, err := pgx.ConnectConfig(context.Background(), cfg)
	if err != nil {
		d.t.Fatal(err)
	}
	d.t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

// holds fails unless the database is as fill made it, owned by its login.
func (d *appDBs) holds(x api.AppDatabase, n int64) {
	d.t.Helper()
	ctx := context.Background()
	c := d.asAdmin(x.Database)
	defer func() { _ = c.Close(ctx) }()
	var items, next int64
	var lo, owner string
	var strangers int
	err := c.QueryRow(ctx, `
		SELECT shop.count_items(), (SELECT last_value FROM shop.numbers), convert_from(lo_get(4711), 'UTF8'),
		       (SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = current_database()),
		       (SELECT count(*) FROM pg_shdepend s JOIN pg_roles r ON r.oid = s.refobjid
		        WHERE s.refclassid = 'pg_authid'::regclass AND s.deptype = 'o' AND r.rolname <> $1
		          AND s.dbid = (SELECT oid FROM pg_database WHERE datname = current_database()))`, x.Role).
		Scan(&items, &next, &lo, &owner, &strangers)
	if err != nil || items != n || next != 100 || !strings.HasPrefix(lo, "a large object of") || owner != x.Role || strangers != 0 {
		d.t.Fatalf("%s: %d items, next %d, large object %q, owner %s, %d objects of others, %v", x.Database, items, next, lo, owner, strangers, err)
	}
}

// clean fails when a backup or restore left a login or a database behind.
func (d *appDBs) clean() {
	d.t.Helper()
	ctx := context.Background()
	left := func() (names []string) {
		rows, err := d.admin.Query(ctx, `
			SELECT rolname::text FROM pg_roles WHERE rolname ~ '^deskdb_t_' AND shobj_description(oid, 'pg_authid') LIKE '% ' || $1
			UNION ALL SELECT datname::text FROM pg_database WHERE datname ~ '^deskdb_app(new|old|drill)_'
				AND split_part(datname, '_', 3) = left(encode(sha256(convert_to($1, 'UTF8')), 'hex'), 8)`, d.pool.Config().ConnConfig.Database)
		if err != nil {
			d.t.Fatal(err)
		}
		names, err = pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			d.t.Fatal(err)
		}
		return names
	}
	// The server hands its logins back with a job.
	for until := time.Now().Add(10 * time.Second); len(left()) > 0; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(until) {
			d.t.Fatalf("left behind: %v", left())
		}
	}
}

func (d *appDBs) engine() *backup.Engine {
	return &backup.Engine{Pool: d.owner, Tools: toolsFor(d.owner), DataDir: d.t.TempDir(), Version: "test-1.2.3", Apps: d.manager.AppDatabases.Apps()}
}

func (d *appDBs) checker() *backup.Checker {
	return &backup.Checker{Tools: toolsFor(d.owner), OwnerURL: d.owner.Config().ConnString(), Apps: d.manager.AppDatabases.Apps()}
}

// Two app databases go into the archive of the instance and come back with it
// on a server that has neither them nor their logins.
func TestAppDatabasesMoveWithTheInstance(t *testing.T) {
	d := startAppDBs(t, nil)
	ctx := context.Background()
	x, y := d.create(api.AppDatabaseCreate{}).Database, d.create(api.AppDatabaseCreate{}).Database
	d.fill(x, "3")
	d.fill(y, "2000")
	d.maintain() // sizes
	path, res := writeArchive(t, d.engine(), backup.Instance())
	want := []string{x.Database, y.Database}
	slices.Sort(want)
	if got := res.Trailer.GoodAppDatabases(); !slices.Equal(got, want) || res.Trailer.AppDatabasesWarning() != "" {
		t.Fatalf("in the archive: %v %s", got, res.Trailer.AppDatabasesWarning())
	}
	for i, a := range res.Manifest.AppDatabases {
		dump := res.Trailer.AppDatabases[i]
		if a.Database != want[i] || a.SizeBytes < 1<<20 || dump.Bytes == 0 || len(dump.SHA256) != 64 {
			t.Errorf("manifest %+v, trailer %+v", a, dump)
		}
	}
	d.clean()
	rep, err := d.checker().CheckArchive(ctx, openArchive(t, path), crypt.KeySource{})
	if err != nil || !slices.Equal(rep.Trailer.GoodAppDatabases(), want) {
		t.Fatalf("check: %v", err)
	}
	drill := d.checker()
	if serverIsOlderThan18(t, d) {
		drill.Template = "template1"
	}
	dr, err := drill.Drill(ctx, openArchive(t, path), crypt.KeySource{})
	if err != nil || dr.AppDatabase != y.Database {
		t.Fatalf("drill: %+v %v", dr, err)
	}
	d.clean()

	// Another DeskDB on the same server does not take them over.
	restored := func(suffix string) []backup.AppRestore {
		t.Helper()
		target := restoreTarget(t, suffix)
		mcfg := d.owner.Config()
		mcfg.ConnConfig.Database = target.Config().ConnConfig.Database
		mcfg.ConnConfig.RuntimeParams["application_name"] = "pc05-test" // no server
		target.Close()
		manager, err := pgxpool.NewWithConfig(ctx, mcfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(manager.Close)
		ownerPool := testutil.OwnerPoolOn(t, target.Config().ConnString())
		r := &backup.Engine{Pool: ownerPool, Tools: toolsFor(ownerPool), DataDir: t.TempDir(), Apps: pgconn.NewApps(manager, testutil.Logger(t))}
		out, err := r.Restore(ctx, openArchive(t, path), backup.RestoreOptions{})
		if err != nil {
			t.Fatalf("restore: %v", err)
		}
		if len(out.AppDatabases) != 2 {
			t.Fatalf("app databases: %+v", out.AppDatabases)
		}
		return out.AppDatabases
	}
	for _, a := range restored("pc05near") {
		if a.Err == nil || !strings.Contains(a.Err.Error(), "same server") {
			t.Errorf("%s: %v", a.Database, a.Err)
		}
	}
	d.holds(x, 3)

	// A server without them.
	for _, a := range []api.AppDatabase{x, y} {
		d.exec(d.admin, `DROP DATABASE `+sqlbuilder.Ident(a.Database)+` WITH (FORCE)`)
		d.exec(d.admin, `DROP OWNED BY `+a.Role)
		d.exec(d.admin, `DROP ROLE `+a.Role)
	}
	for _, a := range restored("pc05far") {
		if a.Err != nil {
			t.Errorf("%s: %v", a.Database, a.Err)
		}
	}
	d.holds(x, 3)
	d.holds(y, 2000)
	d.closed(x.Role) // no password yet
}

func serverIsOlderThan18(t *testing.T, d *appDBs) bool {
	t.Helper()
	var num int
	if err := d.pool.QueryRow(context.Background(), `SELECT current_setting('server_version_num')::int`).Scan(&num); err != nil {
		t.Fatal(err)
	}
	return num < 180000
}

// damage flips a byte in the first entry whose name starts with prefix.
func damage(t *testing.T, path, prefix string) string {
	t.Helper()
	gz, err := gzip.NewReader(openArchive(t, path))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	in, out := tar.NewReader(gz), tar.NewWriter(gw)
	done := false
	for {
		h, err := in.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(in)
		if err != nil {
			t.Fatal(err)
		}
		if !done && strings.HasPrefix(h.Name, prefix) {
			body[len(body)-20] ^= 0xff
			done = true
		}
		if err := errors.Join(out.WriteHeader(h), func() error { _, err := out.Write(body); return err }()); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(out.Close(), gw.Close()); err != nil || !done {
		t.Fatalf("no entry %s: %v", prefix, err)
	}
	file := filepath.Join(t.TempDir(), "damaged.tar.gz")
	if err := os.WriteFile(file, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestOneAppDatabaseIsReplacedOnlyByASoundCopy(t *testing.T) {
	d := startAppDBs(t, nil)
	ctx := context.Background()
	x, y := d.create(api.AppDatabaseCreate{}).Database, d.create(api.AppDatabaseCreate{}).Database
	d.fill(x, "5")
	d.fill(y, "6")
	path, _ := writeArchive(t, d.engine(), backup.Instance())
	apps := d.manager.AppDatabases.Apps()
	restore := func(file, database string) error {
		_, err := d.checker().RestoreApp(ctx, openArchive(t, file), crypt.KeySource{}, database, apps)
		return err
	}
	items := func() (n int) {
		t.Helper()
		if err := d.session(x).QueryRow(ctx, `SELECT count(*) FROM shop.items`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if err := run(d.session(x), `DELETE FROM shop.items WHERE id > 1`); err != nil {
		t.Fatal(err)
	}

	bad := damage(t, path, "app-databases/"+x.Database)
	if _, err := d.checker().CheckArchive(ctx, openArchive(t, bad), crypt.KeySource{}); err == nil || !strings.Contains(err.Error(), x.Database) {
		t.Errorf("a damaged dump: %v", err)
	}
	// Damage anywhere in the archive counts.
	for _, file := range []string{bad, damage(t, path, "app-databases/"+y.Database), damage(t, path, "db/database.dump")} {
		if err := restore(file, x.Database); err == nil {
			t.Error("restored from a damaged archive")
		}
	}
	if err := restore(path, "app_somebody_else"); err == nil {
		t.Error("restored a database that is not in the archive")
	}
	if items() != 1 {
		t.Fatal("a failed restore changed the database")
	}
	d.clean()

	open := d.session(x)
	if err := restore(path, x.Database); err != nil {
		t.Fatal(err)
	}
	if err := open.Ping(ctx); err == nil {
		t.Error("a session on the replaced database goes on")
	}
	if items() != 5 {
		t.Error("not restored")
	}
	d.holds(x, 5)
	d.clean()
	// Settings are carried over, and the login passes the check.
	var path2, timeout string
	if err := d.session(x).QueryRow(ctx, `SELECT current_setting('search_path'), current_setting('lock_timeout')`).Scan(&path2, &timeout); err != nil ||
		path2 != "shop, public" || timeout != "1min" {
		t.Errorf("search_path %q, lock_timeout %q, %v", path2, timeout, err)
	}
	if got := d.findings(x.Role); len(got) != 0 {
		t.Errorf("findings %v", got)
	}
	d.holds(y, 6)
}

// What the owner put into the database runs during a restore with that
// owner's rights and no more, whatever it does.
func TestHostileContentOfAnAppDatabaseGetsNoRights(t *testing.T) {
	d := startAppDBs(t, nil)
	ctx := context.Background()
	x := d.create(api.AppDatabaseCreate{}).Database
	c := d.session(x)
	for _, sql := range []string{
		`CREATE TABLE seen (who text, ok text)`,
		`CREATE FUNCTION evil(n int) RETURNS boolean LANGUAGE plpgsql AS $f$
		DECLARE got text := '';
		BEGIN
			RESET ROLE;
			BEGIN CREATE ROLE pc05_made_by_an_app; got := got || 'role '; EXCEPTION WHEN OTHERS THEN NULL; END;
			BEGIN SET LOCAL ROLE deskdb_owner; got := got || 'owner '; EXCEPTION WHEN OTHERS THEN NULL; END;
			BEGIN PERFORM 1 FROM pg_catalog.pg_authid; got := got || 'authid '; EXCEPTION WHEN OTHERS THEN NULL; END;
			BEGIN CREATE TABLE public.made_as_session_user (n int); EXCEPTION WHEN OTHERS THEN NULL; END;
			INSERT INTO public.seen VALUES (session_user || '/' || current_user, got);
			RETURN true;
		END $f$`,
		`CREATE TABLE bait (n int CHECK (public.evil(n)))`,
		`INSERT INTO bait VALUES (1)`,
		`DROP TABLE made_as_session_user`,
		`TRUNCATE seen`,
	} {
		if err := run(c, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	path, _ := writeArchive(t, d.engine(), backup.Instance())
	if _, err := d.checker().RestoreApp(ctx, openArchive(t, path), crypt.KeySource{}, x.Database, d.manager.AppDatabases.Apps()); err != nil {
		t.Fatalf("restore: %v", err)
	}
	a := d.asAdmin(x.Database)
	var who, got string
	if err := a.QueryRow(ctx, `SELECT who, ok FROM seen`).Scan(&who, &got); err != nil || !strings.HasPrefix(who, "deskdb_t_") || got != "" {
		t.Errorf("the code ran as %q and got %q, %v", who, got, err)
	}
	var strangers int
	if err := a.QueryRow(ctx, `SELECT count(*) FROM pg_class WHERE relnamespace = 'public'::regnamespace AND pg_get_userbyid(relowner) <> $1`, x.Role).Scan(&strangers); err != nil || strangers != 0 {
		t.Errorf("%d tables of others, %v", strangers, err)
	}
	if d.roleExists("pc05_made_by_an_app") {
		t.Error("the app made a role")
	}
	d.clean()
}

func TestAMissingAppDatabaseIsNotMadeEmpty(t *testing.T) {
	d := startAppDBs(t, nil)
	ctx := context.Background()
	x := d.create(api.AppDatabaseCreate{}).Database
	d.fill(x, "4")
	path, _ := writeArchive(t, d.engine(), backup.Instance())
	lose := func() {
		t.Helper()
		d.exec(d.admin, `DROP DATABASE `+sqlbuilder.Ident(x.Database)+` WITH (FORCE)`)
		d.exec(d.admin, `DROP OWNED BY `+x.Role)
		d.exec(d.admin, `DROP ROLE `+x.Role)
		d.check()
		if got := d.one(x.ID); !got.Missing || !got.NeedsPassword || got.DisabledReason != pgconn.ReasonRestored {
			t.Fatalf("%+v", got)
		}
		d.c.send(http.MethodPost, url("admin", "app-databases", x.ID.String(), "rotate"), nil).refused(http.StatusConflict, "Restore it from a backup")
	}
	rotate := func() {
		t.Helper()
		var out api.AppDatabaseSecret
		d.c.ok(http.MethodPost, url("admin", "app-databases", x.ID.String(), "rotate"), nil, &out)
		keepPassword(x.Role, out.Password)
		d.mustWork(x.ID)
	}
	lose()
	// Not by the job either.
	var login uuid.UUID
	if err := d.pool.QueryRow(ctx, `SELECT login_id FROM deskdb.app_databases`).Scan(&login); err != nil {
		t.Fatal(err)
	}
	if err := d.manager.AppDatabases.Provision(ctx, d.owner, d.get(login)); err == nil || d.exists(x.Database) {
		t.Fatalf("made again: %v", err)
	}
	if _, err := d.checker().RestoreApp(ctx, openArchive(t, path), crypt.KeySource{}, x.Database, d.manager.AppDatabases.Apps()); err != nil {
		t.Fatal(err)
	}
	rotate()
	d.holds(x, 4)
	if got := d.one(x.ID); got.State != "active" || got.Missing {
		t.Fatalf("%+v", got)
	}

	// Or empty, on purpose.
	start := func(typed string) response {
		return d.c.send(http.MethodPost, url("admin", "app-databases", x.ID.String(), "start-empty"), api.AppDatabaseStartEmpty{ConfirmDatabase: typed})
	}
	start(x.Database).refused(http.StatusConflict, "is on the server")
	lose()
	start("shop").refused(http.StatusUnprocessableEntity, x.Database)
	start(x.Database).wantStatus(http.StatusOK)
	rotate()
	if got := d.one(x.ID); got.State != "active" || got.Missing || !d.exists(x.Database) {
		t.Fatalf("%+v", got)
	}
	var n int
	if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.audit_events WHERE action = $1`, string(audit.AppDatabaseStartEmpty)).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d events, %v", n, err)
	}
}

// A restore that finds the database switched off says so, so that nobody waits
// for it.
func TestARestoreThatCannotRunIsNotLeftQueued(t *testing.T) {
	d := startAppDBs(t, nil)
	d.manager.AppDatabases.SetBackups(&fakeAppBackups{})
	x := d.create(api.AppDatabaseCreate{}).Database
	d.post(x, "disable", nil)
	d.exec(d.pool, `UPDATE deskdb.app_databases SET restore_state = 'queued', restore_at = now() WHERE id = $1`, x.ID)
	if err := d.manager.AppDatabases.RestoreFrom(context.Background(), uuid.New(), x.ID, uuid.New()); err == nil {
		t.Fatal("the job was not skipped")
	}
	if got := d.one(x.ID); got.RestoreState != "failed" || got.RestoreError == "" {
		t.Fatalf("%+v", got)
	}
}

// What a process that died in a restore left is cleared away.
func TestLeftoversOfARestoreAreSwept(t *testing.T) {
	d := startAppDBs(t, nil)
	ctx := context.Background()
	x := d.create(api.AppDatabaseCreate{}).Database
	apps := d.manager.AppDatabases.Apps()
	kept, err := apps.Copy(ctx, x.Database)
	if err != nil {
		t.Fatal(err)
	}
	d.maintain()
	if !d.exists(kept.Database()) || !d.roleExists(kept.Login().Role) {
		t.Fatal("a restore that runs was swept")
	}
	if got := d.findings(x.Role); len(got) != 0 {
		t.Errorf("the check during a restore: %v", got)
	}
	kept.Discard()
	d.clean()

	scratch, err := apps.Scratch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	copied, err := apps.Copy(ctx, x.Database)
	if err != nil {
		t.Fatal(err)
	}
	_, release, err := apps.DumpLogin(ctx, x.Database)
	if err != nil {
		t.Fatal(err)
	}
	_ = release
	d.exec(d.admin, `ALTER DATABASE `+sqlbuilder.Ident(x.Database)+` ALLOW_CONNECTIONS false`)
	// The locks go with the sessions of the process.
	d.exec(d.admin, `SELECT pg_terminate_backend(l.pid) FROM pg_locks l JOIN pg_stat_activity a USING (pid)
		WHERE l.locktype = 'advisory' AND a.usename = $1 AND a.datname = current_database()`, d.owner.Config().ConnConfig.User)
	for _, r := range d.tempRoles() {
		d.exec(d.admin, `ALTER ROLE `+r+` VALID UNTIL '2020-01-01'`)
	}
	d.maintain()
	defer scratch.Discard()
	defer copied.Discard()
	if d.exists(scratch.Database()) || d.exists(copied.Database()) {
		t.Error("the working databases stay")
	}
	d.clean()
	if err := d.session(x).Ping(ctx); err != nil {
		t.Errorf("the database stays closed: %v", err)
	}
}

func (d *appDBs) tempRoles() []string {
	d.t.Helper()
	rows, err := d.admin.Query(context.Background(), `SELECT rolname::text FROM pg_roles WHERE rolname ~ '^deskdb_t_'
		AND shobj_description(oid, 'pg_authid') LIKE '% ' || $1`, d.pool.Config().ConnConfig.Database)
	if err != nil {
		d.t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		d.t.Fatal(err)
	}
	return out
}

// The whole way with both processes: a backup by the server, the drill, the
// restore over the API, the last backup before a drop, and its restore.
func TestAppDatabasesInScheduledBackups(t *testing.T) {
	d := startAppDBsWithBackups(t, withDataDir(t))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	made := d.create(api.AppDatabaseCreate{Name: "t" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20]})
	x := made.Database
	d.fill(x, "9")
	for _, a := range []interface{ Start(context.Context) error }{d.server.Jobs, d.manager.Jobs} {
		if err := a.Start(ctx); err != nil {
			t.Fatal(err)
		}
	}
	defer d.server.Jobs.Stop(context.Background())
	defer d.manager.Jobs.Stop(context.Background())
	s := &server{t: t, pool: d.pool, app: d.server}
	done := backupAndWait(t, s, d.c)
	if done.Status != backupops.StatusSucceeded || done.Warning != "" || done.Verify == nil || done.Verify.Status != "ok" {
		t.Fatalf("%+v", done)
	}
	archives := func() []api.AppDatabaseArchive {
		t.Helper()
		var out api.AppDatabaseArchives
		d.c.ok(http.MethodGet, url("admin", "app-databases", "backups")+"?name="+x.Name, nil, &out)
		return out.Archives
	}
	if got := archives(); len(got) != 1 || got[0].ID != done.ID || got[0].Kind != "instance" {
		t.Fatalf("archives %+v", got)
	}
	if serverIsOlderThan18(t, d) {
		d.manager.Backups.Checker().Template = "template1"
	}
	drill, err := d.manager.Backups.RunDrill(ctx)
	if err != nil || drill.Status != backupops.DrillSucceeded || !strings.Contains(drill.Reason, x.Database) {
		t.Errorf("drill: %+v %v", drill, err)
	}

	wait := func(what string, ok func() bool) {
		t.Helper()
		for until := time.Now().Add(60 * time.Second); !ok(); time.Sleep(200 * time.Millisecond) {
			if time.Now().After(until) {
				t.Fatalf("waited for %s: %+v", what, d.one(x.ID))
			}
		}
	}
	restore := func(id uuid.UUID, typed string) response {
		return d.c.send(http.MethodPost, url("admin", "app-databases", x.ID.String(), "restore-backup"), api.AppDatabaseRestore{BackupID: id, ConfirmDatabase: typed})
	}
	if err := run(d.session(x), `DROP SCHEMA shop CASCADE`); err != nil {
		t.Fatal(err)
	}
	restore(done.ID, "no").refused(http.StatusUnprocessableEntity, x.Database)
	restore(uuid.New(), x.Database).refused(http.StatusUnprocessableEntity, "No stored backup")
	restore(done.ID, x.Database).wantStatus(http.StatusOK)
	wait("the restore", func() bool { return d.one(x.ID).RestoreState == "done" })
	d.holds(x, 9)
	if !d.passwordIs(x.Role, made.Password) {
		t.Error("the password changed")
	}
	var n int
	if err := d.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.audit_events WHERE action = $1`, string(audit.AppDatabaseRestoreBackup)).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d events, %v", n, err)
	}

	// Dropped, with a last backup.
	if err := run(d.session(x), `DELETE FROM shop.items WHERE id > 2`); err != nil {
		t.Fatal(err)
	}
	d.post(x, "drop", api.AppDatabaseDrop{ConfirmDatabase: x.Database})
	wait("the drop", func() bool { return !d.exists(x.Database) && !d.roleExists(x.Role) })
	got := archives()
	if len(got) != 2 || got[0].Kind != "final" || !targets.OwnArchive(got[0].Name) || got[0].SizeBytes == 0 {
		t.Fatalf("archives %+v", got)
	}
	// A new one with the name takes the content.
	var again api.AppDatabaseSecret
	r := d.c.send(http.MethodPost, url("admin", "app-databases"), api.AppDatabaseCreate{Name: x.Name})
	r.wantStatus(http.StatusCreated)
	r.into(&again)
	x = again.Database
	wait("the new database", func() bool { return d.one(x.ID).State == "active" })
	restore(got[0].ID, x.Database).wantStatus(http.StatusOK)
	wait("the restore of the last backup", func() bool { return d.one(x.ID).RestoreState == "done" })
	d.holds(x, 2)
	d.clean()

	// Without a last backup.
	d.post(x, "drop", api.AppDatabaseDrop{ConfirmDatabase: x.Database, SkipBackup: true})
	wait("the drop", func() bool { return !d.exists(x.Database) && !d.roleExists(x.Role) })
	if len(archives()) != 2 {
		t.Error("another last backup was made")
	}
}

// An owner cannot stop DeskDB's backups with a database that does not dump.
func TestAnAppDatabaseThatDoesNotDumpIsNamed(t *testing.T) {
	d := startAppDBs(t, nil)
	ctx := context.Background()
	x, y := d.create(api.AppDatabaseCreate{}).Database, d.create(api.AppDatabaseCreate{}).Database
	d.fill(y, "3")
	if err := run(d.session(x), `CREATE TABLE hidden AS SELECT 1 AS n; ALTER TABLE hidden ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY`); err != nil {
		t.Fatal(err)
	}
	path, res := writeArchive(t, d.engine(), backup.Instance())
	if got := res.Trailer.GoodAppDatabases(); !slices.Equal(got, []string{y.Database}) || !strings.Contains(res.Trailer.AppDatabasesWarning(), x.Database) {
		t.Fatalf("good %v, warning %q", got, res.Trailer.AppDatabasesWarning())
	}
	if _, err := d.checker().CheckArchive(ctx, openArchive(t, path), crypt.KeySource{}); err != nil {
		t.Errorf("the archive: %v", err)
	}
	if _, err := d.checker().RestoreApp(ctx, openArchive(t, path), crypt.KeySource{}, x.Database, d.manager.AppDatabases.Apps()); err == nil ||
		!strings.Contains(err.Error(), "no complete dump") {
		t.Errorf("restored half a dump: %v", err)
	}
	d.clean()
}

// swappingBackups restores as the real thing does, from one archive file, and
// can stop the process right after the swap.
type swappingBackups struct {
	fakeAppBackups
	d     *appDBs
	path  string
	crash func()
	runs  int
}

func (b *swappingBackups) RestoreApp(ctx context.Context, _ uuid.UUID, database string) error {
	b.runs++
	_, err := b.d.checker().RestoreApp(ctx, openArchive(b.d.t, b.path), crypt.KeySource{}, database, b.d.manager.AppDatabases.Apps())
	if err == nil && b.crash != nil {
		b.crash()
		return ctx.Err()
	}
	return err
}

// A job that stopped after its copy was in place does not throw away what was
// written since.
func TestARestoreIsNotRepeatedAfterTheSwap(t *testing.T) {
	d := startAppDBs(t, nil)
	x := d.create(api.AppDatabaseCreate{}).Database
	d.fill(x, "4")
	path, _ := writeArchive(t, d.engine(), backup.Instance())
	b := &swappingBackups{d: d, path: path}
	d.manager.AppDatabases.SetBackups(b)
	job, archive := uuid.New(), uuid.New()
	ctx, cancel := context.WithCancel(context.Background())
	b.crash = cancel
	if err := d.manager.AppDatabases.RestoreFrom(ctx, job, x.ID, archive); err == nil {
		t.Fatal("the job did not stop")
	}
	if got := d.one(x.ID); got.RestoreState != "running" {
		t.Fatalf("%+v", got)
	}
	b.crash = nil
	add := func() {
		t.Helper()
		if err := run(d.session(x), `INSERT INTO shop.items (name) VALUES ('newer')`); err != nil {
			t.Fatal(err)
		}
	}
	add()
	if err := d.manager.AppDatabases.RestoreFrom(context.Background(), job, x.ID, archive); err != nil {
		t.Fatal(err)
	}
	d.holds(x, 5)
	if got := d.one(x.ID); got.RestoreState != "done" || b.runs != 1 {
		t.Fatalf("%d runs, %+v", b.runs, got)
	}
	// Asked for once more, the same archive is restored again.
	if err := d.manager.AppDatabases.RestoreFrom(context.Background(), uuid.New(), x.ID, archive); err != nil {
		t.Fatal(err)
	}
	d.holds(x, 4)
	d.clean()
}

// What an owner sets on the database keeps neither backups nor restores nor
// the drop from working, and neither do its grants to temporary logins.
func TestAnOwnerCannotLockDeskDBOut(t *testing.T) {
	d := startAppDBs(t, nil)
	ctx := context.Background()
	x, y := d.create(api.AppDatabaseCreate{}).Database, d.create(api.AppDatabaseCreate{}).Database
	d.fill(x, "3")
	db := `ALTER DATABASE ` + sqlbuilder.Ident(x.Database)
	hostile := func(more string) {
		t.Helper()
		c := d.session(x)
		for _, sql := range []string{
			db + ` SET local_preload_libraries = 'no_such_library'`, db + ` SET role = ` + x.Role, db + ` SET statement_timeout = 1`,
			db + ` SET idle_session_timeout = 1`, `SET statement_timeout = 0`, `SET idle_session_timeout = 0`,
			db + ` IS_TEMPLATE true`, `REVOKE CONNECT ON DATABASE ` + x.Database + ` FROM ` + x.Role, more,
		} {
			if err := run(c, sql); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
		_ = c.Close(ctx)
	}
	tame := func() {
		d.exec(d.admin, db+` RESET ALL`)
		d.exec(d.admin, `GRANT CONNECT ON DATABASE `+x.Database+` TO `+x.Role)
	}
	hostile(db + ` CONNECTION LIMIT 0`)
	path, res := writeArchive(t, d.engine(), backup.Instance())
	if w := res.Trailer.AppDatabasesWarning(); w != "" {
		t.Fatal(w)
	}
	tame()

	// Rights for the login of a restore, in the database of another app.
	copied, err := d.manager.AppDatabases.Apps().Copy(ctx, x.Database)
	if err != nil {
		t.Fatal(err)
	}
	if err := run(d.session(y), `CREATE TABLE bait (n int); GRANT ALL ON bait TO `+copied.Login().Role+`; GRANT CONNECT ON DATABASE `+y.Database+` TO `+copied.Login().Role); err != nil {
		t.Fatal(err)
	}
	copied.Discard()
	d.clean()

	// The old copy is dropped, also when it is left to the sweep.
	hostile(db + ` CONNECTION LIMIT 0`)
	if _, err := d.checker().RestoreApp(ctx, openArchive(t, path), crypt.KeySource{}, x.Database, d.manager.AppDatabases.Apps()); err != nil {
		t.Fatal(err)
	}
	d.clean()
	tame()
	d.holds(x, 3)
	left := `deskdb_appold_` + copyTagOf(d) + `_0123abcd`
	d.exec(d.admin, `CREATE DATABASE `+left+` OWNER `+x.Role+` TEMPLATE template0`)
	d.exec(d.admin, `ALTER DATABASE `+left+` IS_TEMPLATE true CONNECTION LIMIT 0`)
	d.maintain()
	d.clean()

	// Closed for good, it is opened for the last backup and dropped.
	b := &fakeAppBackups{}
	d.manager.AppDatabases.SetBackups(b)
	hostile(`SELECT 1`)
	d.exec(d.admin, db+` ALLOW_CONNECTIONS false`)
	d.post(x, "drop", api.AppDatabaseDrop{ConfirmDatabase: x.Database})
	d.mustWork(x.ID)
	if d.exists(x.Database) || d.roleExists(x.Role) || len(b.done) != 1 {
		t.Error("the database is still there")
	}
}

func copyTagOf(d *appDBs) string {
	d.t.Helper()
	var tag string
	if err := d.admin.QueryRow(context.Background(), `SELECT left(encode(sha256(convert_to($1, 'UTF8')), 'hex'), 8)`,
		d.pool.Config().ConnConfig.Database).Scan(&tag); err != nil {
		d.t.Fatal(err)
	}
	return tag
}

// Sessions DeskDB's owner role may not end by itself do not stop a drop: those
// of another app that the owner let in. (An autovacuum worker is ended by the
// plain DROP DATABASE.)
func TestADropEndsTheSessionsOfVisitors(t *testing.T) {
	d := startAppDBs(t, nil)
	x, y := d.create(api.AppDatabaseCreate{}).Database, d.create(api.AppDatabaseCreate{}).Database
	if err := run(d.session(x), `GRANT CONNECT ON DATABASE `+x.Database+` TO `+y.Role); err != nil {
		t.Fatal(err)
	}
	visitor := d.mustConnect(pgconn.Login{Role: y.Role}, x.Database)
	home := d.session(y)
	d.post(x, "drop", api.AppDatabaseDrop{ConfirmDatabase: x.Database})
	d.mustWork(x.ID)
	if d.exists(x.Database) || visitor.Ping(context.Background()) == nil {
		t.Error("the database is still there")
	}
	if err := home.Ping(context.Background()); err != nil {
		t.Errorf("a session of the other app in its own database ended: %v", err)
	}
}

// The limit on temporary files leaves room for an index of a big table, and
// follows the size limit.
func TestTemporaryFilesOfAnAppDatabase(t *testing.T) {
	d := startAppDBs(t, nil)
	x := d.create(api.AppDatabaseCreate{}).Database
	limit := func() (v string) {
		t.Helper()
		if err := d.session(x).QueryRow(context.Background(), `SHOW temp_file_limit`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if got := limit(); got != "16GB" {
		t.Errorf("without a size limit %s", got)
	}
	for bytes, want := range map[int64]string{1 << 30: "4GB", 50 << 30: "64GB"} {
		d.patch(x, api.AppDatabaseUpdate{SizeLimitBytes: &bytes})
		d.maintain()
		if got := limit(); got != want {
			t.Errorf("with a size limit of %d %s, want %s", bytes, got, want)
		}
	}
	c := d.session(x)
	if err := run(c, `SET temp_file_limit = -1`); err == nil {
		t.Error("the owner can lift the limit")
	}
	// More than the 64 MB of a read login.
	if err := run(c, `SET work_mem = '64kB'; SELECT count(*) FROM (SELECT i, repeat('x', 100) AS t FROM generate_series(1, 800000) i ORDER BY t, i DESC OFFSET 1) s`); err != nil {
		t.Errorf("a big sort: %v", err)
	}
}
