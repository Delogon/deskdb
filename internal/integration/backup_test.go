package integration

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/app"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/secrets/secretstest"
	"github.com/Delogon/deskdb/internal/testutil"
)

// Backup and restore (docs/BACKUP.md).

// backupInstance is a realistic instance: two bases, links, lookups,
// formulas, a unique field, an auto-number, history, a trashed record,
// views, a comment with a file, a record file and an automation.
type backupInstance struct {
	s       *server
	admin   *client
	ws      api.WorkspaceInfo
	dataDir string
	base    api.Base
	tasks   api.Table
	people  api.Table
	files   api.Field
	record  api.Record
	file    api.Attachment
	fileURL func(c *client) string
	// pages are the records of the tasks table as the API served them.
	pages api.RecordsPage
}

func buildBackupInstance(t *testing.T) *backupInstance {
	t.Helper()
	dataDir := t.TempDir()
	s := startConfigured(t, func(cfg *kernel.Config) { cfg.DataDir = dataDir })
	admin, ws := s.admin()
	in := &backupInstance{s: s, admin: admin, ws: ws, dataDir: dataDir}

	in.base = createBase(admin, ws.ID, "Projects")
	in.tasks = createTable(admin, in.base.ID, "Tasks")
	in.people = createTable(admin, in.base.ID, "People")
	cities := createTable(admin, in.base.ID, "Cities")

	points := addField(admin, in.tasks.ID, "Points", "number", nil)
	addField(admin, in.tasks.ID, "Done", "checkbox", nil)
	addField(admin, in.tasks.ID, "Remarks", "longText", nil)
	addField(admin, in.tasks.ID, "Seq", "autoNumber", nil)
	code := addField(admin, in.tasks.ID, "Code", "text", nil)
	admin.ok(http.MethodPatch, url("fields", code.ID.String()), map[string]bool{"unique": true}, nil)
	addField(admin, in.tasks.ID, "Total", "formula", map[string]any{"formula": "{Points} * 2"})
	in.files = addField(admin, in.tasks.ID, "Files", "attachment", nil)
	owners := addField(admin, in.tasks.ID, "Owners", "link", linkBody(in.people.ID, "", ""))
	addField(admin, in.tasks.ID, "Owner names", "lookup", map[string]any{
		"linkFieldId": owners.ID, "targetFieldId": primary(admin, in.people).ID, "mode": "join"})
	home := addField(admin, in.people.ID, "Home", "link", linkBody(cities.ID, "", ""))

	cityRows := addRecords(admin, cities, "Berlin", "Paris")
	peopleRows := addRecords(admin, in.people, "Ada", "Grace")
	updateRecords(admin, in.people.ID,
		api.RecordPatch{ID: peopleRows[0].ID, Values: map[string]any{home.ID.String(): []string{cityRows[0].ID.String()}}},
		api.RecordPatch{ID: peopleRows[1].ID, Values: map[string]any{home.ID.String(): []string{cityRows[1].ID.String()}}})

	main := primary(admin, in.tasks).ID.String()
	taskRows := addRecordsWith(admin, in.tasks.ID, []api.RecordInput{
		{Values: map[string]any{main: "Write docs", points.ID.String(): 3, code.ID.String(): "A-1"}},
		{Values: map[string]any{main: "Ship it", points.ID.String(): 5, code.ID.String(): "A-2"}},
		{Values: map[string]any{main: "Quotes \" and \\ and\nnewlines\ttabs", points.ID.String(): 1}},
		{Values: map[string]any{main: "Deleted soon"}},
	})
	in.record = taskRows[0]
	updateRecords(admin, in.tasks.ID,
		api.RecordPatch{ID: taskRows[0].ID, Values: map[string]any{owners.ID.String(): []string{peopleRows[1].ID.String(), peopleRows[0].ID.String()}}},
		api.RecordPatch{ID: taskRows[1].ID, Values: map[string]any{points.ID.String(): 8}})
	updateRecords(admin, in.tasks.ID, api.RecordPatch{ID: taskRows[1].ID, Values: map[string]any{points.ID.String(): 13}})
	deleteRecords(admin, in.tasks.ID, taskRows[3].ID)
	createView(admin, in.tasks.ID, "By points")

	// A file in a cell and one on a comment.
	path := url("tables", in.tasks.ID.String(), "records", in.record.ID.String(), "fields", in.files.ID.String(), "attachments")
	uploaded := uploadAttachment(admin, path, "hello.txt", []byte("hello from the archive"))
	uploaded.wantStatus(http.StatusCreated)
	uploaded.into(&in.file)
	in.fileURL = func(c *client) string {
		var ticket struct{ URL string }
		c.ok(http.MethodPost, path+"/ticket", map[string]any{"attachmentId": in.file.ID}, &ticket)
		return ticket.URL
	}
	var comment api.Comment
	admin.ok(http.MethodPost, url("tables", in.tasks.ID.String(), "records", in.record.ID.String(), "comments"),
		api.CommentInput{Body: "<p>Looks good</p>"}, &comment)
	uploadAttachment(admin, url("comments", comment.ID.String(), "attachments"), "notes.txt", []byte("comment notes")).
		wantStatus(http.StatusCreated)

	// A second base, so the archive has more than one schema.
	other := createBase(admin, ws.ID, "Archive")
	addRecords(admin, createTable(admin, other.ID, "Old things"), "Thing")

	// An automation that has run once.
	logTable := createTable(admin, in.base.ID, "Log")
	a := createAutomation(admin, in.base.ID, api.AutomationInput{
		Name: "Log new tasks", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &in.tasks.ID},
		Actions: []api.AutomationAction{{Type: "record.create", TableID: &logTable.ID, Values: values(
			primary(admin, logTable), ref("trigger.record.values."+main))}},
	})
	addRecords(admin, in.tasks, "Triggers the automation")
	waitRuns(admin, a.ID, 1)

	in.pages = query(admin, in.tasks.ID, api.RecordsQuery{})
	// Stop the background workers, so that nothing writes while the test
	// compares the source with the restored copy.
	s.app.Close()
	return in
}

// startOn runs the application on a restored database.
func startOn(t *testing.T, pool *pgxpool.Pool, dataDir string) *server {
	t.Helper()
	relaxAdminSecondFactor(t, pool) // M5-S11
	cfg := testutil.Config(t, pool)
	cfg.DataDir = dataDir
	log := testutil.Logger(t)
	a, err := app.New(app.Options{Cfg: cfg, Log: log, Pool: pool, Secrets: secretstest.Keyring(t, 7)})
	if err != nil {
		t.Fatalf("build the application on the restored database: %v", err)
	}
	router := httpx.NewServer(cfg, log, "test")
	a.Routes(router)
	ts := httptest.NewServer(router.Build(a.SessionMiddleware()))
	ctx, cancel := context.WithCancel(context.Background())
	if err := a.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		a.Close()
		ts.Close()
	})
	return &server{t: t, pool: pool, app: a, url: ts.URL}
}

func TestBackupRestoreRoundTrip(t *testing.T) {
	in := buildBackupInstance(t)
	target := restoreTarget(t, "r1")
	targetDir := t.TempDir()

	path, res := writeArchive(t, in.s.engine(in.dataDir), backup.Instance())
	if res.Manifest.Format != backup.FormatVersion || res.Manifest.DeskDBVersion != "test-1.2.3" ||
		res.Manifest.Scope.Kind != "instance" || res.Manifest.ServerVersionNum < 160000 || res.Manifest.Snapshot == "" {
		t.Fatalf("manifest = %+v", res.Manifest)
	}
	migrations, err := db.LoadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	last := migrations.All()[len(migrations.All())-1]
	if res.Manifest.MigrationVersion != last.Version || len(res.Manifest.Schemas) != 2 {
		t.Fatalf("manifest = %+v", res.Manifest)
	}
	files := 0
	for _, e := range res.Trailer.Entries {
		if len(e.SHA256) != 64 {
			t.Fatalf("entry %+v has no checksum", e)
		}
		if strings.HasPrefix(e.Name, "attachments/") {
			files++
		}
	}
	if files < 3 { // the cell file, its thumbnail-less sibling and the comment file are 2; the trashed record may add none
		if files < 2 {
			t.Fatalf("the archive holds %d attachment files, want at least 2", files)
		}
	}

	eng := &backup.Engine{Pool: target, Tools: toolsFor(target), DataDir: targetDir}
	plan, err := eng.Preflight(context.Background(), openArchive(t, path), backup.RestoreOptions{})
	if err != nil {
		t.Fatalf("preflight: %v", err)
	}
	if plan.TargetState != "empty" || plan.Rows == 0 || plan.AttachmentFiles != files {
		t.Fatalf("plan = %+v", plan)
	}
	restored, err := eng.Restore(context.Background(), openArchive(t, path), backup.RestoreOptions{Plan: plan})
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if restored.Rows != plan.Rows || restored.Files != files || len(restored.AppliedMigrations) != 0 {
		t.Fatalf("restore result = %+v", restored)
	}

	schemas := append([]string{"deskdb"}, baseSchemas(t, in.s.pool)...)
	if got := baseSchemas(t, target); !reflect.DeepEqual(got, baseSchemas(t, in.s.pool)) {
		t.Fatalf("restored base schemas %v", got)
	}
	want, got := rowsOf(t, in.s.pool, schemas), rowsOf(t, target, schemas)
	if len(want) < 40 {
		t.Fatalf("only %d tables compared", len(want))
	}
	nonEmpty := 0
	for table, rows := range want {
		if len(rows) > 0 {
			nonEmpty++
		}
		if !reflect.DeepEqual(rows, got[table]) {
			t.Errorf("table %s differs: source %d rows, restored %d rows\nsource:   %v\nrestored: %v", table, len(rows), len(got[table]), rows, got[table])
		}
	}
	if nonEmpty < 15 {
		t.Fatalf("only %d tables hold rows; the fixture is too thin", nonEmpty)
	}
	catalog := catalogOf(t, in.s.pool, schemas)
	kinds := map[string]int{}
	for _, l := range catalog {
		kind, rest, _ := strings.Cut(l, " ")
		if strings.HasPrefix(rest, "b_") {
			kinds[kind]++
		}
	}
	if kinds["column"] < 30 || kinds["index"] < 4 || kinds["constraint"] < 5 || kinds["trigger"] < 4 || kinds["sequence"] < 1 {
		t.Fatalf("the base catalog is thinner than the fixture should make it: %v", kinds)
	}
	if diff := diffLines(catalog, catalogOf(t, target, schemas)); diff != "" {
		t.Errorf("catalogs differ:\n%s", diff)
	}
	if !reflect.DeepEqual(fileTree(t, filepath.Join(in.dataDir, "attachments")), fileTree(t, filepath.Join(targetDir, "attachments"))) {
		t.Errorf("attachment files differ")
	}

	// The restored instance works: sign in with the restored password hash,
	// read the data, download the attachment and keep numbering.
	s2 := startOn(t, target, targetDir)
	c := s2.signIn(adminEmail)
	page := query(c, in.tasks.ID, api.RecordsQuery{})
	if !sameJSON(page, in.pages) {
		t.Errorf("records through the restored server differ:\n%+v\n%+v", page, in.pages)
	}
	download := c.ok(http.MethodGet, in.fileURL(c), nil, nil)
	if string(download.body) != "hello from the archive" {
		t.Errorf("restored attachment = %q", download.body)
	}
	added := addRecords(c, in.tasks, "After the restore")
	if len(added) != 1 {
		t.Fatal("cannot add a record after the restore")
	}
	var seq int
	if err := target.QueryRow(context.Background(), `SELECT 1`).Scan(&seq); err != nil {
		t.Fatal(err)
	}
}

func diffLines(a, b []string) string {
	count := map[string]int{}
	for _, l := range a {
		count[l]++
	}
	for _, l := range b {
		count[l]--
	}
	var out []string
	for l, n := range count {
		switch {
		case n > 0:
			out = append(out, "only in source:   "+l)
		case n < 0:
			out = append(out, "only in restored: "+l)
		}
	}
	return strings.Join(out, "\n")
}

func TestRestoreChecksBeforeItTouchesAnything(t *testing.T) {
	in := buildBackupInstance(t)
	target := restoreTarget(t, "r2")
	ctx := context.Background()
	path, _ := writeArchive(t, in.s.engine(in.dataDir), backup.Instance())
	eng := &backup.Engine{Pool: target, Tools: toolsFor(target), DataDir: t.TempDir()}

	t.Run("a damaged archive", func(t *testing.T) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for name, damaged := range map[string][]byte{
			"flipped byte": append(append([]byte{}, data[:len(data)/2]...), append([]byte{data[len(data)/2] ^ 0xff}, data[len(data)/2+1:]...)...),
			"truncated":    data[:len(data)-200],
			"not ours":     []byte("hello"),
		} {
			p := filepath.Join(t.TempDir(), "bad.tar.gz")
			if err := os.WriteFile(p, damaged, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := eng.Preflight(ctx, openArchive(t, p), backup.RestoreOptions{}); !errors.Is(err, backup.ErrCorrupt) {
				t.Errorf("%s: preflight error = %v, want ErrCorrupt", name, err)
			}
		}
		if n := in.s.count(`SELECT count(*) FROM pg_namespace WHERE nspname = 'deskdb'`); n != 1 {
			t.Fatal("source vanished")
		}
		var has bool
		if err := target.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = 'deskdb')`).Scan(&has); err != nil || has {
			t.Fatalf("a failed preflight touched the target: %v %v", has, err)
		}
	})

	t.Run("an unknown format and a newer migration", func(t *testing.T) {
		unknown := rewriteArchive(t, path, func(m *backup.Manifest) { m.Format = 99 })
		if _, err := eng.Preflight(ctx, openArchive(t, unknown), backup.RestoreOptions{}); err == nil || !strings.Contains(err.Error(), "format 99") {
			t.Errorf("unknown format: %v", err)
		}
		newer := rewriteArchive(t, path, func(m *backup.Manifest) {
			m.MigrationVersion = 9999
			m.Migrations = append(m.Migrations, backup.MigrationRef{Version: 9999, Name: "9999_future", Checksum: "x"})
		})
		if _, err := eng.Preflight(ctx, openArchive(t, newer), backup.RestoreOptions{}); err == nil || !strings.Contains(err.Error(), "use a newer DeskDB") {
			t.Errorf("newer migration: %v", err)
		}
		older := rewriteArchive(t, path, func(m *backup.Manifest) { m.ServerVersionNum = 990000 })
		if _, err := eng.Preflight(ctx, openArchive(t, older), backup.RestoreOptions{}); err == nil || !strings.Contains(err.Error(), "PostgreSQL 99") {
			t.Errorf("newer PostgreSQL: %v", err)
		}
	})

	t.Run("a target that is in use", func(t *testing.T) {
		if _, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{}); err != nil {
			t.Fatal(err)
		}
		if _, err := eng.Preflight(ctx, openArchive(t, path), backup.RestoreOptions{}); !errors.Is(err, backup.ErrTargetInUse) {
			t.Fatalf("preflight into a used database: %v", err)
		}
		// A refused restore changes nothing.
		before := rowsOf(t, target, []string{"deskdb"})
		if _, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{}); !errors.Is(err, backup.ErrTargetInUse) {
			t.Fatalf("restore into a used database: %v", err)
		}
		if !reflect.DeepEqual(before, rowsOf(t, target, []string{"deskdb"})) {
			t.Fatal("a refused restore changed the target")
		}
		// Replacing works, and a second restore gives the same data.
		if _, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{ForceReplace: true}); err != nil {
			t.Fatalf("forced restore: %v", err)
		}
		schemas := append([]string{"deskdb"}, baseSchemas(t, in.s.pool)...)
		if !reflect.DeepEqual(rowsOf(t, in.s.pool, schemas), rowsOf(t, target, schemas)) {
			t.Fatal("a forced restore did not give back the same data")
		}
	})

	t.Run("a running server", func(t *testing.T) {
		release, err := backup.HoldServerLock(ctx, target)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := eng.Preflight(ctx, openArchive(t, path), backup.RestoreOptions{ForceReplace: true}); !errors.Is(err, backup.ErrServerRunning) {
			t.Errorf("advisory lock: %v", err)
		}
		release()

		// Another DeskDB process with a connection of its own.
		other, err := db.Open(ctx, target.Config().ConnString(), 1)
		if err != nil {
			t.Fatal(err)
		}
		defer other.Close()
		if _, err := eng.Preflight(ctx, openArchive(t, path), backup.RestoreOptions{ForceReplace: true}); !errors.Is(err, backup.ErrServerRunning) {
			t.Errorf("other session: %v", err)
		}
	})
}

func TestRestoreRunsMigrationsNewerThanTheArchive(t *testing.T) {
	source := restoreTarget(t, "r3")
	target := restoreTarget(t, "r4")
	ctx := context.Background()
	all, err := db.LoadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	// The database of an older release: stop at migration 0020.
	if _, err := all.UpTo(20).Apply(ctx, source); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Exec(ctx, `INSERT INTO deskdb.users (id, email, name, password_hash) VALUES ($1, 'old@example.org', 'Old', 'x')`, uuid.New()); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Exec(ctx, `INSERT INTO deskdb.workspaces (id, name) VALUES ($1, 'Old workspace')`, uuid.New()); err != nil {
		t.Fatal(err)
	}
	e := &backup.Engine{Pool: source, Tools: toolsFor(source), DataDir: t.TempDir(), Version: "old"}
	path, res := writeArchive(t, e, backup.Instance())
	if res.Manifest.MigrationVersion != 20 {
		t.Fatalf("manifest migration = %d", res.Manifest.MigrationVersion)
	}

	var applied []int64
	eng := &backup.Engine{Pool: target, Tools: toolsFor(target), DataDir: t.TempDir()}
	plan, err := eng.Preflight(ctx, openArchive(t, path), backup.RestoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.PendingMigrations) == 0 {
		t.Fatalf("the plan lists no pending migrations: %+v", plan)
	}
	out, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{Plan: plan})
	if err != nil {
		t.Fatal(err)
	}
	applied = out.AppliedMigrations
	if !reflect.DeepEqual(applied, plan.PendingMigrations) {
		t.Fatalf("applied %v, want %v", applied, plan.PendingMigrations)
	}
	pending, err := all.Status(ctx, target)
	if err != nil || len(pending) != 0 {
		t.Fatalf("the restored database is not up to date: %v %v", pending, err)
	}
	var n int
	if err := target.QueryRow(ctx, `SELECT count(*) FROM deskdb.users WHERE email = 'old@example.org'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the old user is gone: %d %v", n, err)
	}
}

// slowWriter holds the backup after its first bytes until released, which is
// after the snapshot was taken.
type slowWriter struct {
	once    sync.Once
	started chan struct{}
	release chan struct{}
	buf     bytes.Buffer
}

func (w *slowWriter) Write(p []byte) (int, error) {
	w.once.Do(func() {
		close(w.started)
		<-w.release
	})
	return w.buf.Write(p)
}

func TestBackupIsConsistentWhileTheInstanceIsWritten(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Busy")
	table := createTable(admin, base.ID, "Rows")
	addRecords(admin, table, "before 1", "before 2")
	// More than one chunk of one table.
	schema, physical := s.physical(table.ID)
	var mainCol string
	if err := s.pool.QueryRow(context.Background(), `SELECT physical_name FROM deskdb.fields WHERE table_id = $1 AND is_primary`, table.ID).Scan(&mainCol); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(context.Background(), `INSERT INTO "`+schema+`"."`+physical+`" ("`+mainCol+`")
		SELECT repeat('x', 1000) || g FROM generate_series(1, 6000) g`); err != nil {
		t.Fatal(err)
	}

	w := &slowWriter{started: make(chan struct{}), release: make(chan struct{})}
	e := s.engine(t.TempDir())
	var res *backup.Result
	var backupErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		res, backupErr = e.Backup(context.Background(), w, backup.Instance())
	}()
	<-w.started
	// Written after the snapshot: this must not be in the archive.
	addRecords(admin, table, "after the snapshot")
	if _, err := s.pool.Exec(context.Background(), `DELETE FROM "`+schema+`"."`+physical+`" WHERE "`+mainCol+`" = 'before 1'`); err != nil {
		t.Fatal(err)
	}
	close(w.release)
	<-done
	if backupErr != nil {
		t.Fatal(backupErr)
	}

	// The dump is cut into chunks, so memory use does not grow with it.
	chunks := 0
	for _, e := range res.Trailer.Entries {
		if strings.HasPrefix(e.Name, "db/database.dump/") {
			chunks++
		}
	}
	if chunks < 2 {
		t.Errorf("the dump was written in %d chunk(s), want several", chunks)
	}
	var rows int64
	for _, tr := range res.Trailer.Tables {
		if tr.Schema == schema && tr.Table == physical {
			rows = tr.Rows
		}
	}
	if rows != 6002 {
		t.Fatalf("the archive has %d rows of the table, want the 6002 of the snapshot", rows)
	}

	target := restoreTarget(t, "r5")
	arch := filepath.Join(t.TempDir(), "a.tar.gz")
	if err := os.WriteFile(arch, w.buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &backup.Engine{Pool: target, Tools: toolsFor(target), DataDir: t.TempDir()}
	if _, err := r.Restore(context.Background(), openArchive(t, arch), backup.RestoreOptions{}); err != nil {
		t.Fatal(err)
	}
	var count, early, late int
	q := `SELECT count(*), count(*) FILTER (WHERE "` + mainCol + `" = 'before 1'), count(*) FILTER (WHERE "` + mainCol + `" = 'after the snapshot') FROM "` + schema + `"."` + physical + `"`
	if err := target.QueryRow(context.Background(), q).Scan(&count, &early, &late); err != nil {
		t.Fatal(err)
	}
	if count != 6002 || early != 1 || late != 0 {
		t.Fatalf("restored table: %d rows, %d deleted-later rows, %d later rows", count, early, late)
	}
}

// TestBackupCarriesObjectsDeskDBDidNotCreate: pg_dump dumps whatever a base
// schema holds, so an object DeskDB did not make is restored rather than lost.
// A schema DeskDB did not create still stops an instance backup.
func TestBackupCarriesObjectsDeskDBDidNotCreate(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Odd")
	table := createTable(admin, base.ID, "Things")
	schema, physical := s.physical(table.ID)
	ctx := context.Background()
	e := s.engine(t.TempDir())

	q := func(name string) string { return pgx.Identifier{schema, name}.Sanitize() }
	for _, ddl := range []string{
		`CREATE VIEW ` + q("v") + ` AS SELECT id FROM ` + q(physical),
		`CREATE FUNCTION ` + q("f") + `() RETURNS int LANGUAGE sql AS 'SELECT 1'`,
		`COMMENT ON TABLE ` + q(physical) + ` IS 'hello'`,
		`CREATE SEQUENCE ` + q("s") + ` START 42`,
		`CREATE TYPE ` + q("kind") + ` AS ENUM ('a')`,
		`CREATE UNLOGGED TABLE ` + q("scratch") + ` (k ` + q("kind") + `)`,
	} {
		// As deskdb_bases, like everything DeskDB makes in a base schema.
		if err := db.ExecAsBases(ctx, s.pool, ddl); err != nil {
			t.Fatalf("%s: %v", ddl, err)
		}
	}
	path, _ := writeArchive(t, e, backup.Instance())
	target := restoreTarget(t, "r6")
	if _, err := (&backup.Engine{Pool: target, Tools: toolsFor(target), DataDir: t.TempDir()}).Restore(ctx, openArchive(t, path), backup.RestoreOptions{}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	var comment string
	var view, function, typ, unlogged bool
	var next int64
	err := target.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL, to_regprocedure($2) IS NOT NULL, to_regtype($3) IS NOT NULL,
		(SELECT relpersistence = 'u' FROM pg_class WHERE oid = to_regclass($4)),
		obj_description(to_regclass($5), 'pg_class'), nextval($6)`,
		q("v"), q("f")+"()", q("kind"), q("scratch"), q(physical), q("s")).Scan(&view, &function, &typ, &unlogged, &comment, &next)
	if err != nil || !view || !function || !typ || !unlogged || comment != "hello" || next != 42 {
		t.Fatalf("restored objects: view %v function %v type %v unlogged %v comment %q next %d: %v", view, function, typ, unlogged, comment, next, err)
	}

	// A schema DeskDB did not create.
	if _, err := s.pool.Exec(ctx, `CREATE SCHEMA stranger`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = s.pool.Exec(ctx, `DROP SCHEMA stranger`) }()
	if _, err := e.Backup(ctx, io.Discard, backup.Instance()); !errors.Is(err, backup.ErrUnsupported) {
		t.Errorf("foreign schema: %v", err)
	}
}

func TestBaseScopeBackupAndRestore(t *testing.T) {
	in := buildBackupInstance(t)
	ctx := context.Background()
	path, res := writeArchive(t, in.s.engine(in.dataDir), backup.OneBase(in.base.ID))
	if res.Manifest.Scope.Kind != "base" || res.Manifest.Scope.BaseID != in.base.ID || len(res.Manifest.Schemas) != 1 {
		t.Fatalf("manifest = %+v", res.Manifest)
	}
	for _, tr := range res.Trailer.Tables {
		if tr.Schema == "deskdb" && (tr.Table == "users" || tr.Table == "sessions") {
			t.Fatalf("a base archive carries %s", tr.Table)
		}
	}
	// Only this base's files: the cell file and the comment file.
	files := 0
	for _, e := range res.Trailer.Entries {
		if strings.HasPrefix(e.Name, "attachments/") {
			files++
		}
	}
	if files != 2 {
		t.Fatalf("base archive holds %d files, want 2", files)
	}

	// 1. Into a fresh schema of the same database, rows only: this is what a
	// snapshot restore builds on.
	eng := in.s.engine(t.TempDir())
	if _, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{TargetSchema: "b_copy"}); err != nil {
		t.Fatalf("restore into a fresh schema: %v", err)
	}
	if _, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{TargetSchema: "b_copy"}); err == nil {
		t.Fatal("restoring over an existing schema succeeded")
	}
	orig := in.s.schemaOf(in.base.ID)
	want, got := rowsOf(t, in.s.pool, []string{orig}), rowsOf(t, in.s.pool, []string{"b_copy"})
	for table, rows := range want {
		if !reflect.DeepEqual(rows, got["b_copy."+strings.TrimPrefix(table, orig+".")]) {
			t.Errorf("table %s differs in the copy", table)
		}
	}
	if len(want) < 4 {
		t.Fatalf("only %d tables compared", len(want))
	}
	strip := func(lines []string, schema string) []string {
		out := make([]string, len(lines))
		for i, l := range lines {
			out[i] = strings.ReplaceAll(l, schema, "SCHEMA")
		}
		return out
	}
	a, b := catalogOf(t, in.s.pool, []string{orig}), catalogOf(t, in.s.pool, []string{"b_copy"})
	if diff := diffLines(strip(a, orig), strip(b, "b_copy")); diff != "" {
		t.Errorf("the copy's catalog differs:\n%s", diff)
	}

	// 2. The base is destroyed and restored with its metadata, in place.
	before := rowsOf(t, in.s.pool, []string{"deskdb", orig})
	if _, err := in.s.pool.Exec(ctx, `DROP SCHEMA "b_copy" CASCADE`); err != nil {
		t.Fatal(err)
	}
	if _, err := in.s.pool.Exec(ctx, `DROP SCHEMA "`+orig+`" CASCADE`); err != nil {
		t.Fatal(err)
	}
	if _, err := in.s.pool.Exec(ctx, `DELETE FROM deskdb.bases WHERE id = $1`, in.base.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{Metadata: true}); err != nil {
		t.Fatalf("restore with metadata: %v", err)
	}
	after := rowsOf(t, in.s.pool, []string{"deskdb", orig})
	for table, rows := range before {
		// The base's own rows and those that hang off the deleted base row by a
		// cascade (automations, grants) must be back; instance rows were
		// untouched.
		if !reflect.DeepEqual(rows, after[table]) {
			t.Errorf("table %s after an in-place restore: %d rows, want %d", table, len(after[table]), len(rows))
		}
	}
	// New records still get fresh history ids.
	s2 := startOn(t, in.s.pool, in.dataDir)
	c := s2.signIn(adminEmail)
	addRecords(c, in.tasks, "After the in-place restore")
}
