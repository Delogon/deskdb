package integration

// Regression tests for the M4 review findings of group "data" (D1-D10):
// backups, restores, snapshots and forks.

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/attachments"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/fsinfo"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/snapshots"
	"github.com/Delogon/deskdb/internal/upgrade"
)

// D4: a base restore (Replace) or fork must not lock the instance-wide
// deskdb.links and deskdb.tables against writers of other workspaces.
func TestBaseRestoreDoesNotLockSharedTables(t *testing.T) {
	in := buildSnapInstance(t)
	ctx := context.Background()
	eng := in.s.engine(in.dataDir)
	path, _ := writeArchive(t, eng, backup.OneBase(in.base.ID))

	// Writers take ROW EXCLUSIVE; DISABLE TRIGGER held SHARE ROW EXCLUSIVE.
	probe := func(ctx context.Context) error {
		for _, table := range []string{"deskdb.links", "deskdb.tables"} {
			err := pgx.BeginFunc(ctx, in.s.pool, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '1s'"); err != nil {
					return err
				}
				_, err := tx.Exec(ctx, "LOCK TABLE "+table+" IN ROW EXCLUSIVE MODE")
				return err
			})
			if err != nil {
				return err
			}
		}
		return nil
	}
	for _, opts := range []backup.RestoreOptions{
		{Replace: true},
		{Fork: &backup.ForkOptions{Workspace: in.ws.ID}, TargetSchema: "b_forkprobe"},
	} {
		var probeErr error
		probed := false
		opts.PostLoad = func(ctx context.Context, _ pgx.Tx, _ backup.LoadInfo) error {
			probed = true
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			probeErr = probe(c)
			return nil
		}
		if _, err := eng.Restore(ctx, openArchive(t, path), opts); err != nil {
			t.Fatalf("restore (replace=%v): %v", opts.Replace, err)
		}
		if !probed {
			t.Fatal("PostLoad did not run")
		}
		if probeErr != nil {
			t.Fatalf("a writer of deskdb.links or deskdb.tables was blocked by the restore (replace=%v): %v", opts.Replace, probeErr)
		}
	}
	// The triggers are still on for everybody else.
	var disabled int
	if err := in.s.pool.QueryRow(ctx, `SELECT count(*) FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid
		WHERE c.relnamespace = 'deskdb'::regnamespace AND NOT t.tgisinternal AND t.tgenabled = 'D'`).Scan(&disabled); err != nil {
		t.Fatal(err)
	}
	if disabled != 0 {
		t.Fatalf("%d deskdb triggers are disabled after the restore", disabled)
	}
}

// D2: a table rewrite (a column type change) during a backup must not leave
// the table empty in the archive. The backup locks every table it dumps right
// after its snapshot, so the rewrite waits for it.
func TestBackupKeepsRowsOfATableRewrittenMeanwhile(t *testing.T) {
	in := buildSnapInstance(t)
	ctx := context.Background()
	sch, tb := in.s.physical(in.tasks.ID)
	var points string
	if err := in.s.pool.QueryRow(ctx, `SELECT physical_name FROM deskdb.fields WHERE id = $1`, in.points.ID).Scan(&points); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []backup.Scope{backup.OneBase(in.base.ID), backup.Instance()} {
		w := &slowWriter{started: make(chan struct{}), release: make(chan struct{})}
		type outcome struct {
			res *backup.Result
			err error
		}
		done := make(chan outcome, 1)
		go func() {
			res, err := in.s.engine(in.dataDir).Backup(ctx, w, scope)
			done <- outcome{res, err}
		}()
		<-w.started
		// What DeskDB does for a number format change: a rewrite.
		err := pgx.BeginFunc(ctx, in.s.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '1s'"); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "ALTER TABLE "+pgx.Identifier{sch, tb}.Sanitize()+" ALTER COLUMN "+pgx.Identifier{points}.Sanitize()+" TYPE numeric(20,4)")
			return err
		})
		if err == nil {
			t.Error("a table rewrite went through while the backup was running")
		}
		close(w.release)
		out := <-done
		if out.err != nil {
			t.Fatalf("backup: %v", out.err)
		}
		found := false
		for _, tr := range out.res.Trailer.Tables {
			if tr.Schema == sch && tr.Table == tb {
				found = true
				if tr.Rows != int64(len(in.records)) {
					t.Fatalf("the archive holds %d rows of the rewritten table, want %d", tr.Rows, len(in.records))
				}
			}
		}
		if !found {
			t.Fatal("the table is not in the archive")
		}
	}
}

// D3: a base with a webhook-triggered automation can be forked. The copy's
// secrets and webhook token are not carried over (they are bound to the
// source automation's id); saving the copy gives it a webhook URL of its own.
func TestForkOfABaseWithAWebhookAutomation(t *testing.T) {
	dataDir := t.TempDir()
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.DataDir = dataDir
		cfg.Limits.RequestsPerMinute = 1_000_000
	})
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Ops")
	log := createTable(admin, base.ID, "Log")
	entry := primary(admin, log)
	src := createAutomation(admin, base.ID, api.AutomationInput{
		Name: "Inbound", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "webhook.received", RequireSignature: true},
		Actions: []api.AutomationAction{{Type: "record.create", TableID: &log.ID,
			Values: values(entry, ref("trigger.body.name"))}},
	})
	if src.Webhook == nil {
		t.Fatal("the source automation has no webhook URL")
	}
	var run snapshots.SnapshotRun
	admin.ok(http.MethodPost, url("bases", base.ID.String(), "snapshots"), map[string]string{"name": "s"}, &run)
	run = waitSnapRun(t, admin, run.ID)
	var fr snapshots.SnapshotRun
	admin.ok(http.MethodPost, url("snapshots", run.SnapshotID.String(), "fork"), map[string]any{"name": "F"}, &fr)
	fr = waitSnapRun(t, admin, fr.ID)
	if fr.State != "done" || fr.ResultBaseID == nil {
		t.Fatalf("fork: %+v", fr)
	}
	var list []api.Automation
	admin.ok(http.MethodGet, url("bases", fr.ResultBaseID.String(), "automations"), nil, &list)
	if len(list) != 1 {
		t.Fatalf("the fork has %d automations", len(list))
	}
	copied := list[0]
	if copied.Enabled || copied.Webhook != nil {
		t.Fatalf("forked automation = %+v, want it off and without a webhook URL", copied)
	}
	var sealed, hook int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(secrets), count(hook_token_hash) FROM deskdb.automations WHERE id = $1`, copied.ID).Scan(&sealed, &hook); err != nil {
		t.Fatal(err)
	}
	if sealed != 0 || hook != 0 {
		t.Fatalf("the fork carried sealed secrets (%d) or the token hash (%d)", sealed, hook)
	}
	// Saving it again makes a webhook URL of its own.
	var saved api.Automation
	admin.ok(http.MethodPatch, url("automations", copied.ID.String()), map[string]any{"enabled": true}, &saved)
	if saved.Webhook == nil || saved.Webhook.URL == src.Webhook.URL {
		t.Fatalf("the saved copy's webhook = %+v, want a new URL", saved.Webhook)
	}
	var again api.Automation
	admin.ok(http.MethodGet, url("automations", src.ID.String()), nil, &again)
	if again.Webhook == nil || again.Webhook.URL != src.Webhook.URL {
		t.Fatal("the source automation's webhook URL changed")
	}
}

// D7: a fork rewrites ids in the base's metadata and in id-bearing columns,
// never inside what people typed.
func TestForkLeavesIdsInsideUserTextAlone(t *testing.T) {
	in := buildSnapInstance(t)
	admin := in.admin
	legacy := addField(admin, in.tasks.ID, "Legacy ref", "text", nil)
	notes := addField(admin, in.tasks.ID, "Old notes", "longText", nil)
	rec := in.records[0].ID
	text := rec.String()
	long := "workspace " + in.ws.ID.String() + ", field " + strings.ReplaceAll(in.points.ID.String(), "-", "") + ", record " + rec.String()
	updateRecords(admin, in.tasks.ID, api.RecordPatch{ID: rec, Values: map[string]any{
		legacy.ID.String(): text, notes.ID.String(): long}})
	snap := in.take("ids")

	var other api.WorkspaceInfo
	admin.ok(http.MethodPost, url("workspaces"), map[string]string{"name": "Elsewhere"}, &other)
	var run snapshots.SnapshotRun
	admin.ok(http.MethodPost, url("snapshots", snap.ID.String(), "fork"), map[string]any{"name": "Copy", "workspaceId": other.ID}, &run)
	if run = waitSnapRun(t, admin, run.ID); run.State != "done" || run.ResultBaseID == nil {
		t.Fatalf("fork run = %+v", run)
	}
	var ftasks api.Table
	for _, tb := range listTables(admin, *run.ResultBaseID) {
		if tb.Name == "Tasks" {
			ftasks = getTable(admin, tb.ID)
		}
	}
	fl, fn, ff := fieldNamed(admin, ftasks, "Legacy ref"), fieldNamed(admin, ftasks, "Old notes"), fieldNamed(admin, ftasks, "Files")
	seen := false
	for _, r := range recordsOf(admin, ftasks.ID) {
		if r.Values[fl.ID.String()] == nil {
			continue
		}
		seen = true
		if r.ID == rec {
			t.Fatal("the record kept its id")
		}
		if got := r.Values[fl.ID.String()]; got != text {
			t.Errorf("text cell = %v, want %v", got, text)
		}
		if got := r.Values[fn.ID.String()]; got != long {
			t.Errorf("long text cell = %v, want %v", got, long)
		}
		// The attachment list, an id-bearing column, points at the copy.
		files, _ := r.Values[ff.ID.String()].([]any)
		if len(files) != 1 {
			t.Fatalf("files in the fork = %v", files)
		}
		if id, _ := files[0].(map[string]any)["id"].(string); id == "" || id == in.file.ID.String() {
			t.Fatalf("the forked attachment id = %q, want a new one", id)
		}
	}
	if !seen {
		t.Fatal("the record with the text cells is missing from the fork")
	}
}

// D8: tables, fields and views that were in the trash when a snapshot was
// taken come back from a restore or a fork with a trash entry, so they can be
// restored or purged.
func TestTrashedThingsKeepATrashEntryAfterRestoreAndFork(t *testing.T) {
	in := buildSnapInstance(t)
	admin := in.admin
	old := createTable(admin, in.base.ID, "Old")
	gone := addField(admin, in.tasks.ID, "Gone", "text", nil)
	view := createView(admin, in.tasks.ID, "Hidden")
	admin.send(http.MethodDelete, url("tables", old.ID.String()), nil).wantStatus(http.StatusNoContent)
	admin.send(http.MethodDelete, url("fields", gone.ID.String()), nil).wantStatus(http.StatusNoContent)
	admin.send(http.MethodDelete, url("views", view.ID.String()), nil).wantStatus(http.StatusNoContent)
	snap := in.take("with trash")

	trashOf := func() map[uuid.UUID]api.TrashItem {
		var items []api.TrashItem
		admin.ok(http.MethodGet, url("workspaces", in.ws.ID.String(), "trash"), nil, &items)
		out := map[uuid.UUID]api.TrashItem{}
		for _, it := range items {
			out[it.ObjectID] = it
		}
		return out
	}

	// Restore over the base: the three are in the trash again.
	var rr snapshots.SnapshotRun
	admin.ok(http.MethodPost, url("snapshots", snap.ID.String(), "restore"), nil, &rr)
	if rr = waitSnapRun(t, admin, rr.ID); rr.State != "done" {
		t.Fatalf("restore: %+v", rr)
	}
	items := trashOf()
	for _, id := range []uuid.UUID{old.ID, gone.ID, view.ID} {
		if _, ok := items[id]; !ok {
			t.Fatalf("%s has no trash entry after the restore (%d entries)", id, len(items))
		}
	}
	admin.ok(http.MethodPost, url("trash", items[gone.ID].ID.String(), "restore"), nil, nil)
	fieldNamed(admin, getTable(admin, in.tasks.ID), "Gone")
	admin.send(http.MethodDelete, url("trash", items[old.ID].ID.String()), nil).wantStatus(http.StatusNoContent)

	// Fork: the copies of what was trashed are in the trash of the new base.
	var fr snapshots.SnapshotRun
	admin.ok(http.MethodPost, url("snapshots", snap.ID.String(), "fork"), map[string]any{"name": "Copy"}, &fr)
	if fr = waitSnapRun(t, admin, fr.ID); fr.State != "done" || fr.ResultBaseID == nil {
		t.Fatalf("fork: %+v", fr)
	}
	var forkTables []uuid.UUID
	if err := pgx.BeginFunc(context.Background(), in.s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT id FROM deskdb.tables WHERE base_id = $1`, *fr.ResultBaseID)
		if err != nil {
			return err
		}
		forkTables, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, it := range trashOf() {
		if it.ParentID == nil {
			continue
		}
		if *it.ParentID == *fr.ResultBaseID {
			kinds[it.Kind]++
		}
		for _, tb := range forkTables {
			if *it.ParentID == tb {
				kinds[it.Kind]++
			}
		}
	}
	if kinds["table"] != 1 || kinds["field"] != 1 || kinds["view"] != 1 {
		t.Fatalf("trash entries of the fork by kind = %v, want one table, field and view", kinds)
	}
	for _, it := range trashOf() {
		if it.Kind == "table" && it.ParentID != nil && *it.ParentID == *fr.ResultBaseID {
			admin.send(http.MethodDelete, url("trash", it.ID.String()), nil).wantStatus(http.StatusNoContent)
		}
	}
}

// D9: archives record the data layout; one from a newer layout is refused,
// base archives (snapshots) included.
func TestArchivesRecordTheDataLayout(t *testing.T) {
	in := buildSnapInstance(t)
	ctx := context.Background()
	eng := in.s.engine(in.dataDir)
	for _, scope := range []backup.Scope{backup.OneBase(in.base.ID), backup.Instance()} {
		path, res := writeArchive(t, eng, scope)
		if res.Manifest.LayoutVersion != db.LayoutVersion {
			t.Fatalf("%s archive records layout %d, want %d", res.Manifest.Scope.Kind, res.Manifest.LayoutVersion, db.LayoutVersion)
		}
		newer := rewriteArchive(t, path, func(m *backup.Manifest) { m.LayoutVersion = db.LayoutVersion + 1 })
		opts := backup.RestoreOptions{TargetSchema: "b_layout"}
		if scope.Base == nil {
			opts = backup.RestoreOptions{ForceReplace: true}
		}
		if _, err := eng.Preflight(ctx, openArchive(t, newer), opts); !errors.Is(err, db.ErrLayoutNewer) {
			t.Fatalf("%s archive of a newer layout: %v", res.Manifest.Scope.Kind, err)
		}
	}
	// An archive from before the layout was recorded is layout 1 and restores.
	path, _ := writeArchive(t, eng, backup.OneBase(in.base.ID))
	older := rewriteArchive(t, path, func(m *backup.Manifest) { m.LayoutVersion = 0 })
	if _, err := eng.Restore(ctx, openArchive(t, older), backup.RestoreOptions{TargetSchema: "b_layout"}); err != nil {
		t.Fatalf("restore of an archive without a layout: %v", err)
	}
}

// D10: an instance backup reports files that the snapshot's rows refer to but
// that are gone from storage, and leaves out files still being uploaded.
func TestInstanceBackupReportsMissingAndSkipsPartialFiles(t *testing.T) {
	in := buildSnapInstance(t)
	root := filepath.Join(in.dataDir, "attachments")
	// Uploads leave no temporary file behind.
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(d.Name(), attachments.UploadTempPrefix) {
			t.Errorf("a temporary upload file was left: %s", p)
		}
		return nil
	})
	key := in.ws.ID.String() + "/" + in.file.ID.String()
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(key))); err != nil {
		t.Fatal(err)
	}
	partial := in.ws.ID.String() + "/" + attachments.UploadTempPrefix + "abc"
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(partial)), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, res := writeArchive(t, in.s.engine(in.dataDir), backup.Instance())
	if !slices.Contains(res.Trailer.MissingFiles, key) {
		t.Fatalf("missing files = %v, want %s", res.Trailer.MissingFiles, key)
	}
	for _, e := range res.Trailer.Entries {
		if strings.Contains(e.Name, attachments.UploadTempPrefix) {
			t.Fatalf("the archive holds a file that was still being written: %s", e.Name)
		}
	}
	if w := backup.MissingFilesWarning(res.Trailer); !strings.Contains(w, key) {
		t.Fatalf("warning = %q", w)
	}
}

// D5: the pre-upgrade free-disk check counts the attachment directory (with
// the stored snapshots), which the backup copies as it is.
func TestUpgradeDiskCheckCountsAttachments(t *testing.T) {
	pool, _ := m3Fixture(t, "up12")
	ctx := context.Background()
	dir := t.TempDir()
	free, _, _, _ := fsinfo.Usage(dir)
	if free < 0 {
		t.Skip("free space is not known on this platform")
	}
	// A sparse file: as big as the free space, without using any.
	big := filepath.Join(dir, "attachments", "snapshots", uuid.NewString(), "big.tar.gz")
	if err := os.MkdirAll(filepath.Dir(big), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(free); err != nil {
		t.Skipf("cannot create a sparse file: %v", err)
	}
	_ = f.Close()

	var out bytes.Buffer
	_, err = upgrade.Run(ctx, upgradeOptions(pool, dir, &out))
	if err == nil || !strings.Contains(err.Error(), "free disk") || !strings.Contains(err.Error(), "attachment files") {
		t.Fatalf("upgrade with too little room for the attachments: %v\n%s", err, out.String())
	}
	if err := os.Remove(big); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if _, err := upgrade.Run(ctx, upgradeOptions(pool, dir, &out)); err != nil {
		t.Fatalf("upgrade: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "attachment files") {
		t.Fatalf("the check does not mention the attachment files:\n%s", out.String())
	}
}

// D6: one base's failing daily snapshot neither fails the job nor makes the
// other bases snapshot again; a base with today's snapshot is skipped.
func TestDailySnapshotFailureStaysWithItsBase(t *testing.T) {
	in := buildSnapInstance(t)
	ctx := context.Background()
	other := createBase(in.admin, in.ws.ID, "Broken")
	for _, b := range []uuid.UUID{in.base.ID, other.ID} {
		in.admin.ok(http.MethodPut, url("bases", b.String(), "snapshot-settings"), map[string]any{"daily": true, "retention": 7}, nil)
	}
	// A base whose schema is gone, so that pg_dump fails for its snapshot.
	broken := in.s.schemaOf(other.ID)
	if _, err := in.s.pool.Exec(ctx, `DROP SCHEMA `+pgx.Identifier{broken}.Sanitize()+` CASCADE`); err != nil {
		t.Fatal(err)
	}
	count := func(base uuid.UUID, state string) int {
		return in.s.count(`SELECT count(*) FROM deskdb.base_snapshots WHERE kind = 'daily' AND state = '` + state + `' AND base_id = '` + base.String() + `'`)
	}
	for run := 1; run <= 2; run++ {
		if err := in.s.app.Snapshots.RunDaily(ctx); err != nil {
			t.Fatalf("run %d: the daily job failed: %v", run, err)
		}
		if n := count(in.base.ID, "ready"); n != 1 {
			t.Fatalf("run %d: the healthy base has %d daily snapshots, want 1", run, n)
		}
		if n := count(other.ID, "failed"); n != 1 {
			t.Fatalf("run %d: the broken base has %d failed daily snapshots, want 1", run, n)
		}
		if n := count(other.ID, "ready"); n != 0 {
			t.Fatalf("run %d: the broken base has %d ready daily snapshots", run, n)
		}
		var msg string
		if err := in.s.pool.QueryRow(ctx, `SELECT error FROM deskdb.base_snapshots WHERE base_id = $1 AND state = 'failed'`, other.ID).Scan(&msg); err != nil || !strings.Contains(msg, "pg_dump") {
			t.Fatalf("run %d: the failed snapshot says %q (%v), want pg_dump's error", run, msg, err)
		}
		if n := in.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'snapshot.daily_failed'`); n != run {
			t.Fatalf("run %d: %d snapshot.daily_failed events", run, n)
		}
	}
}

// D1: a snapshot taken while a field conversion backfills leaves out the
// conversion's column and trigger, so the restored table and a fork accept
// writes, and the fork is not tied to the source's conversion.
func TestSnapshotTakenDuringAFieldConversion(t *testing.T) {
	dataDir := t.TempDir()
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.DataDir = dataDir
		cfg.BackfillThreshold = 100
		cfg.Limits.JobWorkers = 4
		cfg.Limits.RequestsPerMinute = 1_000_000
		cfg.Limits.UserRequestsPerMinute = 1_000_000
	})
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Backfill")
	table := createTable(admin, base.ID, "Rows")
	code := addField(admin, table.ID, "Code", "text", nil)
	var inputs []api.RecordInput
	for n := 1; n <= 300; n++ {
		inputs = append(inputs, api.RecordInput{Values: map[string]any{code.ID.String(): strconv.Itoa(n)}})
	}
	addRecordsWith(admin, table.ID, inputs)
	b := bigSetup{s: s, admin: admin, ws: ws, table: getTable(admin, table.ID), code: code, rows: 300}
	h := holdAt(b, "backfill", 100, nil)
	b.start(code)
	h.waitReached(t)

	var run snapshots.SnapshotRun
	admin.ok(http.MethodPost, url("bases", base.ID.String(), "snapshots"), map[string]string{"name": "mid"}, &run)
	run = waitSnapRun(t, admin, run.ID)
	if run.State != "done" {
		t.Fatalf("take: %+v", run)
	}
	h.release()
	b.wait(code, "done")
	ctx := context.Background()
	convTriggers := func(schema string) int {
		var n int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM pg_trigger tg JOIN pg_class c ON c.oid = tg.tgrelid
			WHERE c.relnamespace = $1::regnamespace AND tg.tgfoid = 'deskdb.conversion_note_write'::regproc`, schema).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	dirty := func() int {
		var n int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.field_conversion_dirty`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Fork: writes work and log nothing for the source's conversion.
	var fr snapshots.SnapshotRun
	admin.ok(http.MethodPost, url("snapshots", run.SnapshotID.String(), "fork"), map[string]any{"name": "F"}, &fr)
	fr = waitSnapRun(t, admin, fr.ID)
	if fr.State != "done" || fr.ResultBaseID == nil {
		t.Fatalf("fork: %+v", fr)
	}
	forkSchema := s.schemaOf(*fr.ResultBaseID)
	if n := convTriggers(forkSchema); n != 0 {
		t.Fatalf("the fork has %d conversion triggers", n)
	}
	var ft api.TableSummary
	for _, tt := range listTables(admin, *fr.ResultBaseID) {
		if tt.Name == "Rows" {
			ft = tt
		}
	}
	admin.send(http.MethodPost, url("tables", ft.ID.String(), "records"),
		map[string]any{"records": []any{map[string]any{"values": map[string]any{}}}}).wantStatus(http.StatusCreated)
	fsch, ftb := s.physical(ft.ID)
	if _, err := s.pool.Exec(ctx, `UPDATE `+pgx.Identifier{fsch, ftb}.Sanitize()+` SET `+s.colOf(ft.ID, "Code")+` = `+s.colOf(ft.ID, "Code")); err != nil {
		t.Fatalf("update in the fork: %v", err)
	}
	if n := dirty(); n != 0 {
		t.Fatalf("writes in the fork left %d rows in field_conversion_dirty", n)
	}
	// The snapshot's field is the text field it was.
	if got := fieldByName(t, getTable(admin, ft.ID), "Code"); got.Type != "text" {
		t.Fatalf("the forked field is %s, want text", got.Type)
	}

	// Restore: the base takes writes again.
	var rr snapshots.SnapshotRun
	admin.ok(http.MethodPost, url("snapshots", run.SnapshotID.String(), "restore"), nil, &rr)
	rr = waitSnapRun(t, admin, rr.ID)
	if rr.State != "done" {
		t.Fatalf("restore: %+v", rr)
	}
	if n := convTriggers(s.schemaOf(base.ID)); n != 0 {
		t.Fatalf("the restored base has %d conversion triggers", n)
	}
	admin.send(http.MethodPost, url("tables", table.ID.String(), "records"),
		map[string]any{"records": []any{map[string]any{"values": map[string]any{code.ID.String(): "301"}}}}).wantStatus(http.StatusCreated)
	sch, tb := s.physical(table.ID)
	if _, err := s.pool.Exec(ctx, `INSERT INTO `+pgx.Identifier{sch, tb}.Sanitize()+` DEFAULT VALUES`); err != nil {
		t.Fatalf("insert after the restore: %v", err)
	}
	if got := fieldByName(t, getTable(admin, table.ID), "Code"); got.Type != "text" {
		t.Fatalf("the restored field is %s, want text", got.Type)
	}
	// The field converts again from the restored state.
	b.table = getTable(admin, table.ID)
	b.start(code)
	b.wait(code, "done")
}
