package pgext_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/pgext"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/testutil"
)

// fixture is a database with the three roles and, as a superuser, the means to
// put the extension in and take it out again.
type fixture struct {
	app, owner, super *pgxpool.Pool
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	app := testutil.DB(t)
	super, err := db.Open(context.Background(), testutil.AdminURL(t, app), 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(super.Close)
	f := fixture{app: app, owner: testutil.OwnerPool(t, app), super: super}
	f.reset(t)
	t.Cleanup(func() { f.reset(t) })
	return f
}

func (f fixture) reset(t *testing.T) {
	t.Helper()
	for _, q := range []string{
		`DROP EXTENSION IF EXISTS vector CASCADE`,
		`DROP SCHEMA IF EXISTS deskdb_ext CASCADE`,
		`DELETE FROM deskdb.instance_settings WHERE key LIKE 'extensions.%'`,
	} {
		if _, err := f.super.Exec(context.Background(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// availableVersion is the pgvector version the test server has, or "" (the
// default CI job runs on a server without it, which keeps the absent path
// tested).
func availableVersion(t *testing.T, f fixture) string {
	t.Helper()
	var v *string
	if err := f.super.QueryRow(context.Background(),
		`SELECT default_version FROM pg_available_extensions WHERE name = 'vector'`).Scan(&v); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ""
		}
		t.Fatal(err)
	}
	if v == nil {
		return ""
	}
	return *v
}

func auto(context.Context) string { return "auto" }

func service(pool *pgxpool.Pool, o pgext.Options) *pgext.Service {
	o.DB = pool
	if o.Mode == nil {
		o.Mode = auto
	}
	return pgext.New(o)
}

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"0.8.0", "0.8.0", 0}, {"0.8.7", "0.8.0", 1}, {"0.6.0", "0.8.0", -1}, {"0.10.0", "0.9.9", 1},
		{"1.0", "1.0.0", 0}, {"0.8.0-dev", "0.8.0", 0}, {"v0.8.1", "0.8.0", 1},
	} {
		if got := pgext.CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

// An extension the server does not have is absent: nothing is created, the
// answer says what to install, and the extension is not ready.
func TestAbsentExtension(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	svc := service(f.owner, pgext.Options{Extension: "deskdb_no_such_extension"})

	if st, v := svc.State(ctx, "deskdb_no_such_extension"); st != pgext.Absent || v != "" {
		t.Fatalf("State = %v %q, want absent", st, v)
	}
	in, err := svc.Refresh(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if in.State != "absent" || in.Problem != pgext.ProblemNotInstalled || in.Usable || svc.VectorReady() {
		t.Fatalf("info = %+v", in)
	}
	out, err := svc.Ensure(ctx)
	if err != nil || out.Action != "skipped" {
		t.Fatalf("Ensure = %+v, %v; want skipped", out, err)
	}
}

// Where the server has the files, the extension is "available" until the
// owner role creates it; then it is ready, in deskdb_ext, with the schema
// right given to the application role, and the creation is audited once.
func TestEnsureCreatesTheExtension(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	avail := availableVersion(t, f)
	if avail == "" {
		t.Skip("the test server has no pgvector files")
	}
	// The minimum is the server's own version, so that this runs against the
	// old package on a development machine as well as the current one in CI.
	svc := service(f.super, pgext.Options{MinVersion: avail})

	if st, v := svc.State(ctx, pgext.Vector); st != pgext.Available || v != avail {
		t.Fatalf("before: State = %v %q, want available %s", st, v, avail)
	}
	in, _ := svc.Refresh(ctx)
	if in.Problem != pgext.ProblemPending || svc.VectorReady() || len(in.SQL) != 3 {
		t.Fatalf("before: info = %+v", in)
	}

	out, err := svc.Ensure(ctx)
	if err != nil || out.Action != "created" {
		t.Fatalf("Ensure = %+v, %v; want created", out, err)
	}
	if st, v := svc.State(ctx, pgext.Vector); st != pgext.Ready || v != avail {
		t.Fatalf("after: State = %v %q", st, v)
	}
	if !svc.VectorReady() {
		in, _ := svc.Info(ctx)
		t.Fatalf("not ready after creation: %+v", in)
	}
	var schema string
	if err := f.super.QueryRow(ctx, `SELECT n.nspname FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'vector'`).Scan(&schema); err != nil || schema != "deskdb_ext" {
		t.Fatalf("schema = %q, %v", schema, err)
	}
	// The application role can use the types, schema-qualified.
	var dims int
	if err := f.app.QueryRow(ctx, `SELECT vector_dims('[1,2,3]'::deskdb_ext.vector)`).Scan(&dims); err != nil {
		// vector_dims lives in the schema too: qualify it.
		if err := f.app.QueryRow(ctx, `SELECT deskdb_ext.vector_dims('[1,2,3]'::deskdb_ext.vector)`).Scan(&dims); err != nil {
			t.Fatalf("the application role cannot use deskdb_ext: %v", err)
		}
	}
	if dims != 3 {
		t.Fatalf("dims = %d", dims)
	}
	// The application role's own view of it agrees.
	appSvc := service(f.app, pgext.Options{MinVersion: avail})
	if in, err := appSvc.Refresh(ctx); err != nil || !in.Usable {
		t.Fatalf("the application role's view: %+v, %v", in, err)
	}

	// Once: the second run changes nothing and records nothing.
	if out, err := svc.Ensure(ctx); err != nil || out.Action != "none" {
		t.Fatalf("second Ensure = %+v, %v", out, err)
	}
	var n int
	if err := f.super.QueryRow(ctx, `SELECT count(*) FROM deskdb.audit_events WHERE action = 'extension.created'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("extension.created events = %d, %v; want 1", n, err)
	}
}

// With the current pgvector (the CI job with a pgvector image) the extension
// is ready under the real minimum version. DESKDB_TEST_PGVECTOR=required turns
// a server without it into a failure, so that job cannot pass vacuously.
func TestReadyWithTheCurrentVersion(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	avail := availableVersion(t, f)
	if pgext.CompareVersions(avail, pgext.MinVectorVersion) < 0 {
		if os.Getenv("DESKDB_TEST_PGVECTOR") == "required" {
			t.Fatalf("this job needs pgvector %s or newer; the server has %q", pgext.MinVectorVersion, avail)
		}
		t.Skipf("the test server has pgvector %q, older than %s", avail, pgext.MinVectorVersion)
	}
	svc := service(f.super, pgext.Options{})
	if out, err := svc.Ensure(ctx); err != nil || out.Action != "created" {
		t.Fatalf("Ensure = %+v, %v", out, err)
	}
	in, _ := svc.Info(ctx)
	if !svc.VectorReady() || in.Version != avail || in.Problem != "" {
		t.Fatalf("info = %+v", in)
	}
}

// An older pgvector than the minimum is not created, and the reason is shown.
func TestTooOldIsNotCreated(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	avail := availableVersion(t, f)
	if avail == "" {
		t.Skip("the test server has no pgvector files")
	}
	svc := service(f.super, pgext.Options{MinVersion: "99.0.0"})
	out, err := svc.Ensure(ctx)
	if err != nil || out.Action != "skipped" || !strings.Contains(out.Reason, "older than the minimum") {
		t.Fatalf("Ensure = %+v, %v", out, err)
	}
	in, _ := svc.Info(ctx)
	if in.State != "available" || in.Problem != pgext.ProblemTooOld || svc.VectorReady() || !strings.Contains(in.Reason, avail) || !strings.Contains(in.Reason, "99.0.0") {
		t.Fatalf("info = %+v", in)
	}

	// Created by hand, but too old: not usable either.
	if _, err := f.super.Exec(ctx, `CREATE SCHEMA deskdb_ext; CREATE EXTENSION vector SCHEMA deskdb_ext`); err != nil {
		t.Fatal(err)
	}
	if in, _ = svc.Refresh(ctx); in.Usable || in.Problem != pgext.ProblemTooOld || svc.VectorReady() {
		t.Fatalf("created but too old: %+v", in)
	}
}

// The setting off keeps DeskDB from creating the extension.
func TestOffCreatesNothing(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if availableVersion(t, f) == "" {
		t.Skip("the test server has no pgvector files")
	}
	svc := service(f.super, pgext.Options{MinVersion: "0.1.0", Mode: func(context.Context) string { return "off" }})
	if out, err := svc.Ensure(ctx); err != nil || out.Action != "off" {
		t.Fatalf("Ensure = %+v, %v", out, err)
	}
	in, _ := svc.Info(ctx)
	if in.Problem != pgext.ProblemOff || in.Mode != "off" || len(in.SQL) == 0 {
		t.Fatalf("info = %+v", in)
	}
	if st, _ := svc.State(ctx, pgext.Vector); st != pgext.Available {
		t.Fatalf("State = %v", st)
	}
}

// A role that may not create the extension (the owner role is no superuser,
// and pgvector is not a trusted extension) is no failure: nothing is created,
// the refusal is recorded, and the admin page gets the SQL for a database
// administrator. Once an administrator ran it, the extension is ready.
func TestRefusedCreationShowsTheSQL(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	avail := availableVersion(t, f)
	if avail == "" {
		t.Skip("the test server has no pgvector files")
	}
	for name, pool := range map[string]*pgxpool.Pool{"owner": f.owner, "app": f.app} {
		f.reset(t)
		svc := service(pool, pgext.Options{MinVersion: avail})
		out, err := svc.Ensure(ctx)
		if name == "app" {
			// The runtime role cannot even write the record of the attempt:
			// refused or an error, and nothing created either way.
			if out.Action == "created" || svc.VectorReady() {
				t.Fatalf("%s: Ensure = %+v, %v", name, out, err)
			}
			continue
		}
		if err != nil || out.Action != "refused" {
			t.Fatalf("%s: Ensure = %+v, %v; want refused without an error", name, out, err)
		}
		in, _ := svc.Info(ctx)
		if in.Problem != pgext.ProblemRefused || in.LastAttempt == nil || in.LastAttempt.Action != "refused" || svc.VectorReady() {
			t.Fatalf("%s: info = %+v", name, in)
		}
		want := "CREATE EXTENSION IF NOT EXISTS vector SCHEMA deskdb_ext;"
		if !contains(in.SQL, want) || !contains(in.SQL, "GRANT USAGE ON SCHEMA deskdb_ext TO deskdb_app;") {
			t.Fatalf("%s: SQL = %q", name, in.SQL)
		}
		// Nothing was left behind by the refused transaction.
		var n int
		if err := f.super.QueryRow(ctx, `SELECT count(*) FROM pg_extension WHERE extname = 'vector'`).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s: extension rows = %d, %v", name, n, err)
		}
		// The administrator runs the lines; the next look says ready.
		for _, q := range in.SQL {
			if _, err := f.super.Exec(ctx, q); err != nil {
				t.Fatalf("%s: %s: %v", name, q, err)
			}
		}
		if in, _ = svc.Refresh(ctx); !in.Usable || in.Problem != "" || in.LastAttempt != nil {
			t.Fatalf("%s: after the administrator: %+v", name, in)
		}
	}
}

// The health source says something only when a table has embedding fields and
// the extension cannot be used.
func TestHealthFindingForEmbeddingFieldsWithoutTheExtension(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	svc := service(f.owner, pgext.Options{Extension: "deskdb_no_such_extension"})
	if _, err := svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	tbl := tables.Table{}
	tbl.ID, tbl.BaseID = [16]byte{1}, [16]byte{2}
	count := 2
	src := pgext.HealthSource{Svc: svc, EmbeddingFields: func(context.Context, pgext.DB, string) (int, error) { return count, nil }}
	got := src.Findings(ctx, tablehealth.Snapshot{Table: tbl})
	if len(got) != 1 || got[0].Kind != pgext.FindingVectorMissing || got[0].Severity != tablehealth.Attention || got[0].TableID != tbl.ID {
		t.Fatalf("findings = %+v", got)
	}
	count = 0
	if got := src.Findings(ctx, tablehealth.Snapshot{Table: tbl}); len(got) != 0 {
		t.Fatalf("a table without embedding fields: %+v", got)
	}
	// The default counter finds none while the table of D12 does not exist.
	src.EmbeddingFields, src.DB = nil, f.owner
	if got := src.Findings(ctx, tablehealth.Snapshot{Table: tbl}); len(got) != 0 {
		t.Fatalf("default counter: %+v", got)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
