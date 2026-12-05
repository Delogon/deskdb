package integration

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/snapshots"
)

// Backups with pg_dump and pg_restore (docs/BACKUP.md, format 2).

// An archive of format 1 (the built-in writer, never released) is refused
// with a message that says what to do, before the target is touched.
func TestArchivesOfFormat1AreRefused(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	createBase(admin, ws.ID, "Old")
	path, res := writeArchive(t, s.engine(t.TempDir()), backup.Instance())
	if res.Manifest.Format != 2 {
		t.Fatalf("this build writes format %d, want 2", res.Manifest.Format)
	}
	old := rewriteArchive(t, path, func(m *backup.Manifest) { m.Format = 1 })
	target := restoreTarget(t, "pg1")
	eng := &backup.Engine{Pool: target, Tools: toolsFor(target), DataDir: t.TempDir()}
	_, err := eng.Preflight(context.Background(), openArchive(t, old), backup.RestoreOptions{})
	if err == nil || !strings.Contains(err.Error(), "format 1") || !strings.Contains(err.Error(), "pg_dump") {
		t.Fatalf("preflight of a format 1 archive: %v", err)
	}
	if _, err := eng.Restore(context.Background(), openArchive(t, old), backup.RestoreOptions{}); err == nil {
		t.Fatal("a format 1 archive was restored")
	}
	var has bool
	if err := target.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = 'deskdb')`).Scan(&has); err != nil || has {
		t.Fatalf("the refused restore touched the target: %v %v", has, err)
	}
}

// When pg_dump fails, the backup fails with what pg_dump printed, and no
// archive is left that could pass for a complete one.
func TestAFailingPgDumpLeavesNoArchive(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	createBase(admin, ws.ID, "Data")
	ctx := context.Background()

	bin := t.TempDir()
	fake := filepath.Join(bin, "pg_dump")
	script := "#!/bin/sh\nprintf 'PGDMP partial output'\necho 'pg_dump: error: simulated failure for the test' >&2\nexit 1\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e := s.engine(t.TempDir())
	e.Tools.PgDump = fake

	dir := t.TempDir()
	name := filepath.Join(dir, "backup.tar.gz")
	_, err := e.BackupToFile(ctx, name, backup.Instance())
	if err == nil || !strings.Contains(err.Error(), "simulated failure for the test") {
		t.Fatalf("backup error = %v, want pg_dump's message", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("a failed backup left %d file(s) behind: %v", len(entries), entries)
	}

	// Streamed to a writer, what was written has no trailer and is refused.
	var buf bytes.Buffer
	if _, err := e.Backup(ctx, &buf, backup.Instance()); err == nil {
		t.Fatal("the backup succeeded with a failing pg_dump")
	}
	partial := filepath.Join(t.TempDir(), "partial.tar.gz")
	if err := os.WriteFile(partial, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.engine(t.TempDir()).Preflight(ctx, openArchive(t, partial), backup.RestoreOptions{}); !errors.Is(err, backup.ErrCorrupt) {
		t.Fatalf("preflight of the partial archive: %v, want ErrCorrupt", err)
	}
}

// A fork renames the base's schema in the dump's SQL, but a cell that holds
// the schema's name is user data and stays as it was typed.
func TestForkKeepsTheSchemaNameInsideTextData(t *testing.T) {
	in := buildSnapInstance(t)
	admin := in.admin
	schema := in.s.schemaOf(in.base.ID)
	notes := addField(admin, in.tasks.ID, "Remarks", "longText", nil)
	text := schema + "." + "tasks is where " + schema + " keeps them; \"" + schema + "\""
	rec := in.records[0].ID
	updateRecords(admin, in.tasks.ID, api.RecordPatch{ID: rec, Values: map[string]any{
		in.code.ID.String(): schema, notes.ID.String(): text}})
	snap := in.take("schema name")

	var run snapshots.SnapshotRun
	admin.ok(http.MethodPost, url("snapshots", snap.ID.String(), "fork"), map[string]any{"name": "Copy"}, &run)
	if run = waitSnapRun(t, admin, run.ID); run.State != "done" || run.ResultBaseID == nil {
		t.Fatalf("fork run = %+v", run)
	}
	forkSchema := in.s.schemaOf(*run.ResultBaseID)
	if forkSchema == schema {
		t.Fatal("the fork has the source's schema")
	}
	var ftasks api.Table
	for _, tb := range listTables(admin, *run.ResultBaseID) {
		if tb.Name == "Tasks" {
			ftasks = getTable(admin, tb.ID)
		}
	}
	fc, fn := fieldNamed(admin, ftasks, "Code"), fieldNamed(admin, ftasks, "Remarks")
	seen := false
	for _, r := range recordsOf(admin, ftasks.ID) {
		if r.Values[fn.ID.String()] == nil {
			continue
		}
		seen = true
		if got := r.Values[fc.ID.String()]; got != schema {
			t.Errorf("text cell = %v, want %v", got, schema)
		}
		if got := r.Values[fn.ID.String()]; got != text {
			t.Errorf("long text cell = %v, want %v", got, text)
		}
	}
	if !seen {
		t.Fatal("the record with the text cells is missing from the fork")
	}
	// The fork's own tables live in its schema, and the source is intact.
	if n := in.s.count(`SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = '` + forkSchema + `' AND c.relkind = 'r'`); n < 2 {
		t.Fatalf("the fork's schema holds %d tables", n)
	}
	for _, r := range recordsOf(admin, in.tasks.ID) {
		if r.ID == rec && r.Values[in.code.ID.String()] != schema {
			t.Fatalf("the source cell changed: %v", r.Values[in.code.ID.String()])
		}
	}
}

// --force-replace sets what the target holds aside while pg_restore runs; when
// pg_restore fails, the target keeps its data.
func TestAFailedForcedRestoreKeepsTheTarget(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	createBase(admin, ws.ID, "Keep")
	ctx := context.Background()
	path, _ := writeArchive(t, s.engine(t.TempDir()), backup.Instance())

	target := restoreTarget(t, "pg2")
	eng := &backup.Engine{Pool: target, Tools: toolsFor(target), DataDir: t.TempDir()}
	if _, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{}); err != nil {
		t.Fatal(err)
	}
	schemas := append([]string{"deskdb"}, baseSchemas(t, target)...)
	before := rowsOf(t, target, schemas)

	fake := filepath.Join(t.TempDir(), "pg_restore")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\ncat >/dev/null\necho 'pg_restore: error: simulated failure' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	broken := &backup.Engine{Pool: target, Tools: toolsFor(target), DataDir: t.TempDir()}
	broken.Tools.PgRestore = fake
	if _, err := broken.Restore(ctx, openArchive(t, path), backup.RestoreOptions{ForceReplace: true}); err == nil || !strings.Contains(err.Error(), "simulated failure") {
		t.Fatalf("restore with a failing pg_restore: %v", err)
	}
	if got := rowsOf(t, target, schemas); !reflect.DeepEqual(got, before) {
		t.Fatal("a failed forced restore changed the target")
	}
	var aside int
	if err := target.QueryRow(ctx, `SELECT count(*) FROM pg_namespace WHERE nspname LIKE '%\_replaced\_%'`).Scan(&aside); err != nil || aside != 0 {
		t.Fatalf("%d schemas are still set aside (%v)", aside, err)
	}
	// And a working pg_restore replaces it.
	if _, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{ForceReplace: true}); err != nil {
		t.Fatalf("forced restore: %v", err)
	}
}
