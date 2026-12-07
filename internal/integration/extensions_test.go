package integration

// M7-D06: PostgreSQL extensions (internal/pgext), the admin page's endpoint,
// and the restore of a base that holds vector side tables onto a server
// without pgvector.

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/backupops"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/pgext"
	"github.com/Delogon/deskdb/internal/testutil"
)

func init() {
	// The creation is recorded by the maintenance process, not by a request:
	// TestEnsureRecordsTheCreation (and internal/pgext's test) show it.
	auditedElsewhere[audit.ExtensionCreated] = "TestEnsureRecordsTheCreation"
	auditedElsewhere[audit.ExtensionUpdated] = "internal/pgext (an update needs two versions on the server)"
}

// superuser runs statements as the test server's superuser.
func (s *server) superuser(sql ...string) {
	s.t.Helper()
	c, err := db.Open(context.Background(), testutil.AdminURL(s.t, s.pool), 1)
	if err != nil {
		s.t.Fatal(err)
	}
	defer c.Close()
	for _, q := range sql {
		if _, err := c.Exec(context.Background(), q); err != nil {
			s.t.Fatalf("%s: %v", q, err)
		}
	}
}

// dropVector takes pgvector out of the test database, now and when the test ends.
func (s *server) dropVector() {
	s.t.Helper()
	drop := []string{
		`DROP EXTENSION IF EXISTS vector CASCADE`,
		`DROP SCHEMA IF EXISTS deskdb_ext CASCADE`,
		`DELETE FROM deskdb.instance_settings WHERE key LIKE 'extensions.%'`,
	}
	s.superuser(drop...)
	s.t.Cleanup(func() { s.superuser(drop...) })
}

func (s *server) vectorFiles() bool {
	s.t.Helper()
	return s.count(`SELECT count(*) FROM pg_available_extensions WHERE name = 'vector'`) == 1
}

// The admin page's endpoint says what the server has, and only to an admin.
func TestExtensionsEndpointShowsTheState(t *testing.T) {
	s := start(t)
	s.dropVector()
	ada, _ := s.admin()
	var got pgext.Extensions
	ada.ok(http.MethodGet, adminURL("extensions"), nil, &got)
	if len(got.Extensions) != 1 || got.Extensions[0].Name != "vector" {
		t.Fatalf("extensions = %+v", got)
	}
	in := got.Extensions[0]
	if s.vectorFiles() {
		// The maintenance job has not run in this test: available, not created.
		if in.State != "available" || in.Usable || in.Mode != "auto" {
			t.Fatalf("with the files on the server: %+v", in)
		}
	} else if in.State != "absent" || in.Problem != pgext.ProblemNotInstalled {
		t.Fatalf("without the files: %+v", in)
	}
	// What a database administrator needs is in the answer.
	if in.Problem == pgext.ProblemPending && !slices.Contains(in.SQL, "CREATE EXTENSION IF NOT EXISTS vector SCHEMA deskdb_ext;") {
		t.Fatalf("SQL = %q", in.SQL)
	}
}

// The creation by the owner role (here a superuser, as on a managed service's
// admin role or an image whose control file marks pgvector as trusted) is
// audited, and the application role can use the schema afterwards.
func TestEnsureRecordsTheCreation(t *testing.T) {
	s := start(t)
	if !s.vectorFiles() {
		t.Skip("the test server has no pgvector files")
	}
	s.dropVector()
	var avail string
	if err := s.pool.QueryRow(context.Background(), `SELECT default_version FROM pg_available_extensions WHERE name = 'vector'`).Scan(&avail); err != nil {
		t.Fatal(err)
	}
	c, err := db.Open(context.Background(), testutil.AdminURL(t, s.pool), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	svc := pgext.New(pgext.Options{DB: c, MinVersion: avail})
	if out, err := svc.Ensure(context.Background()); err != nil || out.Action != "created" {
		t.Fatalf("Ensure = %+v, %v", out, err)
	}
	if n := auditCount(s, audit.ExtensionCreated); n != 1 {
		t.Fatalf("extension.created events = %d", n)
	}
	var details string
	if err := s.pool.QueryRow(context.Background(), `SELECT details::text FROM deskdb.audit_events WHERE action = 'extension.created'`).Scan(&details); err != nil ||
		!strings.Contains(details, avail) || !strings.Contains(details, "deskdb_ext") {
		t.Fatalf("details = %s, %v", details, err)
	}
	if !svc.VectorReady() {
		in, _ := svc.Info(context.Background())
		t.Fatalf("not ready: %+v", in)
	}
}

// A base with a vector side table is backed up and restored. Onto a server
// where pgvector is created, the side table comes back with its rows; onto one
// without, the restore leaves it (and its index) out with a note, tells the hook
// that pauses the embedding fields, and everything else is restored.
func TestRestoreWithoutPgvectorLeavesSideTablesOut(t *testing.T) {
	s := start(t)
	if !s.vectorFiles() {
		t.Skip("the test server has no pgvector files")
	}
	s.dropVector()
	ctx := context.Background()
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Vectors")
	table := createTable(ada, base.ID, "Notes")
	recs := addRecords(ada, table, "alpha", "beta")
	schema, physical := s.physical(table.ID)

	// The hand-made side table of M7-D12's layout, with an index named after it.
	side := physical + "__emb_1"
	q := func(name string) string { return pgx.Identifier{schema, name}.Sanitize() }
	s.superuser(
		`CREATE SCHEMA deskdb_ext`, `CREATE EXTENSION vector SCHEMA deskdb_ext`,
		`GRANT USAGE ON SCHEMA deskdb_ext TO deskdb_app, deskdb_bases`,
	)
	for _, ddl := range []string{
		`CREATE TABLE ` + q(side) + ` (record_id uuid PRIMARY KEY REFERENCES ` + q(physical) + `(id) ON DELETE CASCADE,
			content_hash bytea, model text, embedded_at timestamptz, vec deskdb_ext.vector(3))`,
		`CREATE INDEX ` + pgx.Identifier{side + "_vec_idx"}.Sanitize() + ` ON ` + q(side) + ` USING hnsw (vec deskdb_ext.vector_cosine_ops)`,
	} {
		if err := db.ExecAsBases(ctx, s.pool, ddl); err != nil {
			t.Fatalf("%s: %v", ddl, err)
		}
	}
	for i, r := range recs {
		if _, err := s.pool.Exec(ctx, `INSERT INTO `+q(side)+` (record_id, model, vec) VALUES ($1, 'test', $2::deskdb_ext.vector)`,
			r.ID, []string{"[1,0,0]", "[0,1,0]"}[i]); err != nil {
			t.Fatal(err)
		}
	}
	path, _ := writeArchive(t, s.engine(t.TempDir()), backup.OneBase(base.ID))

	// 1. With pgvector on the target (this database), nothing is left out.
	var paused []string
	eng := s.engine(t.TempDir())
	eng.OnSideTablesSkipped = func(_ context.Context, _ pgx.Tx, schema string, tables []string) error {
		paused = append(paused, schema+"."+strings.Join(tables, ","))
		return nil
	}
	res, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{TargetSchema: "b_withvec"})
	if err != nil || len(res.SideTablesSkipped) != 0 || len(paused) != 0 {
		t.Fatalf("restore with pgvector: %+v, %v, paused %v", res, err, paused)
	}
	if n := s.count(`SELECT count(*) FROM ` + pgx.Identifier{"b_withvec", side}.Sanitize()); n != 2 {
		t.Fatalf("side table rows after the restore = %d, want 2", n)
	}

	// 2. Without it: the extension is taken out of the database (the side
	// table in the source loses its vector column with it; the archive has it).
	s.superuser(`DROP EXTENSION vector CASCADE`)
	res, err = eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{TargetSchema: "b_novec"})
	if err != nil {
		t.Fatalf("restore without pgvector: %v", err)
	}
	if want := []string{"b_novec." + side}; !slices.Equal(res.SideTablesSkipped, want) {
		t.Fatalf("SideTablesSkipped = %v, want %v", res.SideTablesSkipped, want)
	}
	if len(res.Notes) != 1 || !strings.Contains(res.Notes[0], "pgvector is not available") {
		t.Fatalf("notes = %q", res.Notes)
	}
	if want := []string{"b_novec." + side}; !slices.Equal(paused, want) {
		t.Fatalf("the hook was told %v, want %v", paused, want)
	}
	if n := s.count(`SELECT count(*) FROM ` + pgx.Identifier{"b_novec", physical}.Sanitize()); n != 2 {
		t.Fatalf("records after the restore = %d, want 2", n)
	}
	if s.count(`SELECT count(*) FROM pg_class WHERE relnamespace = 'b_novec'::regnamespace AND relname LIKE '%__emb_%'`) != 0 {
		t.Fatal("a side table or one of its indexes was restored without pgvector")
	}
}

// vectorInstance builds an instance whose one table has a vector side table
// with a row, pgvector created in deskdb_ext as DeskDB's maintenance process
// does, and returns the side table's schema and name.
func vectorInstance(t *testing.T, s *server) (ada *client, schema, physical, side string) {
	t.Helper()
	ctx := context.Background()
	s.dropVector()
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Vectors")
	table := createTable(ada, base.ID, "Notes")
	recs := addRecords(ada, table, "alpha")
	schema, physical = s.physical(table.ID)
	side = physical + "__emb_1"
	q := func(name string) string { return pgx.Identifier{schema, name}.Sanitize() }
	s.superuser(`CREATE SCHEMA deskdb_ext`, `CREATE EXTENSION vector SCHEMA deskdb_ext`,
		`GRANT USAGE ON SCHEMA deskdb_ext TO deskdb_app, deskdb_bases`)
	if err := db.ExecAsBases(ctx, s.pool, `CREATE TABLE `+q(side)+` (record_id uuid PRIMARY KEY REFERENCES `+q(physical)+`(id) ON DELETE CASCADE, vec deskdb_ext.vector(3))`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO `+q(side)+` VALUES ($1, '[1,2,3]')`, recs[0].ID); err != nil {
		t.Fatal(err)
	}
	return ada, schema, physical, side
}

// The same for a whole instance, restored by `deskdb restore` (the owner
// role, which may not create pgvector) onto a database without it. The dump's
// own entries for pgvector are never run (review C1): pg_restore would stop
// at CREATE EXTENSION.
func TestInstanceRestoreWithoutPgvectorLeavesSideTablesOut(t *testing.T) {
	s := start(t)
	if !s.vectorFiles() {
		t.Skip("the test server has no pgvector files")
	}
	ctx := context.Background()
	_, schema, physical, side := vectorInstance(t, s)
	path, _ := writeArchive(t, s.engine(t.TempDir()), backup.Instance())

	scratch := restoreTarget(t, "d06")
	scratchURL := scratch.Config().ConnString()
	scratch.Close() // a restore refuses a database that another pool of this process has open
	target := testutil.OwnerPoolOn(t, scratchURL)
	eng := &backup.Engine{Pool: target, Tools: toolsFor(target), DataDir: t.TempDir()}
	var paused []string
	eng.OnSideTablesSkipped = func(_ context.Context, _ pgx.Tx, schema string, tables []string) error {
		paused = append(paused, schema+"."+strings.Join(tables, ","))
		return nil
	}
	res, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{})
	if err != nil {
		t.Fatalf("restore onto a server without pgvector: %v", err)
	}
	if want := []string{schema + "." + side}; !slices.Equal(res.SideTablesSkipped, want) || !slices.Equal(paused, want) {
		t.Fatalf("SideTablesSkipped = %v, hook %v, want %v", res.SideTablesSkipped, paused, want)
	}
	q := func(name string) string { return pgx.Identifier{schema, name}.Sanitize() }
	var records, sides int
	var ext bool
	if err := target.QueryRow(ctx, `SELECT (SELECT count(*) FROM `+q(physical)+`),
		(SELECT count(*) FROM pg_class WHERE relnamespace = $1::regnamespace AND relname LIKE '%__emb_%'),
		EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'vector')`, schema).Scan(&records, &sides, &ext); err != nil || records != 1 || sides != 0 || ext {
		t.Fatalf("records %d, side objects %d, pgvector %v: %v", records, sides, ext, err)
	}
}

// A restore by a role that may create pgvector (a superuser here, as on a
// managed service's admin role) creates it first and restores the side
// tables with their rows, though the dump's CREATE EXTENSION is not run.
func TestInstanceRestoreCreatesPgvectorWhereItMay(t *testing.T) {
	s := start(t)
	if !s.vectorFiles() {
		t.Skip("the test server has no pgvector files")
	}
	ctx := context.Background()
	_, schema, _, side := vectorInstance(t, s)
	path, _ := writeArchive(t, s.engine(t.TempDir()), backup.Instance())

	target := restoreTarget(t, "d06su")
	eng := &backup.Engine{Pool: target, Tools: toolsFor(target), DataDir: t.TempDir()}
	res, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{})
	if err != nil || len(res.SideTablesSkipped) != 0 {
		t.Fatalf("restore: %+v, %v", res, err)
	}
	var rows int
	var extSchema string
	if err := target.QueryRow(ctx, `SELECT (SELECT count(*) FROM `+pgx.Identifier{schema, side}.Sanitize()+`),
		(SELECT n.nspname FROM pg_extension x JOIN pg_namespace n ON n.oid = x.extnamespace WHERE x.extname = 'vector')`).Scan(&rows, &extSchema); err != nil || rows != 1 || extSchema != "deskdb_ext" {
		t.Fatalf("side table rows %d, pgvector in %q: %v", rows, extSchema, err)
	}
}

// The weekly restore drill restores an instance that uses pgvector. The
// scratch database is new (no pgvector); when the owner may not create it
// there, the side tables are left out and the success says "vectors not
// verified", and the drill does not fail on CREATE EXTENSION (review C1).
func TestTheDrillRestoresAnInstanceWithVectors(t *testing.T) {
	s := startConfigured(t, withDataDir(t))
	if !s.vectorFiles() {
		t.Skip("the test server has no pgvector files")
	}
	ada, schema, _, side := vectorInstance(t, s)
	scratchTemplate(s)
	saveBackupSettings(ada, map[string]any{"encryption": "recovery_key"}).wantStatus(http.StatusOK)
	backupAndWait(t, s, ada)
	d, err := s.app.Backups.RunDrill(context.Background())
	if err != nil || d.Status != backupops.DrillSucceeded {
		t.Fatalf("drill: %+v %v", d, err)
	}
	var ownerMay bool
	c, err := db.Connect(context.Background(), testutil.OwnerURL(t, s.pool))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(context.Background()) }()
	if err := c.QueryRow(context.Background(), `SELECT rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&ownerMay); err != nil {
		t.Fatal(err)
	}
	if ownerMay {
		if d.Reason != "" {
			t.Fatalf("the owner may create pgvector, but: %q", d.Reason)
		}
	} else if !strings.Contains(d.Reason, "Vectors not verified") || !strings.Contains(d.Reason, schema+"."+side) {
		t.Fatalf("reason = %q", d.Reason)
	}
}
