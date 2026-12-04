package backup

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestRetargetRewritesTheTableAndForeignKeyReferences(t *testing.T) {
	const idx = `CREATE UNIQUE INDEX db_uniq_1 ON b_old.tasks USING btree (code) WHERE (code IS NOT NULL)`
	if got := retarget(idx, "b_old", "b_new"); !strings.Contains(got, ` ON "b_new".tasks `) || strings.Contains(got, "b_old") {
		t.Errorf("index: %s", got)
	}
	const fk = `FOREIGN KEY (a) REFERENCES b_old.people(id) ON DELETE CASCADE`
	if got := retarget(fk, "b_old", "b_new"); !strings.Contains(got, `REFERENCES "b_new".people(id)`) {
		t.Errorf("foreign key: %s", got)
	}
	const quoted = `CREATE TRIGGER touch_updated BEFORE UPDATE ON "B-Old".tasks FOR EACH ROW EXECUTE FUNCTION deskdb.touch_updated()`
	if got := retarget(quoted, "B-Old", "b_new"); !strings.Contains(got, ` ON "b_new".tasks `) || !strings.Contains(got, "deskdb.touch_updated") {
		t.Errorf("quoted: %s", got)
	}
	if retarget(idx, "b_old", "b_old") != idx {
		t.Error("same schema must not change the definition")
	}
}

func TestCreateTableSQLCoversIdentityGeneratedAndDefaults(t *testing.T) {
	sql := createTableSQL("b_x", TableDump{Name: "t", Columns: []ColumnDump{
		{Name: "id", Type: "uuid", NotNull: true, Default: "uuidv7()"},
		{Name: "n", Type: "bigint", NotNull: true, Identity: "ALWAYS"},
		{Name: "twice", Type: "numeric", Generated: "(n * 2)", GeneratedKind: "STORED"},
		{Name: "name", Type: "text", Collation: `"pg_catalog"."C"`},
	}})
	for _, want := range []string{
		`CREATE TABLE "b_x"."t"`, `"id" uuid DEFAULT uuidv7() NOT NULL`, `"n" bigint GENERATED ALWAYS AS IDENTITY NOT NULL`,
		`"twice" numeric GENERATED ALWAYS AS ((n * 2)) STORED`, `"name" text COLLATE "pg_catalog"."C"`,
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("missing %q in\n%s", want, sql)
		}
	}
	cols := copyColumns(TableDump{Columns: []ColumnDump{{Name: "a"}, {Name: "b", Generated: "1"}, {Name: "c"}}})
	if len(cols) != 2 || cols[0] != "a" || cols[1] != "c" {
		t.Errorf("copy columns = %v", cols)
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
