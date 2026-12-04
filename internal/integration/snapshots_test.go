package integration

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/snapshots"
)

type snapInstance struct {
	s       *server
	admin   *client
	ws      api.WorkspaceInfo
	dataDir string
	base    api.Base
	tasks   api.Table
	people  api.Table
	points  api.Field
	code    api.Field
	files   api.Field
	records []api.Record
	file    api.Attachment
	main    string
}

func buildSnapInstance(t *testing.T) *snapInstance {
	t.Helper()
	dataDir := t.TempDir()
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.DataDir = dataDir
		cfg.Limits.RequestsPerMinute = 1000000
	})
	admin, ws := s.admin()
	in := &snapInstance{s: s, admin: admin, ws: ws, dataDir: dataDir}
	in.base = createBase(admin, ws.ID, "Projects")
	in.tasks = createTable(admin, in.base.ID, "Tasks")
	in.people = createTable(admin, in.base.ID, "People")
	in.points = addField(admin, in.tasks.ID, "Points", "number", nil)
	in.code = addField(admin, in.tasks.ID, "Code", "text", nil)
	admin.ok(http.MethodPatch, url("fields", in.code.ID.String()), map[string]bool{"unique": true}, nil)
	addField(admin, in.tasks.ID, "Total", "formula", map[string]any{"formula": "{Points} * 2"})
	in.files = addField(admin, in.tasks.ID, "Files", "attachment", nil)
	owners := addField(admin, in.tasks.ID, "Owners", "link", linkBody(in.people.ID, "", ""))
	people := addRecords(admin, in.people, "Ada", "Grace")
	in.main = primary(admin, in.tasks).ID.String()
	in.records = addRecordsWith(admin, in.tasks.ID, []api.RecordInput{
		{Values: map[string]any{in.main: "Write docs", in.points.ID.String(): 3, in.code.ID.String(): "A-1"}},
		{Values: map[string]any{in.main: "Ship it", in.points.ID.String(): 5, in.code.ID.String(): "A-2"}},
	})
	updateRecords(admin, in.tasks.ID, api.RecordPatch{ID: in.records[0].ID,
		Values: map[string]any{owners.ID.String(): []string{people[0].ID.String()}}})
	path := url("tables", in.tasks.ID.String(), "records", in.records[0].ID.String(), "fields", in.files.ID.String(), "attachments")
	up := uploadAttachment(admin, path, "hello.txt", []byte("hello from the snapshot"))
	up.wantStatus(http.StatusCreated)
	up.into(&in.file)
	return in
}

func (in *snapInstance) snapshots(c *client, baseID uuid.UUID) []snapshots.SnapshotInfo {
	var out []snapshots.SnapshotInfo
	c.ok(http.MethodGet, url("bases", baseID.String(), "snapshots"), nil, &out)
	return out
}

func waitSnapRun(t *testing.T, c *client, id uuid.UUID) snapshots.SnapshotRun {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		var run snapshots.SnapshotRun
		if r := c.send(http.MethodGet, url("snapshot-runs", id.String()), nil); r.status == http.StatusOK {
			r.into(&run)
		} else if r.status != http.StatusTooManyRequests {
			t.Fatalf("poll: %d %s", r.status, r.body)
		}
		if run.State == "done" || run.State == "failed" {
			return run
		}
		if time.Now().After(deadline) {
			t.Fatalf("the run is still %s (%s, %d%%)", run.State, run.Phase, run.Percent)
		}
		time.Sleep(150 * time.Millisecond)
	}
}

func (in *snapInstance) take(name string) snapshots.SnapshotInfo {
	in.s.t.Helper()
	var run snapshots.SnapshotRun
	in.admin.ok(http.MethodPost, url("bases", in.base.ID.String(), "snapshots"), map[string]string{"name": name}, &run)
	if run = waitSnapRun(in.s.t.(*testing.T), in.admin, run.ID); run.State != "done" {
		in.s.t.Fatalf("taking the snapshot failed: %s", run.Error)
	}
	for _, sn := range in.snapshots(in.admin, in.base.ID) {
		if sn.ID == *run.SnapshotID {
			return sn
		}
	}
	in.s.t.Fatal("the snapshot is not listed")
	return snapshots.SnapshotInfo{}
}

func recordsOf(c *client, tableID uuid.UUID) []api.Record {
	return query(c, tableID, api.RecordsQuery{}).Records
}

func TestSnapshotRestoreGivesBackTheSnapshotsData(t *testing.T) {
	in := buildSnapInstance(t)
	admin := in.admin
	grid := createView(admin, in.tasks.ID, "Shared grid")
	var link struct{ Path string }
	admin.ok(http.MethodPost, url("views", grid.ID.String(), "link"), map[string]any{}, &link)

	snap := in.take("Before the mess")
	if snap.SizeBytes <= 0 || snap.AuthorName != adminName || snap.Kind != "manual" {
		t.Fatalf("snapshot = %+v", snap)
	}
	want := recordsOf(admin, in.tasks.ID)

	// Edit: change, delete, add records, add a table and a view.
	updateRecords(admin, in.tasks.ID, api.RecordPatch{ID: in.records[1].ID, Values: map[string]any{in.main: "Changed"}})
	deleteRecords(admin, in.tasks.ID, in.records[0].ID)
	addRecords(admin, in.tasks, "Brand new")
	extra := createTable(admin, in.base.ID, "Extra")
	later := createView(admin, in.tasks.ID, "Made later")
	var laterLink struct{ Path string }
	admin.ok(http.MethodPost, url("views", later.ID.String(), "link"), map[string]any{}, &laterLink)
	// A member added after the snapshot must stay a member.
	in.s.addAccount("grace@example.org", "Grace")

	var run snapshots.SnapshotRun
	admin.ok(http.MethodPost, url("snapshots", snap.ID.String(), "restore"), nil, &run)
	run = waitSnapRun(t, admin, run.ID)
	if run.State != "done" || run.SafetySnapshotID == nil {
		t.Fatalf("restore run = %+v", run)
	}

	got := recordsOf(admin, in.tasks.ID)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("records after the restore differ from the snapshot:\n got %+v\nwant %+v", got, want)
	}
	// The attachment of a restored record is still readable.
	path := url("tables", in.tasks.ID.String(), "records", in.records[0].ID.String(), "fields", in.files.ID.String(), "attachments")
	var ticket struct{ URL string }
	admin.ok(http.MethodPost, path+"/ticket", map[string]any{"attachmentId": in.file.ID}, &ticket)
	if r := admin.send(http.MethodGet, ticket.URL, nil); r.status != http.StatusOK || string(r.body) != "hello from the snapshot" {
		t.Fatalf("restored attachment: %d %q", r.status, r.body)
	}
	for _, tb := range listTables(admin, in.base.ID) {
		if tb.ID == extra.ID {
			t.Fatal("a table made after the snapshot survived the restore")
		}
	}
	// The base keeps its id; the shared link of an existing view works, the
	// one of a view that is gone is gone.
	if b := (api.Base{}); true {
		admin.ok(http.MethodGet, url("bases", in.base.ID.String()), nil, &b)
		if b.ID != in.base.ID || b.Name != "Projects" {
			t.Fatalf("base = %+v", b)
		}
	}
	if r := in.s.count(`SELECT count(*) FROM deskdb.view_links WHERE view_id = $1`, grid.ID); r != 1 {
		t.Fatalf("share link of a surviving view: %d rows", r)
	}
	if r := in.s.count(`SELECT count(*) FROM deskdb.view_links WHERE view_id = $1`, later.ID); r != 0 {
		t.Fatalf("share link of a vanished view: %d rows", r)
	}
	// History notes the restore, and the safety snapshot can undo it.
	if n := in.s.count(`SELECT count(*) FROM deskdb.record_history WHERE record_id = $1 AND action = 'restore'`, in.records[1].ID); n != 1 {
		t.Fatalf("restore notes in the history of a record: %d", n)
	}
	list := in.snapshots(admin, in.base.ID)
	var safety *snapshots.SnapshotInfo
	for i := range list {
		if list[i].ID == *run.SafetySnapshotID {
			safety = &list[i]
		}
	}
	if safety == nil || safety.Kind != "pre_restore" || safety.State != "ready" {
		t.Fatalf("pre-restore snapshot = %+v", safety)
	}
	// Undo: restoring the safety snapshot brings back the edits.
	admin.ok(http.MethodPost, url("snapshots", safety.ID.String(), "restore"), nil, &run)
	if run = waitSnapRun(t, admin, run.ID); run.State != "done" {
		t.Fatalf("undo failed: %s", run.Error)
	}
	found := false
	for _, r := range recordsOf(admin, in.tasks.ID) {
		if r.ID == in.records[1].ID && r.Values[in.main] == "Changed" {
			found = true
		}
	}
	if !found {
		t.Fatal("undoing the restore did not bring back the edit")
	}
	// The base is editable again and the marker is gone.
	addRecords(admin, in.tasks, "After the restore")
	if n := in.s.count(`SELECT count(*) FROM deskdb.bases WHERE id = $1 AND restore_started_at IS NOT NULL`, in.base.ID); n != 0 {
		t.Fatal("the restore marker is still set")
	}
	for _, action := range []string{"snapshot.take", "snapshot.restore"} {
		if n := in.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = $1`, action); n == 0 {
			t.Errorf("no %s audit event", action)
		}
	}
}

func TestSnapshotForkIsIndependentOfItsSource(t *testing.T) {
	in := buildSnapInstance(t)
	admin := in.admin
	snap := in.take("To fork")
	var run snapshots.SnapshotRun
	admin.ok(http.MethodPost, url("snapshots", snap.ID.String(), "fork"), map[string]any{"name": "The fork"}, &run)
	if run = waitSnapRun(t, admin, run.ID); run.State != "done" || run.ResultBaseID == nil {
		t.Fatalf("fork run = %+v", run)
	}
	fork := *run.ResultBaseID
	if fork == in.base.ID {
		t.Fatal("the fork has the source's id")
	}
	var b api.Base
	admin.ok(http.MethodGet, url("bases", fork.String()), nil, &b)
	if b.Name != "The fork" || b.WorkspaceID != in.ws.ID {
		t.Fatalf("fork base = %+v", b)
	}
	tbs := listTables(admin, fork)
	if len(tbs) != len(listTables(admin, in.base.ID)) {
		t.Fatalf("fork has %d tables", len(tbs))
	}
	var ftasks api.Table
	for _, tb := range tbs {
		if tb.Name == "Tasks" {
			ftasks = getTable(admin, tb.ID)
		}
		if tb.ID == in.tasks.ID || tb.ID == in.people.ID {
			t.Fatal("a table id was reused")
		}
	}
	srcRecs, forkRecs := recordsOf(admin, in.tasks.ID), recordsOf(admin, ftasks.ID)
	if len(forkRecs) != len(srcRecs) {
		t.Fatalf("fork has %d records, source %d", len(forkRecs), len(srcRecs))
	}
	for _, r := range forkRecs {
		for _, o := range srcRecs {
			if r.ID == o.ID {
				t.Fatal("a record id was reused")
			}
		}
	}
	// The formula computes in the fork, the unique field still refuses
	// duplicates, and the file has a copy of its own.
	total := fieldNamed(admin, ftasks, "Total")
	pts := fieldNamed(admin, ftasks, "Points")
	code := fieldNamed(admin, ftasks, "Code")
	var first api.Record
	for _, r := range forkRecs {
		if r.Values[fieldNamed(admin, ftasks, primaryName).ID.String()] == "Write docs" {
			first = r
		}
	}
	if first.Values[total.ID.String()] != float64(6) {
		t.Fatalf("formula in the fork = %v", first.Values[total.ID.String()])
	}
	dup := admin.send(http.MethodPost, url("tables", ftasks.ID.String(), "records"), api.RecordsCreate{
		Records: []api.RecordInput{{Values: map[string]any{code.ID.String(): "A-1"}}}})
	if dup.status != http.StatusConflict && dup.status != http.StatusUnprocessableEntity && dup.status != http.StatusBadRequest {
		t.Fatalf("a duplicate unique value in the fork answered %d: %s", dup.status, dup.body)
	}
	if n := in.s.count(`SELECT count(*) FROM deskdb.view_links`); n != 0 {
		t.Fatalf("share links copied: %d", n)
	}
	// Independence: edit the fork, the source does not change, and vice versa.
	updateRecords(admin, ftasks.ID, api.RecordPatch{ID: first.ID, Values: map[string]any{pts.ID.String(): 100}})
	for _, r := range recordsOf(admin, in.tasks.ID) {
		if r.ID == in.records[0].ID && r.Values[in.points.ID.String()] != float64(3) {
			t.Fatal("editing the fork changed the source")
		}
	}
	updateRecords(admin, in.tasks.ID, api.RecordPatch{ID: in.records[1].ID, Values: map[string]any{in.points.ID.String(): 77}})
	for _, r := range recordsOf(admin, ftasks.ID) {
		if r.Values[pts.ID.String()] == float64(77) {
			t.Fatal("editing the source changed the fork")
		}
	}
	// Attachments: copied under new ids, as separate stored files.
	for _, r := range srcRecs {
		if r.ID == in.records[0].ID {
			files, _ := r.Values[in.files.ID.String()].([]any)
			if len(files) != 1 {
				t.Fatalf("source files = %v", files)
			}
		}
	}
	files := filepath.Join(in.dataDir, "attachments")
	n := 0
	_ = filepath.WalkDir(files, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Ext(p) != ".gz" && filepath.Base(filepath.Dir(p)) == in.ws.ID.String() {
			n++
		}
		return nil
	})
	if n != 2 {
		t.Fatalf("%d attachment files in the workspace directory, want 2 (one per base)", n)
	}
	if c := in.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'snapshot.fork'`); c != 1 {
		t.Fatalf("fork audit events: %d", c)
	}
	// Deleting the source's snapshot does not touch the fork.
	admin.ok(http.MethodDelete, url("snapshots", snap.ID.String()), nil, nil)
	if len(recordsOf(admin, ftasks.ID)) != 2 {
		t.Fatal("the fork lost records")
	}
	if c := in.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'snapshot.delete'`); c != 1 {
		t.Fatalf("delete audit events: %d", c)
	}
}

func TestSnapshotsAreForOwnersAndAdminsOnly(t *testing.T) {
	in := buildSnapInstance(t)
	snap := in.take("Mine")
	ctx := context.Background()
	for _, role := range []string{"editor", "commenter", "viewer"} {
		email := role + "@example.org"
		in.s.addAccount(email, role)
		if _, err := in.s.pool.Exec(ctx, `
			INSERT INTO deskdb.memberships (workspace_id, user_id, role) SELECT $1, id, $3 FROM deskdb.users WHERE email = $2`,
			in.ws.ID, email, role); err != nil {
			t.Fatal(err)
		}
		c := in.s.signIn(email)
		c.send(http.MethodGet, url("bases", in.base.ID.String(), "snapshots"), nil).wantStatus(http.StatusForbidden)
		c.send(http.MethodPost, url("bases", in.base.ID.String(), "snapshots"), map[string]string{"name": "x"}).wantStatus(http.StatusForbidden)
		c.send(http.MethodPost, url("snapshots", snap.ID.String(), "restore"), nil).wantStatus(http.StatusForbidden)
		c.send(http.MethodPost, url("snapshots", snap.ID.String(), "fork"), map[string]any{}).wantStatus(http.StatusForbidden)
		c.send(http.MethodDelete, url("snapshots", snap.ID.String()), nil).wantStatus(http.StatusForbidden)
	}
	// An outsider finds nothing.
	out := in.s.stranger("out@example.org", "Out")
	out.send(http.MethodGet, url("bases", in.base.ID.String(), "snapshots"), nil).wantStatus(http.StatusNotFound)
	// An admin may.
	in.s.addAccount("admin2@example.org", "Admin two")
	if _, err := in.s.pool.Exec(ctx, `
		INSERT INTO deskdb.memberships (workspace_id, user_id, role) SELECT $1, id, 'admin' FROM deskdb.users WHERE email = 'admin2@example.org'`, in.ws.ID); err != nil {
		t.Fatal(err)
	}
	in.s.signIn("admin2@example.org").ok(http.MethodGet, url("bases", in.base.ID.String(), "snapshots"), nil, nil)
}

func TestSnapshotRestoreDuringConcurrentEditsIsSafe(t *testing.T) {
	in := buildSnapInstance(t)
	admin := in.admin
	snap := in.take("Before")
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	bad := []int{}
	saw409 := false
	defer func() {
		select {
		case <-stop:
		default:
			close(stop)
		}
		wg.Wait()
	}()
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := in.s.signIn(adminEmail)
			for n := 0; ; n++ {
				select {
				case <-stop:
					return
				default:
				}
				r := c.send(http.MethodPatch, url("tables", in.tasks.ID.String(), "records"), api.RecordsUpdate{
					Records: []api.RecordPatch{{ID: in.records[1].ID, Values: map[string]any{in.points.ID.String(): n}}}})
				mu.Lock()
				switch r.status {
				case http.StatusOK:
				case http.StatusConflict:
					saw409 = true
				case http.StatusNotFound, http.StatusTooManyRequests:
				default:
					bad = append(bad, r.status)
				}
				mu.Unlock()
				time.Sleep(40 * time.Millisecond)
			}
		}(i)
	}
	var run snapshots.SnapshotRun
	admin.ok(http.MethodPost, url("snapshots", snap.ID.String(), "restore"), nil, &run)
	run = waitSnapRun(t, admin, run.ID)
	close(stop)
	wg.Wait()
	_ = saw409
	if run.State != "done" {
		t.Fatalf("restore under load failed: %s", run.Error)
	}
	if len(bad) > 0 {
		t.Fatalf("writers saw unexpected statuses %v", bad)
	}
	_ = saw409
	// Consistent afterwards: the base reads, and editing works again.
	if got := recordsOf(admin, in.tasks.ID); len(got) != 2 {
		t.Fatalf("%d records after the restore", len(got))
	}
	updateRecords(admin, in.tasks.ID, api.RecordPatch{ID: in.records[1].ID, Values: map[string]any{in.points.ID.String(): 1}})
}

func TestEditsAreRefusedWithAMessageWhileARestoreRuns(t *testing.T) {
	in := buildSnapInstance(t)
	if _, err := in.s.pool.Exec(context.Background(), `UPDATE deskdb.bases SET restore_started_at = now() WHERE id = $1`, in.base.ID); err != nil {
		t.Fatal(err)
	}
	r := in.admin.send(http.MethodPatch, url("tables", in.tasks.ID.String(), "records"), api.RecordsUpdate{
		Records: []api.RecordPatch{{ID: in.records[1].ID, Values: map[string]any{in.points.ID.String(): 9}}}})
	r.wantStatus(http.StatusConflict)
	if !contains(string(r.body), "restored from a snapshot") {
		t.Fatalf("message = %s", r.body)
	}
	// Other bases are not affected.
	other := createBase(in.admin, in.ws.ID, "Other")
	addRecords(in.admin, firstTable2(in.admin, other.ID), "Fine")
}

func firstTable2(c *client, baseID uuid.UUID) api.Table {
	return getTable(c, firstTable(c, baseID).ID)
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestSnapshotsCountTowardTheQuotaAndGoWithThePurgedBase(t *testing.T) {
	in := buildSnapInstance(t)
	ctx := context.Background()
	before, err := in.s.app.Quota.AttachmentBytes(ctx, in.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	snap := in.take("Counted")
	after, _ := in.s.app.Quota.AttachmentBytes(ctx, in.ws.ID)
	if after != before+snap.SizeBytes {
		t.Fatalf("usage %d -> %d, snapshot is %d bytes", before, after, snap.SizeBytes)
	}
	// A limit below the snapshot's size refuses another one.
	limit := after
	if _, err := in.s.pool.Exec(ctx, `INSERT INTO deskdb.workspace_quotas (workspace_id, max_attachment_bytes) VALUES ($1, $2)
		ON CONFLICT (workspace_id) DO UPDATE SET max_attachment_bytes = $2`, in.ws.ID, limit); err != nil {
		t.Fatal(err)
	}
	var run snapshots.SnapshotRun
	in.admin.ok(http.MethodPost, url("bases", in.base.ID.String(), "snapshots"), map[string]string{"name": "Too big"}, &run)
	if run = waitSnapRun(t, in.admin, run.ID); run.State != "failed" {
		t.Fatalf("a snapshot past the quota ended %s", run.State)
	}
	if _, err := in.s.pool.Exec(ctx, `DELETE FROM deskdb.workspace_quotas`); err != nil {
		t.Fatal(err)
	}

	// Trash and purge the base: the stored archive goes with it.
	key := ""
	if err := in.s.pool.QueryRow(ctx, `SELECT storage_key FROM deskdb.base_snapshots WHERE id = $1`, snap.ID).Scan(&key); err != nil {
		t.Fatal(err)
	}
	stored := filepath.Join(in.dataDir, "attachments", filepath.FromSlash(key))
	if _, err := os.Stat(stored); err != nil {
		t.Fatalf("the archive is not stored: %v", err)
	}
	in.admin.send(http.MethodDelete, url("bases", in.base.ID.String()), nil).wantStatus(http.StatusNoContent)
	item := trashItem(in.admin, in.ws.ID, "base", in.base.ID)
	purge(in.admin, item).wantStatus(http.StatusNoContent)
	if _, err := os.Stat(stored); !os.IsNotExist(err) {
		t.Fatalf("the archive survived the purge: %v", err)
	}
	if n := in.s.count(`SELECT count(*) FROM deskdb.base_snapshots`); n != 0 {
		t.Fatalf("%d snapshot rows survived the purge", n)
	}
}

func TestDailySnapshotsKeepTheConfiguredCount(t *testing.T) {
	in := buildSnapInstance(t)
	in.admin.ok(http.MethodPut, url("bases", in.base.ID.String(), "snapshot-settings"), map[string]any{"daily": true, "retention": 2}, nil)
	for i := 0; i < 3; i++ {
		if err := in.s.app.Snapshots.RunDaily(context.Background()); err != nil {
			t.Fatal(err)
		}
		// One run a day: a base that has today's snapshot is skipped.
		if _, err := in.s.pool.Exec(context.Background(), `UPDATE deskdb.base_snapshots SET created_at = created_at - interval '1 day' WHERE kind = 'daily'`); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	daily := 0
	for _, sn := range in.snapshots(in.admin, in.base.ID) {
		if sn.Kind == "daily" {
			daily++
			if sn.AuthorName != "" {
				t.Fatalf("a daily snapshot has an author: %+v", sn)
			}
		}
	}
	if daily != 2 {
		t.Fatalf("%d daily snapshots kept, want 2", daily)
	}
	in.admin.send(http.MethodPut, url("bases", in.base.ID.String(), "snapshot-settings"), map[string]any{"daily": true, "retention": 0}).wantStatus(http.StatusUnprocessableEntity)
}
