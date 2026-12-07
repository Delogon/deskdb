package pgtools

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fake writes a shell script that answers --version with the given text and
// otherwise records its argv and PG* environment in <dir>/<name>.rec, copies
// stdin to stdout when it is called with --file=-, and exits with code after
// printing stderr.
func fake(t *testing.T, dir, name, version, stderr string, code int) string {
	t.Helper()
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then echo "` + version + `"; exit 0; fi
rec="` + filepath.Join(dir, name+".rec") + `"
{ for a in "$@"; do echo "ARG:$a"; done; env | grep '^PG' | sed 's/^/ENV:/'; } > "$rec"
case "$*" in *--file=-*) cat;; *) echo "DUMPDATA";; esac
echo "` + stderr + `" >&2
exit ` + string(rune('0'+code)) + `
`
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func fakeTools(t *testing.T, version string) (*Tools, string) {
	dir := t.TempDir()
	return &Tools{
		PgDump:      fake(t, dir, "pg_dump", "pg_dump (PostgreSQL) "+version, "", 0),
		PgRestore:   fake(t, dir, "pg_restore", "pg_restore (PostgreSQL) "+version, "", 0),
		DatabaseURL: "postgres://deskdb:s3cret%2Fpw@db.example:5433/desk?sslmode=require&pool_max_conns=4&application_name=x",
		serverMajor: func(context.Context) (int, error) { return 19, nil },
	}, dir
}

func TestCheckNotFound(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	tl := &Tools{DatabaseURL: "postgres://x@h/d", serverMajor: func(context.Context) (int, error) { return 19, nil }}
	_, err := tl.Check(context.Background())
	if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "DESKDB_PG_DUMP") {
		t.Fatalf("PATH lookup: %v", err)
	}
	tl.PgDump = filepath.Join(t.TempDir(), "missing")
	_, err = tl.Check(context.Background())
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("configured path: %v", err)
	}
	// pg_dump present, pg_restore missing.
	dir := t.TempDir()
	tl.PgDump = fake(t, dir, "pg_dump", "pg_dump (PostgreSQL) 19.0", "", 0)
	_, err = tl.Check(context.Background())
	if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "pg_restore") {
		t.Fatalf("pg_restore: %v", err)
	}
}

func TestCheckVersions(t *testing.T) {
	tl, _ := fakeTools(t, "19.1 (Debian 19.1-1)")
	info, err := tl.Check(context.Background())
	if err != nil || info.ClientMajor != 19 || info.ServerMajor != 19 {
		t.Fatalf("equal: %+v %v", info, err)
	}
	tl, _ = fakeTools(t, "20devel")
	if info, err = tl.Check(context.Background()); err != nil || info.ClientMajor != 20 {
		t.Fatalf("newer client: %+v %v", info, err)
	}
	tl, _ = fakeTools(t, "17.4")
	info, err = tl.Check(context.Background())
	if !errors.Is(err, ErrTooOld) || info == nil || info.ClientMajor != 17 || info.ServerMajor != 19 {
		t.Fatalf("too old: %+v %v", info, err)
	}
	if !strings.Contains(err.Error(), "17") || !strings.Contains(err.Error(), "19") {
		t.Fatalf("message lacks versions: %v", err)
	}
	// Only pg_restore too old.
	tl, dir := fakeTools(t, "19.0")
	tl.PgRestore = fake(t, dir, "old_restore", "pg_restore (PostgreSQL) 18.2", "", 0)
	if _, err = tl.Check(context.Background()); !errors.Is(err, ErrTooOld) || !strings.Contains(err.Error(), "pg_restore") {
		t.Fatalf("old restore: %v", err)
	}
	// Garbage version output.
	tl, dir = fakeTools(t, "19.0")
	tl.PgDump = fake(t, dir, "junk", "hello", "", 0)
	if _, err = tl.Check(context.Background()); err == nil || errors.Is(err, ErrTooOld) {
		t.Fatalf("junk: %v", err)
	}
}

func TestParseMajor(t *testing.T) {
	for in, want := range map[string]int{
		"pg_dump (PostgreSQL) 16.15 (Ubuntu 16.15-0ubuntu0.24.04.1)": 16,
		"pg_dump (PostgreSQL) 19beta1":                               19,
		"pg_restore (PostgreSQL) 9.6.24":                             9,
	} {
		if got, err := parseMajor(in); err != nil || got != want {
			t.Errorf("%q: %d %v", in, got, err)
		}
	}
}

func TestDumpArgvAndEnv(t *testing.T) {
	tl, dir := fakeTools(t, "19.0")
	t.Setenv("PGPASSWORD", "from-parent")
	var out bytes.Buffer
	err := tl.Dump(context.Background(), &out, DumpOptions{
		Snapshot: "00000003-0000001B-1", Schemas: []string{`base_"x`},
		ExcludeTableData: []string{Quote("deskdb") + "." + Quote("audit")}, LockTimeoutMillis: 5000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.String() != "DUMPDATA\n" {
		t.Fatalf("stdout = %q", out.String())
	}
	rec, _ := os.ReadFile(filepath.Join(dir, "pg_dump.rec"))
	got := string(rec)
	for _, want := range []string{
		"ARG:--format=custom", "ARG:--compress=0", "ARG:--snapshot=00000003-0000001B-1",
		`ARG:--schema="base_""x"`, `ARG:--exclude-table-data="deskdb"."audit"`, "ARG:--lock-wait-timeout=5000",
		"ARG:--dbname=postgres://deskdb@db.example:5433/desk",
		"ENV:PGPASSWORD=s3cret/pw", "ENV:PGSSLMODE=require", "ENV:PGAPPNAME=x",
	} {
		if !strings.Contains(got, want+"\n") {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	for _, line := range strings.Split(got, "\n") {
		if strings.HasPrefix(line, "ARG:") && (strings.Contains(line, "s3cret") || strings.Contains(line, "pool_max_conns") || strings.Contains(line, "sslmode")) {
			t.Errorf("argv leaks %q", line)
		}
	}
	if strings.Count(got, "ENV:PGPASSWORD=") != 1 {
		t.Errorf("PGPASSWORD set %d times", strings.Count(got, "ENV:PGPASSWORD="))
	}
}

func TestRestoreAndScriptArgv(t *testing.T) {
	tl, dir := fakeTools(t, "19.0")
	if err := tl.Restore(context.Background(), strings.NewReader("x"), RestoreOptions{Section: "data", Schemas: []string{"s"}}); err != nil {
		t.Fatal(err)
	}
	rec, _ := os.ReadFile(filepath.Join(dir, "pg_restore.rec"))
	for _, want := range []string{"ARG:--single-transaction", "ARG:--exit-on-error", "ARG:--no-owner", "ARG:--no-privileges", "ARG:--section=data", `ARG:--schema="s"`, "ENV:PGPASSWORD=s3cret/pw"} {
		if !strings.Contains(string(rec), want+"\n") {
			t.Errorf("restore missing %q in\n%s", want, rec)
		}
	}
	var out bytes.Buffer
	if err := tl.Script(context.Background(), &out, strings.NewReader("SQL here\n"), RestoreOptions{Section: "pre-data"}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "SQL here\n" {
		t.Fatalf("script out = %q", out.String())
	}
	rec, _ = os.ReadFile(filepath.Join(dir, "pg_restore.rec"))
	if !strings.Contains(string(rec), "ARG:--file=-\n") || strings.Contains(string(rec), "PGPASSWORD") || strings.Contains(string(rec), "--single-transaction") {
		t.Errorf("script argv/env:\n%s", rec)
	}
	if err := tl.Script(context.Background(), &out, strings.NewReader(""), RestoreOptions{Section: "bogus"}); err == nil {
		t.Error("bogus section accepted")
	}
}

func TestStderrPropagation(t *testing.T) {
	tl, dir := fakeTools(t, "19.0")
	tl.PgDump = fake(t, dir, "bad_dump", "pg_dump (PostgreSQL) 19.0", "pg_dump: error: permission denied for table x", 1)
	err := tl.Dump(context.Background(), &bytes.Buffer{}, DumpOptions{})
	if err == nil || !strings.Contains(err.Error(), "permission denied for table x") || !strings.Contains(err.Error(), "exit status 1") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Fatal("error leaks the password")
	}
	tl.PgDump = fake(t, dir, "mismatch", "pg_dump (PostgreSQL) 19.0", "pg_dump: error: aborting because of server version mismatch", 1)
	if err = tl.Dump(context.Background(), &bytes.Buffer{}, DumpOptions{}); !errors.Is(err, ErrTooOld) {
		t.Fatalf("mismatch: %v", err)
	}
	long := strings.Repeat("x", 3*maxStderr)
	tl.PgRestore = fake(t, dir, "long", "pg_restore (PostgreSQL) 19.0", long, 1)
	err = tl.Restore(context.Background(), strings.NewReader(""), RestoreOptions{})
	if err == nil || len(err.Error()) > maxStderr+500 || !strings.Contains(err.Error(), "more bytes") {
		t.Fatalf("unbounded stderr: len=%d", len(err.Error()))
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestWriterFailureAndCancel(t *testing.T) {
	tl, _ := fakeTools(t, "19.0")
	err := tl.Dump(context.Background(), failingWriter{}, DumpOptions{})
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v", err)
	}

	dir := t.TempDir()
	slow := filepath.Join(dir, "pg_dump")
	if err := os.WriteFile(slow, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	tl.PgDump = slow
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = tl.Dump(ctx, &bytes.Buffer{}, DumpOptions{})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
		t.Fatalf("cancel: %v after %v", err, time.Since(start))
	}
}

func TestConnectionFromURLForms(t *testing.T) {
	for _, tc := range []struct {
		url      string
		wantConn string
		wantEnv  []string
	}{
		// The all-in-one image: a Unix socket named in the query.
		{"postgres://deskdb@/deskdb?host=/run/postgresql&sslmode=disable", "postgres://deskdb@/deskdb", []string{"PGHOST=/run/postgresql", "PGSSLMODE=disable"}},
		{"postgresql://u:p%40ss@h:5/d", "postgresql://u@h:5/d", []string{"PGPASSWORD=p@ss"}},
		{"postgres://u@h/d?password=q&pool_max_conns=3&connect_timeout=5", "postgres://u@h/d", []string{"PGPASSWORD=q", "PGCONNECT_TIMEOUT=5"}},
	} {
		tl := &Tools{DatabaseURL: tc.url}
		conn, env, err := tl.connection()
		if err != nil || conn != tc.wantConn {
			t.Errorf("%s: conn %q, %v", tc.url, conn, err)
		}
		if len(env) != len(tc.wantEnv) {
			t.Errorf("%s: env %v, want %v", tc.url, env, tc.wantEnv)
		}
		for _, w := range tc.wantEnv {
			found := false
			for _, e := range env {
				found = found || e == w
			}
			if !found {
				t.Errorf("%s: env %v lacks %s", tc.url, env, w)
			}
		}
	}
}

func TestBadURL(t *testing.T) {
	tl, _ := fakeTools(t, "19.0")
	tl.DatabaseURL = "host=localhost password=hunter2"
	err := tl.Dump(context.Background(), &bytes.Buffer{}, DumpOptions{})
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("err = %v", err)
	}
}

// realTools finds a real pg_dump and pg_restore and a test database.
func realTools(t *testing.T) *Tools {
	t.Helper()
	dsn := os.Getenv("DESKDB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DESKDB_TEST_DATABASE_URL is not set")
	}
	tl := &Tools{DatabaseURL: dsn, PgDump: os.Getenv("DESKDB_PG_DUMP"), PgRestore: os.Getenv("DESKDB_PG_RESTORE")}
	if tl.PgDump == "" {
		if _, err := exec.LookPath("pg_dump"); err != nil {
			matches, _ := filepath.Glob("/usr/lib/postgresql/*/bin")
			if len(matches) == 0 {
				t.Skip("pg_dump not found")
			}
			tl.PgDump = filepath.Join(matches[len(matches)-1], "pg_dump")
			tl.PgRestore = filepath.Join(matches[len(matches)-1], "pg_restore")
		}
	}
	if _, err := tl.Check(context.Background()); err != nil {
		t.Skipf("real tools unusable: %v", err)
	}
	return tl
}

func TestRealPgDump(t *testing.T) {
	tl := realTools(t)
	ctx := context.Background()
	info, err := tl.Check(ctx)
	if err != nil || info.ClientMajor < info.ServerMajor || info.ServerMajor == 0 {
		t.Fatalf("check: %+v %v", info, err)
	}

	psql := func(sql string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "psql", "-v", "ON_ERROR_STOP=1", "-q", "-c", sql, tl.DatabaseURL)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("psql %q: %v\n%s", sql, err, out)
		}
	}
	if _, err := exec.LookPath("psql"); err != nil {
		t.Skip("psql not found")
	}
	const schema = "pgtools_test_src"
	psql(`DROP SCHEMA IF EXISTS ` + schema + ` CASCADE; CREATE SCHEMA ` + schema +
		`; CREATE TABLE ` + schema + `.t (id int primary key, v text); INSERT INTO ` + schema + `.t VALUES (1,'one'),(2,'two')`)
	t.Cleanup(func() { psql(`DROP SCHEMA IF EXISTS ` + schema + ` CASCADE`) })

	var dump bytes.Buffer
	if err := tl.Dump(ctx, &dump, DumpOptions{Schemas: []string{schema}}); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(dump.Bytes(), []byte("PGDMP")) {
		t.Fatalf("not a custom-format dump: %q", dump.Bytes()[:8])
	}

	var script bytes.Buffer
	if err := tl.Script(ctx, &script, bytes.NewReader(dump.Bytes()), RestoreOptions{}); err != nil {
		t.Fatal(err)
	}
	s := script.String()
	for _, want := range []string{"CREATE TABLE " + schema + ".t", "COPY " + schema + ".t (id, v) FROM stdin;", "1\tone", "\\."} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q:\n%s", want, s)
		}
	}
	var pre bytes.Buffer
	if err := tl.Script(ctx, &pre, bytes.NewReader(dump.Bytes()), RestoreOptions{Section: "pre-data"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(pre.String(), "COPY") || !strings.Contains(pre.String(), "CREATE TABLE") {
		t.Errorf("pre-data section wrong:\n%s", pre.String())
	}

	// Restore into the database after dropping the schema.
	psql(`DROP SCHEMA ` + schema + ` CASCADE`)
	if err := tl.Restore(ctx, bytes.NewReader(dump.Bytes()), RestoreOptions{}); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, "psql", "-tA", "-c", "SELECT count(*) FROM "+schema+".t", tl.DatabaseURL)
	if out, err := cmd.Output(); err != nil || strings.TrimSpace(string(out)) != "2" {
		t.Fatalf("restored rows: %q %v", out, err)
	}

	// A restore into a database that already has the objects fails with pg_restore's message.
	err = tl.Restore(ctx, bytes.NewReader(dump.Bytes()), RestoreOptions{})
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second restore: %v", err)
	}
}

// countingReader counts what was read through it, and hides any Seek.
type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

// PeekList reads the table of contents from a stream that can be read only
// once and gives back the whole dump, having held only its start (the
// restore drill, review C1).
func TestRealPeekList(t *testing.T) {
	tl := realTools(t)
	if _, err := exec.LookPath("psql"); err != nil {
		t.Skip("psql not found")
	}
	ctx := context.Background()
	const schema = "pgtools_test_peek"
	psql := func(sql string) {
		t.Helper()
		if out, err := exec.CommandContext(ctx, "psql", "-v", "ON_ERROR_STOP=1", "-q", "-c", sql, tl.DatabaseURL).CombinedOutput(); err != nil {
			t.Fatalf("psql %q: %v\n%s", sql, err, out)
		}
	}
	psql(`DROP SCHEMA IF EXISTS ` + schema + ` CASCADE; CREATE SCHEMA ` + schema +
		`; CREATE TABLE ` + schema + `.t AS SELECT g AS id, md5(g::text) AS v FROM generate_series(1, 60000) g`)
	t.Cleanup(func() { psql(`DROP SCHEMA IF EXISTS ` + schema + ` CASCADE`) })
	var dump bytes.Buffer
	if err := tl.Dump(ctx, &dump, DumpOptions{Schemas: []string{schema}}); err != nil {
		t.Fatal(err)
	}
	want, err := tl.ListText(ctx, bytes.NewReader(dump.Bytes()))
	if err != nil {
		t.Fatal(err)
	}

	src := &countingReader{r: bytes.NewReader(dump.Bytes())}
	list, again, err := tl.PeekList(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	if list != want || !strings.Contains(list, "TABLE DATA "+schema+" t") {
		t.Fatalf("list:\n%s\nwant:\n%s", list, want)
	}
	if src.n >= dump.Len() {
		t.Fatalf("PeekList read the whole dump (%d bytes) to list it", src.n)
	}
	rest, err := io.ReadAll(again)
	if err != nil || !bytes.Equal(rest, dump.Bytes()) {
		t.Fatalf("the dump given back differs: %d bytes of %d, %v", len(rest), dump.Len(), err)
	}

	// Not a dump: pg_restore's error, nothing hangs.
	if _, _, err := tl.PeekList(ctx, strings.NewReader("not a dump")); err == nil {
		t.Fatal("PeekList accepted something that is not a dump")
	}
}
