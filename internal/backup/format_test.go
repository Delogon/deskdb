package backup

import (
	"bufio"
	"bytes"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRenameSchemaReplacesOnlyTheWholeName(t *testing.T) {
	const ddl = `CREATE UNIQUE INDEX db_uniq_1 ON b_old.tasks USING btree (code); ` +
		`ALTER TABLE ONLY b_old.people ADD CONSTRAINT f FOREIGN KEY (a) REFERENCES b_old.tasks(id); ` +
		`CREATE TABLE b_old.b_old_x (n bigint DEFAULT nextval('b_old.seq'::regclass), xb_old text)`
	got := renameSchema(ddl, "b_old", "b_new")
	for _, want := range []string{" ON b_new.tasks ", "REFERENCES b_new.tasks(id)", "b_new.b_old_x", "'b_new.seq'", " xb_old "} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	if q := renameSchema(`CREATE TABLE "B-Old".t ()`, "B-Old", "b_new"); q != `CREATE TABLE b_new.t ()` {
		t.Errorf("quoted: %s", q)
	}
	if q := renameSchema(`CREATE TABLE b_old.t ()`, "b_old", "Copy"); q != `CREATE TABLE "Copy".t ()` {
		t.Errorf("to a name that needs quotes: %s", q)
	}
	if renameSchema(ddl, "b_old", "b_old") != ddl {
		t.Error("same schema must not change the statement")
	}
}

func TestTheLexerSplitsStatementsOutsideQuotesAndComments(t *testing.T) {
	script := "SET a = 1; -- a comment; with a semicolon\n" +
		"CREATE TABLE t (x text DEFAULT 'a;''b', \"c;d\" int);\n" +
		"/* block; /* nested; */ still; */ SELECT $f$ ; $f$, E'\\'';\n" +
		"SELECT $$x;\ny$$;\n"
	var got []string
	lx := &sqlLexer{}
	br := bufio.NewReader(strings.NewReader(script))
	for {
		line, err := br.ReadString('\n')
		if line != "" {
			if ferr := lx.feed(line, func(s string) error { got = append(got, strings.TrimSpace(s)); return nil }); ferr != nil {
				t.Fatal(ferr)
			}
		}
		if err == io.EOF {
			break
		}
	}
	want := []string{
		"SET a = 1",
		"CREATE TABLE t (x text DEFAULT 'a;''b', \"c;d\" int)",
		"SELECT $f$ ; $f$, E'\\''",
		"SELECT $$x;\ny$$",
	}
	if !reflect.DeepEqual(got, want) || !lx.atStart() {
		t.Fatalf("statements:\n%q\nwant\n%q", got, want)
	}
}

func TestCopyTargetsAndSettingsOfTheScript(t *testing.T) {
	h, err := parseCopyTarget(`b_x.tasks (id, autonumber, "Odd ""Col""", ab)`)
	if err != nil || h.schema != "b_x" || h.table != "tasks" || !reflect.DeepEqual(h.columns, []string{"id", "autonumber", `Odd "Col"`, "ab"}) {
		t.Fatalf("copy target = %+v, %v", h, err)
	}
	if _, err := parseCopyTarget(`b_x.tasks (id`); err == nil {
		t.Fatal("an unfinished column list was accepted")
	}
	for in, want := range map[string]string{
		"SET statement_timeout = 0":                              "",
		"SET lock_timeout = 0":                                   "",
		"SET client_encoding = 'UTF8'":                           "",
		"SET default_tablespace = ''":                            "SET LOCAL default_tablespace = ''",
		"SET check_function_bodies = false":                      "SET LOCAL check_function_bodies = false",
		"SELECT pg_catalog.set_config('search_path', '', false)": "SELECT pg_catalog.set_config('search_path', '', true)",
	} {
		got, ok, err := setting(in)
		if !ok || err != nil || got != want {
			t.Errorf("%s: %q %v %v", in, got, ok, err)
		}
	}
	if _, _, err := setting("SET client_encoding = 'LATIN1'"); err == nil {
		t.Error("a LATIN1 dump was accepted")
	}
	if _, ok, _ := setting("CREATE TABLE t ()"); ok {
		t.Error("a CREATE TABLE was taken for a setting")
	}
}

func TestCopyRowsStopAtTheEndMarker(t *testing.T) {
	br := bufio.NewReader(strings.NewReader("a\t\\\\.\nb\tc\n\\.\nSELECT 1;\n"))
	rows := &copyRows{br: br, line: bytes.ToUpper}
	data, err := io.ReadAll(rows)
	if err != nil || string(data) != "A\t\\\\.\nB\tC\n" || !rows.done || rows.rows != 2 {
		t.Fatalf("rows %q, %v, done %v, %d", data, err, rows.done, rows.rows)
	}
	rest, _ := io.ReadAll(br)
	if string(rest) != "SELECT 1;\n" {
		t.Fatalf("after the rows: %q", rest)
	}
}

func TestDumpChunksHaveNumberedNamesAndNoRows(t *testing.T) {
	var out bytes.Buffer
	aw := newArchiveWriter(&out, time.Unix(0, 0))
	cw := &chunkWriter{a: aw, prefix: dumpDir, dump: true}
	piece := bytes.Repeat([]byte("PGDMP\n"), 10000)
	for written := 0; written < chunkSize+len(piece); written += len(piece) {
		if _, err := cw.Write(piece); err != nil {
			t.Fatal(err)
		}
	}
	if err := cw.flush(); err != nil {
		t.Fatal(err)
	}
	if len(aw.entries) != 2 || aw.entries[0].Name != dumpDir+"000001" || aw.entries[1].Name != dumpDir+"000002" || aw.entries[0].Rows != 0 {
		t.Fatalf("entries = %+v", aw.entries)
	}
}

func TestChunkWriterSplitsStreamsAndCountsRows(t *testing.T) {
	var out bytes.Buffer
	aw := newArchiveWriter(&out, time.Unix(0, 0))
	cw := &chunkWriter{a: aw, prefix: "data/s/t/"}
	line := strings.Repeat("x", 1023) + "\n"
	for i := 0; i < 9000; i++ { // about 9 MB
		if _, err := cw.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	if err := cw.flush(); err != nil {
		t.Fatal(err)
	}
	if cw.rows != 9000 || cw.chunks < 2 {
		t.Fatalf("rows %d in %d chunks", cw.rows, cw.chunks)
	}
	var sum int64
	for _, e := range aw.entries {
		sum += e.Rows
		if e.Size > int64(chunkSize+2*len(line)) {
			t.Errorf("chunk %s is %d bytes", e.Name, e.Size)
		}
	}
	if sum != 9000 {
		t.Errorf("chunk rows add up to %d", sum)
	}
}
