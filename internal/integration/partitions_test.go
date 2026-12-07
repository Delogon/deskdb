package integration

// M7-D03: the partitioned record history and the places that list relations
// (backups, snapshots, restores, the drill, storage, ownership).

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/admin"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/backupops"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/partition"
	"github.com/Delogon/deskdb/internal/snapshots"
)

func init() {
	// Retention records it from the history.prune job, not from a request, so
	// no role case can: TestHistoryReadUndoAndRetentionAcrossPartitions reads
	// the event back and checks its partitions and counts.
	auditedElsewhere[audit.HistoryPartitionsDropped] = "TestHistoryReadUndoAndRetentionAcrossPartitions"
}

// ensureHistoryBack makes the record history's partitions from days ago to
// now, for tests that write entries in the past.
func ensureHistoryBack(t testing.TB, s *server, days int) {
	t.Helper()
	now := time.Now()
	if err := history.EnsureRange(context.Background(), s.pool, now.AddDate(0, 0, -days), now.Add(time.Hour)); err != nil {
		t.Fatalf("make history partitions: %v", err)
	}
}

// historyPartitions lists the partitions of the record history in pool's
// database, oldest first.
func historyPartitions(t testing.TB, pool *pgxpool.Pool) []partition.Partition {
	t.Helper()
	parts, err := partition.New(pool, nil).List(context.Background(), partition.History)
	if err != nil {
		t.Fatal(err)
	}
	return parts
}

// spreadHistory writes one history entry for record a month back, for each
// of months months, so that the history holds at least that many partitions.
func spreadHistory(t testing.TB, s *server, ws, table, record uuid.UUID, months int) {
	t.Helper()
	ensureHistoryBack(t, s, months*31+31)
	if _, err := s.pool.Exec(context.Background(), `
		INSERT INTO deskdb.record_history (workspace_id, table_id, record_id, action, source, changes, created_at)
		SELECT $1, $2, $3, 'update', 'api', '[]'::jsonb, now() - make_interval(months => g)
		FROM generate_series(1, $4) g`, ws, table, record, months); err != nil {
		t.Fatal(err)
	}
	if n := len(historyPartitions(t, s.pool)); n < 24 {
		t.Fatalf("the history has %d partitions", n)
	}
}

// handPartitioned makes a partitioned table in a base schema, as time series
// tables will be, with partitions over three months and a row in each.
func handPartitioned(t testing.TB, pool *pgxpool.Pool, schema string) partition.Spec {
	t.Helper()
	ctx := context.Background()
	e := partition.New(pool, nil)
	s := partition.Spec{Schema: schema, Table: "readings", Key: "at", Kind: partition.KeyTimestamp, Width: partition.WidthMonth}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return e.CreateParent(ctx, tx, s, "id bigint NOT NULL, at timestamptz NOT NULL, v integer, PRIMARY KEY (at, id)")
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := e.Ensure(ctx, s, now.AddDate(0, -2, 0), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO `+pgx.Identifier{schema, "readings"}.Sanitize()+` (id, at, v)
		SELECT g, now() - make_interval(months => g - 1), g * 10 FROM generate_series(1, 3) g`); err != nil {
		t.Fatal(err)
	}
	return s
}

// A write in a month whose partition does not exist (the daily job did not
// run, the maintenance process is down) makes it and succeeds, as the runtime
// role, which does not own the history table.
func TestARecordWriteMakesTheMissingHistoryPartition(t *testing.T) {
	s := start(t)
	ctx := context.Background()
	ada, ws := s.admin()
	table := createTable(ada, createBase(ada, ws.ID, "Desk").ID, "Notes")
	addRecords(ada, table, "Before") // the writer now knows the partition exists

	var user string
	if err := s.pool.QueryRow(ctx, "SELECT current_user").Scan(&user); err != nil {
		t.Fatal(err)
	}
	if user == db.RoleApp {
		if _, err := s.pool.Exec(ctx, "CREATE TABLE deskdb.record_history_p20000101 PARTITION OF deskdb.record_history FOR VALUES FROM ('2000-01-01') TO ('2000-02-01')"); err == nil {
			t.Fatal("the runtime role created a partition of the history itself")
		}
	}

	// The owner takes away the partitions from this month on, keeping their
	// entries aside.
	owner := s.owner()
	monthStart := time.Date(time.Now().UTC().Year(), time.Now().UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	var kept []string
	for _, p := range historyPartitions(t, s.pool) {
		if p.From.Before(monthStart) {
			continue
		}
		kept = append(kept, p.Name)
		for _, stmt := range []string{
			"ALTER TABLE deskdb.record_history DETACH PARTITION deskdb." + p.Name,
			"ALTER TABLE deskdb." + p.Name + " RENAME TO aside_" + p.Name,
		} {
			if _, err := owner.Exec(ctx, stmt); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(kept) < 2 {
		t.Fatalf("partitions from this month on: %v", kept)
	}

	// The record write and its history go through.
	added := addRecords(ada, table, "After")
	if e := recordHistory(ada, table.ID, added[0].ID); len(e) != 1 || e[0].Action != "create" {
		t.Fatalf("history of the new record: %+v", e)
	}
	var made string
	if err := s.pool.QueryRow(ctx, `
		SELECT pg_get_userbyid(c.relowner) FROM pg_class c
		WHERE c.oid = (SELECT tableoid FROM deskdb.record_history WHERE record_id = $1)`, added[0].ID).Scan(&made); err != nil {
		t.Fatal(err)
	}
	if user == db.RoleApp && made == db.RoleApp {
		t.Fatalf("the new partition belongs to %s", made)
	}

	// Put the old entries back.
	for _, name := range kept {
		if _, err := owner.Exec(ctx, "INSERT INTO deskdb.record_history SELECT * FROM deskdb.aside_"+name); err != nil {
			t.Fatal(err)
		}
		if _, err := owner.Exec(ctx, "DROP TABLE deskdb.aside_"+name); err != nil {
			t.Fatal(err)
		}
	}
	if e := recordHistory(ada, table.ID, added[0].ID); len(e) != 1 {
		t.Fatalf("history after putting back: %+v", e)
	}
}

// Reading a record's history, undoing a change and the retention work when
// the entries lie in different partitions.
func TestHistoryReadUndoAndRetentionAcrossPartitions(t *testing.T) {
	f := newChangeFixture(t)
	s := f.s
	ctx := context.Background()
	owner := s.owner()
	ensureHistoryBack(t, s, 520)

	recs, created := f.create(f.ada, "X", "Y")
	changed := f.setPriority(f.ada, 7, recs...)
	// The creation three months back, the update of X two months back and of
	// Y now: the update's entries are in two partitions.
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE deskdb.record_history SET created_at = now() - interval '3 months' WHERE change_id = $1`, []any{created}},
		{`UPDATE deskdb.record_history SET created_at = now() - interval '2 months' WHERE change_id = $1 AND record_id = $2`, []any{changed, recs[0].ID}},
	} {
		if _, err := owner.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	var parts int
	if err := s.pool.QueryRow(ctx, `SELECT count(DISTINCT tableoid) FROM deskdb.record_history WHERE change_id = ANY($1)`,
		[]uuid.UUID{created, changed}).Scan(&parts); err != nil || parts != 3 {
		t.Fatalf("the entries lie in %d partitions: %v", parts, err)
	}

	// Read: newest first, across partitions, also page by page.
	entries := recordHistory(f.ada, f.table.ID, recs[0].ID)
	if len(entries) != 2 || entries[0].Action != "update" || entries[1].Action != "create" {
		t.Fatalf("history of X: %+v", entries)
	}
	var page api.RecordHistoryPage
	f.ada.ok(http.MethodGet, url("tables", f.table.ID.String(), "records", recs[0].ID.String(), "history")+"?limit=1", nil, &page)
	if len(page.Entries) != 1 || page.NextCursor == "" {
		t.Fatalf("first page %+v", page)
	}
	f.ada.ok(http.MethodGet, url("tables", f.table.ID.String(), "records", recs[0].ID.String(), "history")+"?limit=1&cursor="+page.NextCursor, nil, &page)
	if len(page.Entries) != 1 || page.Entries[0].Action != "create" {
		t.Fatalf("second page %+v", page)
	}
	if d := readChange(f.ada, changed); len(d.Diffs) != 2 {
		t.Fatalf("the change shows %d diffs", len(d.Diffs))
	}

	// Undo: both records get their priority back.
	res := undoOK(f.ada, changed, false)
	if res.Undone != 2 || len(res.Conflicts) != 0 {
		t.Fatalf("undo %+v", res)
	}
	if p := f.prioOf("X"); fmt.Sprint(p) != "1" {
		t.Fatalf("X has priority %v after the undo", p)
	}

	// Retention: entries of the table a year and more back, one on each side
	// of the cutoff inside the month it crosses.
	keep := 365 * 24 * time.Hour
	cutoff := time.Now().Add(-keep)
	ages := map[string]time.Time{
		"old":    cutoff.AddDate(0, -3, 0),
		"before": cutoff.Add(-time.Hour),
		"after":  cutoff.Add(time.Hour),
	}
	ids := map[string]uuid.UUID{}
	for name, at := range ages {
		ids[name] = uuid.New()
		if _, err := s.pool.Exec(ctx, `INSERT INTO deskdb.record_history (workspace_id, table_id, record_id, action, source, created_at)
			VALUES ($1, $2, $3, 'update', 'api', $4)`, f.ws.ID, f.table.ID, ids[name], at); err != nil {
			t.Fatal(err)
		}
	}
	oldPart := "record_history_p" + ages["old"].UTC().Format("200601") + "01"
	n, err := history.Prune(ctx, s.pool, keep)
	if err != nil || n < 2 {
		t.Fatalf("pruned %d: %v", n, err)
	}
	for name, want := range map[string]int{"old": 0, "before": 0, "after": 1} {
		var got int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.record_history WHERE record_id = $1`, ids[name]).Scan(&got); err != nil || got != want {
			t.Errorf("%s: %d entries, want %d (%v)", name, got, want, err)
		}
	}
	for _, p := range historyPartitions(t, s.pool) {
		if !p.To.After(cutoff) {
			t.Fatalf("partition %s (to %s) lies before the cutoff and was kept", p.Name, p.To)
		}
	}
	var details []byte
	if err := s.pool.QueryRow(ctx, `SELECT details FROM deskdb.audit_events WHERE action = 'history.partitions.dropped'
		ORDER BY created_at DESC LIMIT 1`).Scan(&details); err != nil {
		t.Fatalf("no audit event: %v", err)
	}
	var ev struct {
		Partitions []struct {
			Name    string
			Entries int64
		}
		Entries int64
	}
	if err := json.Unmarshal(details, &ev); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range ev.Partitions {
		found = found || p.Name == oldPart
	}
	if !found || ev.Entries < 1 {
		t.Fatalf("audit event %s does not name %s", details, oldPart)
	}
	// Recent history is untouched.
	if e := recordHistory(f.ada, f.table.ID, recs[1].ID); len(e) != 3 {
		t.Fatalf("history of Y after the retention: %d entries", len(e))
	}
}

// Backups, restores and the restore drill with a history of 24 partitions
// and more, and a partitioned table in a base schema.
func TestBackupsRestoresAndTheDrillWithPartitions(t *testing.T) {
	in := buildBackupInstance(t)
	ctx := context.Background()
	s := in.s
	orig := s.schemaOf(in.base.ID)
	spreadHistory(t, s, in.ws.ID, in.tasks.ID, in.record.ID, 26)
	hand := handPartitioned(t, s.pool, orig)
	before := len(historyPartitions(t, s.pool))

	// 1. The instance, into an empty database.
	path, res := writeArchive(t, s.engine(in.dataDir), backup.Instance())
	for _, tr := range res.Trailer.Tables {
		if tr.Table == "record_history" || tr.Table == "readings" {
			t.Fatalf("the counts list the partitioned table %s.%s, not its partitions", tr.Schema, tr.Table)
		}
	}
	target := restoreTarget(t, "p1")
	eng := &backup.Engine{Pool: target, Tools: toolsFor(target), DataDir: t.TempDir()}
	if _, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{}); err != nil {
		t.Fatalf("restore the instance: %v", err)
	}
	schemas := append([]string{"deskdb"}, baseSchemas(t, s.pool)...)
	want, got := rowsOf(t, s.owner(), schemas), rowsOf(t, target, schemas)
	for table, rows := range want {
		if !reflect.DeepEqual(rows, got[table]) {
			t.Errorf("%s differs after the instance restore: %d rows, restored %d", table, len(rows), len(got[table]))
		}
	}
	if n := len(historyPartitions(t, target)); n != before {
		t.Fatalf("the restored history has %d partitions, the source %d", n, before)
	}
	// The restored instance writes history and makes partitions as before.
	s2 := startOn(t, target, t.TempDir())
	c2 := s2.signIn(adminEmail)
	addRecords(c2, in.tasks, "After the instance restore")
	if err := partition.New(target, nil).Ensure(ctx, partition.History, time.Now(), time.Now().AddDate(0, 6, 0)); err != nil {
		t.Fatal(err)
	}

	// 2. One base, into a fresh schema of the same database: the partitioned
	// base table comes with its partitions and rows.
	basePath, baseRes := writeArchive(t, s.engine(in.dataDir), backup.OneBase(in.base.ID))
	var historyRows int64
	for _, tr := range baseRes.Trailer.Tables {
		if tr.Schema == "deskdb" && tr.Table == "record_history" {
			historyRows = tr.Rows
		}
	}
	if historyRows < 26 {
		t.Fatalf("the base archive holds %d history entries", historyRows)
	}
	beng := s.engine(t.TempDir())
	if _, err := beng.Restore(ctx, openArchive(t, basePath), backup.RestoreOptions{TargetSchema: "b_pcopy"}); err != nil {
		t.Fatalf("restore into a fresh schema: %v", err)
	}
	copied := hand
	copied.Schema = "b_pcopy"
	if p, err := partition.New(s.pool, nil).List(ctx, copied); err != nil || len(p) != 3 {
		t.Fatalf("partitions of the copy: %v %v", p, err)
	}
	var readings int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM b_pcopy.readings`).Scan(&readings); err != nil || readings != 3 {
		t.Fatalf("%d readings in the copy: %v", readings, err)
	}
	requireBasesOwnEverything(t, s.pool, "after a restore into a fresh schema")

	// 3. The base is destroyed, its history partitions are gone, and it is
	// restored with its metadata: the history's months are made again.
	owner := s.owner()
	for _, stmt := range []string{`DROP SCHEMA "b_pcopy" CASCADE`, `DROP SCHEMA "` + orig + `" CASCADE`} {
		if _, err := owner.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM deskdb.bases WHERE id = $1`, in.base.ID); err != nil {
		t.Fatal(err)
	}
	monthStart := time.Date(time.Now().UTC().Year(), time.Now().UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	for _, p := range historyPartitions(t, s.pool) {
		var n int
		if err := owner.QueryRow(ctx, "SELECT count(*) FROM deskdb."+p.Name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 && p.From.Before(monthStart.AddDate(0, -2, 0)) {
			if _, err := owner.Exec(ctx, "DROP TABLE deskdb."+p.Name); err != nil {
				t.Fatal(err)
			}
		}
	}
	if n := len(historyPartitions(t, s.pool)); n >= 24 {
		t.Fatalf("%d partitions are left; the restore would not need to make any", n)
	}
	if _, err := beng.Restore(ctx, openArchive(t, basePath), backup.RestoreOptions{Metadata: true}); err != nil {
		t.Fatalf("restore with metadata: %v", err)
	}
	var back int64
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.record_history WHERE table_id IN (SELECT id FROM deskdb.tables WHERE base_id = $1)`,
		in.base.ID).Scan(&back); err != nil || back != historyRows {
		t.Fatalf("%d history entries back, want %d: %v", back, historyRows, err)
	}
	if n := len(historyPartitions(t, s.pool)); n < 24 {
		t.Fatalf("%d partitions after the restore", n)
	}
	// 4. The restore drill restores the newest backup into a scratch database
	// and checks it.
	s3 := startOn(t, s.pool, in.dataDir)
	ada := s3.signIn(adminEmail)
	scratchTemplate(s3)
	run := backupAndWait(t, s3, ada)
	d, err := s3.app.Backups.RunDrill(ctx)
	if err != nil || d.Status != backupops.DrillSucceeded || d.Archive != run.Name {
		t.Fatalf("drill: %+v %v", d, err)
	}
}

// A snapshot of a base with a partitioned table, its restore (which notes
// itself in the partitioned history) and a fork from it.
func TestSnapshotsAndForksWithPartitions(t *testing.T) {
	in := buildSnapInstance(t)
	s := in.s
	ctx := context.Background()
	schema := s.schemaOf(in.base.ID)
	spreadHistory(t, s, in.ws.ID, in.tasks.ID, in.records[0].ID, 25)
	handPartitioned(t, s.pool, schema)
	sn := in.take("with partitions")
	entries := len(recordHistory(in.admin, in.tasks.ID, in.records[0].ID))
	stored := s.count(`SELECT count(*) FROM deskdb.record_history WHERE record_id = $1`, in.records[0].ID)

	if _, err := s.pool.Exec(ctx, `DELETE FROM `+pgx.Identifier{schema, "readings"}.Sanitize()+` WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	var run snapshots.SnapshotRun
	in.admin.ok(http.MethodPost, url("snapshots", sn.ID.String(), "restore"), nil, &run)
	if r := waitSnapRun(t, in.admin, run.ID); r.State != "done" {
		t.Fatalf("restore: %s", r.Error)
	}
	var readings int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{schema, "readings"}.Sanitize()).Scan(&readings); err != nil || readings != 3 {
		t.Fatalf("%d readings after the restore: %v", readings, err)
	}
	// The history stays, in its partitions, and notes the restore.
	if e := recordHistory(in.admin, in.tasks.ID, in.records[0].ID); len(e) != entries+1 || e[0].Action != "restore" {
		t.Fatalf("history after the restore: %d entries, newest %+v", len(e), e[0])
	}
	if n := s.count(`SELECT count(*) FROM deskdb.record_history WHERE record_id = $1`, in.records[0].ID); n != stored+1 {
		t.Fatalf("%d entries stored after the restore, %d before", n, stored)
	}

	in.admin.ok(http.MethodPost, url("snapshots", sn.ID.String(), "fork"), map[string]any{"name": "Forked"}, &run)
	r := waitSnapRun(t, in.admin, run.ID)
	if r.State != "done" || r.ResultBaseID == nil {
		t.Fatalf("fork: %+v", r)
	}
	forked := s.schemaOf(*r.ResultBaseID)
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{forked, "readings"}.Sanitize()).Scan(&readings); err != nil || readings != 3 {
		t.Fatalf("%d readings in the fork: %v", readings, err)
	}
	var parts int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM pg_inherits WHERE inhparent = to_regclass($1)`,
		pgx.Identifier{forked, "readings"}.Sanitize()).Scan(&parts); err != nil || parts != 3 {
		t.Fatalf("the fork's table has %d partitions: %v", parts, err)
	}
	requireBasesOwnEverything(t, s.pool, "after a fork")
}

// The storage report counts a partitioned table once, through its
// partitions; ownership checks and the collation check see no partition
// twice; a new table's name never takes a partition's.
func TestStorageAndCatalogueChecksCountPartitionsOnce(t *testing.T) {
	s := start(t)
	ctx := context.Background()
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Sensors")
	createTable(ada, base.ID, "Plain")
	schema := s.schemaOf(base.ID)
	handPartitioned(t, s.pool, schema)

	var want int64
	if err := s.pool.QueryRow(ctx, `SELECT sum(pg_total_relation_size(c.oid))::bigint FROM pg_class c
		WHERE c.relnamespace = $1::regnamespace AND c.relkind = 'r'`, schema).Scan(&want); err != nil {
		t.Fatal(err)
	}
	var report admin.StorageReport
	ada.ok(http.MethodGet, adminURL("storage"), nil, &report)
	var got int64 = -1
	for _, b := range report.LargestBases {
		if b.ID == base.ID {
			got = b.DataBytes
		}
	}
	if got != want {
		t.Fatalf("the storage report says %d bytes, the partitions and tables hold %d", got, want)
	}
	requireBasesOwnEverything(t, s.pool, "with a partitioned table")

	// A table named like a partition gets a name of its own.
	created := createTable(ada, base.ID, "readings_p"+time.Now().UTC().Format("200601")+"01")
	if _, physical := s.physical(created.ID); strings.HasSuffix(physical, "01") && s.count(
		`SELECT count(*) FROM pg_class WHERE relnamespace = $1::regnamespace AND relname = $2 AND relispartition`, schema, physical) > 0 {
		t.Fatalf("the new table took the name of a partition: %s", physical)
	}
}

// The daily job is scheduled, is a maintenance kind, and keeps three months
// of history partitions ready.
func TestTheDailyPartitionJob(t *testing.T) {
	s := start(t)
	ctx := context.Background()
	if n := s.count(`SELECT count(*) FROM deskdb.job_schedules WHERE name = $1 AND kind = $2`,
		partition.MaintainSchedule, partition.MaintainKind); n != 1 {
		t.Fatalf("%d schedules", n)
	}
	r, err := partition.New(s.owner(), nil).Maintain(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	parts := historyPartitions(t, s.pool)
	if last := parts[len(parts)-1]; last.To.Before(time.Now().AddDate(0, 3, 0)) {
		t.Fatalf("history partitions until %s", last.To)
	}
	if !strings.Contains(strings.Join(r.Analyzed, " "), "deskdb.record_history") {
		t.Fatalf("analysed %v", r.Analyzed)
	}
}

// An install at migration 0081 with 100,000 history entries over 30 months is
// upgraded: every entry keeps its id and moment, each month gets its
// partition, new entries continue the ids, and reading, undoing and the
// retention work on the moved history.
func TestUpgradeMovesTheHistoryIntoPartitions(t *testing.T) {
	pool := restoreTarget(t, "up82")
	ctx := context.Background()
	all, err := db.LoadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := all.UpTo(81).Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	ws, tbl, rec := uuid.New(), uuid.New(), uuid.New()
	// Record rec has a comment every 1,000th entry (100 of them, across the
	// months); the rest are updates of 1,000 other records.
	if _, err := pool.Exec(ctx, `
		INSERT INTO deskdb.record_history (workspace_id, table_id, record_id, action, source, changes, created_at, change_id)
		SELECT $1, $2, CASE WHEN g % 1000 = 0 THEN $3 ELSE md5((g % 1000)::text)::uuid END,
		       CASE WHEN g % 1000 = 0 THEN 'comment' ELSE 'update' END, 'api', '[]'::jsonb,
		       now() - make_interval(days => 912) + make_interval(secs => g * 788), NULL
		FROM generate_series(1, 100000) g`, ws, tbl, rec); err != nil {
		t.Fatal(err)
	}
	const fingerprint = `SELECT count(*), sum(id), max(id), md5(string_agg(id::text || created_at::text || record_id::text, ',' ORDER BY id))
		FROM deskdb.record_history`
	type print struct {
		n, sum, max int64
		md5         string
	}
	var before, after print
	if err := pool.QueryRow(ctx, fingerprint).Scan(&before.n, &before.sum, &before.max, &before.md5); err != nil || before.n != 100000 {
		t.Fatalf("%+v %v", before, err)
	}
	keep := 365 * 24 * time.Hour
	var expired int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.record_history WHERE created_at < now() - $1::interval`, keep).Scan(&expired); err != nil {
		t.Fatal(err)
	}

	applied, err := all.Apply(ctx, pool)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if !strings.Contains(fmt.Sprint(applied), "82") {
		t.Fatalf("applied %v", applied)
	}
	if err := pool.QueryRow(ctx, fingerprint).Scan(&after.n, &after.sum, &after.max, &after.md5); err != nil || after != before {
		t.Fatalf("after the move %+v, before %+v (%v)", after, before, err)
	}
	var kind string
	var key string
	if err := pool.QueryRow(ctx, `SELECT c.relkind::text, pg_get_constraintdef(k.oid) FROM pg_class c
		JOIN pg_constraint k ON k.conrelid = c.oid AND k.contype = 'p' WHERE c.oid = 'deskdb.record_history'::regclass`).Scan(&kind, &key); err != nil {
		t.Fatal(err)
	}
	if kind != "p" || key != "PRIMARY KEY (created_at, id)" {
		t.Fatalf("record_history is %s with %s", kind, key)
	}
	parts := historyPartitions(t, pool)
	if len(parts) < 33 || parts[len(parts)-1].To.Before(time.Now().AddDate(0, 3, 0)) {
		t.Fatalf("%d partitions, the last until %s", len(parts), parts[len(parts)-1].To)
	}
	for _, p := range parts {
		if p.To.Sub(p.From) < 28*24*time.Hour || p.To.Sub(p.From) > 31*24*time.Hour || p.From.Day() != 1 {
			t.Fatalf("partition %s is not a month: %s to %s", p.Name, p.From, p.To)
		}
	}
	if n := countWhere(t, pool, `SELECT count(*) FROM pg_class WHERE relname = 'record_history_old'`); n != 0 {
		t.Fatal("the old table is left")
	}

	// The application on the upgraded database: new entries continue the
	// ids, the moved entries read through the API, an undo across months
	// works, and the retention drops whole partitions.
	s := startOn(t, pool, t.TempDir())
	ada, home := s.admin()
	table := createTable(ada, createBase(ada, home.ID, "After").ID, "Tasks")
	recs := addRecords(ada, table, "One", "Two")
	var first int64
	if err := pool.QueryRow(ctx, `SELECT min(id) FROM deskdb.record_history WHERE table_id = $1`, table.ID).Scan(&first); err != nil || first != before.max+1 {
		t.Fatalf("the first new id is %d, the highest old one %d (%v)", first, before.max, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE deskdb.record_history SET workspace_id = $1, table_id = $2, record_id = $3 WHERE record_id = $4`,
		home.ID, table.ID, recs[0].ID, rec); err != nil {
		t.Fatal(err)
	}
	entries := recordHistory(ada, table.ID, recs[0].ID)
	if len(entries) != 101 || entries[0].Action != "create" || entries[1].Action != "comment" {
		t.Fatalf("%d entries, newest %+v", len(entries), entries[0])
	}
	for i := 2; i < len(entries); i++ {
		if !entries[i].At.Before(entries[i-1].At) {
			t.Fatalf("entries out of order at %d", i)
		}
	}
	main := primary(ada, table).ID.String()
	patched := ada.send(http.MethodPatch, url("tables", table.ID.String(), "records"), api.RecordsUpdate{Records: []api.RecordPatch{
		{ID: recs[0].ID, Values: map[string]any{main: "Uno"}}, {ID: recs[1].ID, Values: map[string]any{main: "Dos"}}}})
	patched.wantStatus(http.StatusOK)
	change := changeOfResponse(t, patched)
	if _, err := pool.Exec(ctx, `UPDATE deskdb.record_history SET created_at = created_at - interval '40 days' WHERE change_id = $1 AND record_id = $2`,
		change, recs[0].ID); err != nil {
		t.Fatal(err)
	}
	if res := undoOK(ada, change, false); res.Undone != 2 {
		t.Fatalf("undo %+v", res)
	}
	n, err := history.Prune(ctx, pool, keep)
	if err != nil || n != expired {
		t.Fatalf("pruned %d entries, %d were older than the retention: %v", n, expired, err)
	}
	cutoff := time.Now().Add(-keep)
	for _, p := range historyPartitions(t, pool) {
		if !p.To.After(cutoff) {
			t.Fatalf("partition %s is before the cutoff", p.Name)
		}
	}
	if n := countWhere(t, pool, `SELECT count(*) FROM deskdb.audit_events WHERE action = 'history.partitions.dropped'`); n != 1 {
		t.Fatalf("%d audit events", n)
	}
}

func countWhere(t testing.TB, pool *pgxpool.Pool, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
