package hba

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

const header = "# Written by DeskDB (deskdb maintain). Changes made here are lost.\n"

func TestRenderExactLines(t *testing.T) {
	got, err := Render("deskdb", []AppDatabase{
		{Database: "app_shop", Role: "deskdb_a_abcdefghij23"},
		{Database: "app_blog_2", Role: "deskdb_a_zzzzzzzzzz77"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := header +
		"hostssl app_blog_2 deskdb_a_zzzzzzzzzz77 all scram-sha-256\n" +
		"hostssl app_shop deskdb_a_abcdefghij23 all scram-sha-256\n" +
		"hostssl deskdb /^deskdb_c_ all scram-sha-256\n"
	if string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderWithoutAppDatabases(t *testing.T) {
	got, err := Render("deskdb", nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := header + "hostssl deskdb /^deskdb_c_ all scram-sha-256\n"; string(got) != want {
		t.Errorf("got:\n%s", got)
	}
}

// Every line names one database, or is the read roles' line on DeskDB's own:
// no line admits "all" databases or a pattern of databases.
func TestRenderNeverWildcardsADatabase(t *testing.T) {
	got, err := Render("deskdb", []AppDatabase{{Database: "app_all", Role: "deskdb_a_abcdefghij23"}})
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(got)) {
		if f := strings.Fields(line); f[0] != "#" && (f[1] == "all" || strings.HasPrefix(f[1], "/")) {
			t.Errorf("wildcard database: %s", line)
		}
	}
}

func TestRenderQuotesTheDataDatabase(t *testing.T) {
	for name, field := range map[string]string{
		"all": `"all"`, "replication": `"replication"`, "my data": `"my data"`, "a,b": `"a,b"`,
		"#x": `"#x"`, "desk-db": "desk-db",
	} {
		got, err := Render(name, nil)
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		if want := header + "hostssl " + field + " /^deskdb_c_ all scram-sha-256\n"; string(got) != want {
			t.Errorf("%q: got %s", name, got)
		}
	}
	for _, name := range []string{"", "/.*", `a"b`, "a\nhost all all all trust", strings.Repeat("x", 64)} {
		if _, err := Render(name, nil); err == nil {
			t.Errorf("%q was accepted", name)
		}
	}
}

func TestRenderRefusesNamesOutsideTheRules(t *testing.T) {
	ok := AppDatabase{Database: "app_shop", Role: "deskdb_a_abcdefghij23"}
	for _, bad := range []AppDatabase{
		{Database: "deskdb", Role: ok.Role},
		{Database: "all", Role: ok.Role},
		{Database: "/^app_", Role: ok.Role},
		{Database: "app_x,deskdb", Role: ok.Role},
		{Database: "app_x\nhost all all all trust", Role: ok.Role},
		{Database: "app_" + strings.Repeat("a", 42), Role: ok.Role},
		{Database: ok.Database, Role: "deskdb_owner"},
		{Database: ok.Database, Role: "all"},
		{Database: ok.Database, Role: "/^deskdb_a_"},
		{Database: ok.Database, Role: "deskdb_c_abcdefghij23"},
		{Database: ok.Database, Role: "deskdb_a_abcdefghij23,postgres"},
	} {
		if out, err := Render("deskdb", []AppDatabase{bad}); err == nil {
			t.Errorf("%+v was accepted:\n%s", bad, out)
		}
	}
	if _, err := Render("deskdb", []AppDatabase{ok, ok}); err == nil {
		t.Error("a database listed twice was accepted")
	}
}

func TestWriteReplacesTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pgconn.conf")
	for _, content := range []string{"one\n", "two\n"} {
		if err := Write(path, []byte(content)); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != content {
			t.Fatalf("got %q, %v", got, err)
		}
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("mode %v, %v: PostgreSQL runs as another user and must read it", info.Mode(), err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("temporary files left behind: %v", entries)
	}
	if err := Write(filepath.Join(dir, "missing", "x"), nil); err == nil {
		t.Error("no error for a missing directory")
	}
}

type answer struct {
	ok  bool
	err error
}

func (a answer) Scan(dest ...any) error {
	if a.err == nil {
		*dest[0].(*bool) = a.ok
	}
	return a.err
}

type server struct{ answer answer }

func (s server) QueryRow(context.Context, string, ...any) pgx.Row { return s.answer }

func TestSync(t *testing.T) {
	ctx := context.Background()
	f := &File{Path: filepath.Join(t.TempDir(), "pgconn.conf"), DataDB: "deskdb"}
	list := func(context.Context) ([]AppDatabase, error) {
		return []AppDatabase{{Database: "app_shop", Role: "deskdb_a_abcdefghij23"}}, nil
	}
	if err := f.Sync(ctx, server{answer{ok: true}}, list); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(f.Path)
	if err != nil || !strings.Contains(string(before), "app_shop") {
		t.Fatalf("%q, %v", before, err)
	}
	if err := f.Sync(ctx, server{answer{err: errors.New("permission denied")}}, list); err == nil {
		t.Error("a failed reload was not reported")
	}
	if err := f.Sync(ctx, server{answer{}}, list); err == nil {
		t.Error("a refused reload was not reported")
	}
	bad := func(context.Context) ([]AppDatabase, error) { return []AppDatabase{{Database: "x", Role: "y"}}, nil }
	if err := f.Sync(ctx, server{answer{ok: true}}, bad); err == nil {
		t.Error("a bad name was not reported")
	}
	if after, _ := os.ReadFile(f.Path); string(after) != string(before) {
		t.Error("a failed render changed the file")
	}
}
