package integration

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	neturl "net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/testutil"
)

// restoreTarget returns a pool on an empty database of its own, named after
// the test database with a suffix. The database is created when it does not
// exist; without the right to do so the test is skipped.
func restoreTarget(t testing.TB, suffix string) *pgxpool.Pool {
	t.Helper()
	// Named after this test binary's database, which is cleaned up with it.
	raw := testutil.DatabaseURL(t)
	u, err := neturl.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	name := strings.TrimPrefix(u.Path, "/") + "_" + suffix
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	admin, err := pgx.Connect(ctx, raw)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	var exists bool
	if err := admin.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, name).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if !exists {
		if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
			_ = admin.Close(ctx)
			t.Skipf("cannot create the restore target database %s: %v (create it by hand to run this test)", name, err)
		}
	}
	_ = admin.Close(ctx)

	u.Path = "/" + name
	pool, err := db.Open(ctx, u.String(), 4)
	if err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
	t.Cleanup(pool.Close)
	wipe(t, pool)
	return pool
}

// wipe drops everything DeskDB created in a database.
func wipe(t testing.TB, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	rows, err := pool.Query(ctx, `
		SELECT nspname FROM pg_namespace
		WHERE nspname NOT LIKE 'pg\_%' AND nspname NOT IN ('information_schema', 'public')`)
	if err != nil {
		t.Fatal(err)
	}
	var schemas []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		schemas = append(schemas, s)
	}
	rows.Close()
	for _, s := range schemas {
		if _, err := pool.Exec(ctx, "DROP SCHEMA "+pgx.Identifier{s}.Sanitize()+" CASCADE"); err != nil {
			t.Fatal(err)
		}
	}
}

// rowsOf returns every row of every table of the deskdb schema (except the
// migration log, which a restore rewrites) and of the base schemas, as JSON
// text, sorted.
func rowsOf(t testing.TB, pool *pgxpool.Pool, schemas []string) map[string][]string {
	t.Helper()
	ctx := context.Background()
	out := map[string][]string{}
	for _, schema := range schemas {
		rows, err := pool.Query(ctx, `
			SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relkind = 'r' AND c.relname <> 'schema_migrations' ORDER BY 1`, schema)
		if err != nil {
			t.Fatal(err)
		}
		var tables []string
		for rows.Next() {
			var n string
			if err := rows.Scan(&n); err != nil {
				t.Fatal(err)
			}
			tables = append(tables, n)
		}
		rows.Close()
		for _, table := range tables {
			q := "SELECT to_jsonb(t)::text FROM " + pgx.Identifier{schema, table}.Sanitize() + " t ORDER BY 1"
			r, err := pool.Query(ctx, q)
			if err != nil {
				t.Fatalf("%s.%s: %v", schema, table, err)
			}
			var list []string
			for r.Next() {
				var s string
				if err := r.Scan(&s); err != nil {
					t.Fatal(err)
				}
				list = append(list, s)
			}
			r.Close()
			out[schema+"."+table] = list
		}
	}
	return out
}

// catalogOf describes the schemas with queries of its own, independent of the
// backup engine: columns, indexes, constraints, triggers and sequence state.
func catalogOf(t testing.TB, pool *pgxpool.Pool, schemas []string) []string {
	t.Helper()
	ctx := context.Background()
	queries := map[string]string{
		"column": `
			SELECT n.nspname || '.' || c.relname || ' #' || row_number() OVER (PARTITION BY c.oid ORDER BY a.attnum) || ' ' || a.attname
			       || ' ' || format_type(a.atttypid, a.atttypmod) || ' notnull=' || a.attnotnull || ' identity=' || a.attidentity::text
			       || ' generated=' || a.attgenerated::text || ' default=' || coalesce(pg_get_expr(d.adbin, d.adrelid), '')
			FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace
			LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
			WHERE n.nspname = ANY($1) AND c.relkind = 'r' AND a.attnum > 0 AND NOT a.attisdropped`,
		"index": `SELECT schemaname || '.' || tablename || ' ' || indexname || ' ' || indexdef FROM pg_indexes WHERE schemaname = ANY($1)`,
		"constraint": `
			SELECT n.nspname || '.' || c.relname || ' ' || k.conname || ' ' || k.contype::text || ' ' || pg_get_constraintdef(k.oid)
			FROM pg_constraint k JOIN pg_class c ON c.oid = k.conrelid JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = ANY($1)`,
		"trigger": `
			SELECT n.nspname || '.' || c.relname || ' ' || pg_get_triggerdef(t.oid) || ' enabled=' || t.tgenabled::text
			FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE NOT t.tgisinternal AND n.nspname = ANY($1)`,
	}
	var out []string
	for kind, q := range queries {
		rows, err := pool.Query(ctx, q, schemas)
		if err != nil {
			t.Fatalf("%s catalog: %v", kind, err)
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, kind+" "+s)
		}
		rows.Close()
	}
	// Sequences: the state matters, a restored table must not hand out an id
	// twice.
	seqs, err := pool.Query(ctx, `
		SELECT n.nspname, c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind = 'S' AND n.nspname = ANY($1)`, schemas)
	if err != nil {
		t.Fatal(err)
	}
	var names [][2]string
	for seqs.Next() {
		var s, n string
		if err := seqs.Scan(&s, &n); err != nil {
			t.Fatal(err)
		}
		names = append(names, [2]string{s, n})
	}
	seqs.Close()
	for _, n := range names {
		var last int64
		var called bool
		if err := pool.QueryRow(ctx, "SELECT last_value, is_called FROM "+pgx.Identifier{n[0], n[1]}.Sanitize()).Scan(&last, &called); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("sequence %s.%s last=%d called=%v", n[0], n[1], last, called))
	}
	sort.Strings(out)
	return out
}

// baseSchemas lists the schemas of the bases of an instance.
func baseSchemas(t testing.TB, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT schema_name FROM deskdb.bases ORDER BY 1`)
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

// fileTree maps the relative path of each file under dir to its checksum.
func fileTree(t testing.TB, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		rel, _ := filepath.Rel(dir, p)
		out[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return out
}

// toolsFor runs pg_dump and pg_restore against the database of pool: found in
// PATH, or named by DESKDB_PG_DUMP and DESKDB_PG_RESTORE.
func toolsFor(pool *pgxpool.Pool) *pgtools.Tools {
	return &pgtools.Tools{
		PgDump: os.Getenv("DESKDB_PG_DUMP"), PgRestore: os.Getenv("DESKDB_PG_RESTORE"),
		DatabaseURL: pool.Config().ConnString(),
	}
}

// engine is the engine of `deskdb backup` and `deskdb restore`, which connect
// as deskdb_owner (M5-S09). appEngine is the one `deskdb serve` runs, for
// scheduled backups and snapshots.
func (s *server) engine(dataDir string) *backup.Engine {
	return &backup.Engine{Pool: s.owner(), Tools: toolsFor(s.owner()), DataDir: dataDir, Version: "test-1.2.3"}
}

func (s *server) appEngine(dataDir string) *backup.Engine {
	return &backup.Engine{Pool: s.pool, Tools: toolsFor(s.pool), DataDir: dataDir, Version: "test-1.2.3"}
}

// writeArchive runs a backup into a file under the test's temporary directory.
func writeArchive(t testing.TB, e *backup.Engine, scope backup.Scope) (string, *backup.Result) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "archive.tar.gz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.Backup(context.Background(), f, scope)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatalf("backup: %v", err)
	}
	return path, res
}

func openArchive(t testing.TB, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// rewriteArchive copies an archive, letting change adjust the manifest, and
// keeps the trailer's checksum of the manifest right.
func rewriteArchive(t testing.TB, path string, change func(*backup.Manifest)) string {
	t.Helper()
	in := openArchive(t, path)
	gz, err := gzip.NewReader(in)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	type entry struct {
		h    *tar.Header
		body []byte
	}
	var entries []entry
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, entry{h, body})
	}
	var trailer backup.Trailer
	for i, e := range entries {
		switch e.h.Name {
		case "manifest.json":
			var m backup.Manifest
			if err := json.Unmarshal(e.body, &m); err != nil {
				t.Fatal(err)
			}
			change(&m)
			entries[i].body, _ = json.Marshal(m)
			entries[i].h.Size = int64(len(entries[i].body))
		case "trailer.json":
			if err := json.Unmarshal(e.body, &trailer); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i, e := range entries {
		if e.h.Name == "manifest.json" {
			sum := sha256.Sum256(e.body)
			for j := range trailer.Entries {
				if trailer.Entries[j].Name == "manifest.json" {
					trailer.Entries[j].SHA256 = hex.EncodeToString(sum[:])
					trailer.Entries[j].Size = int64(len(e.body))
				}
			}
		}
		_ = i
	}
	for i, e := range entries {
		if e.h.Name == "trailer.json" {
			entries[i].body, _ = json.Marshal(trailer)
			entries[i].h.Size = int64(len(entries[i].body))
		}
	}
	out := filepath.Join(t.TempDir(), "rewritten.tar.gz")
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for _, e := range entries {
		if err := tw.WriteHeader(e.h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return out
}
