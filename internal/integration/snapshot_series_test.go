package integration

// M7 review C5 and S5: snapshots, backups and forks of a base with time
// series and a summary table.

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/snapshots"
	"github.com/Delogon/deskdb/internal/timeseries/manage"
)

// snapSeriesBase is a base with a standard table, a time series with and one
// without a history per record, and an hourly summary of the latter.
type snapSeriesBase struct {
	f        *summaryFixture
	ws       api.WorkspaceInfo
	tasks    api.Table
	withHist series
	summary  api.TableSummary
}

func buildSnapSeriesBase(t *testing.T) *snapSeriesBase {
	t.Helper()
	s := startConfigured(t, withDataDir(t))
	c, ws := s.admin()
	base := createBase(c, ws.ID, "Sensors")
	f := &summaryFixture{s: s, c: c, base: base, day0: monthStart(3).Add(24 * time.Hour)}
	f.ts = createSeries(c, s, base.ID, "Readings", map[string]any{"partitionWidth": "month"})
	var in []api.RecordInput
	for h := range 24 {
		at := f.day0.Add(time.Duration(h) * time.Hour).Add(7 * time.Minute)
		in = append(in, f.ts.reading(at, "a", float64(h)), f.ts.reading(at.Add(time.Minute), "b", float64(h)*0.5))
	}
	f.records = addRecordsWith(c, f.ts.table.ID, in)
	b := &snapSeriesBase{f: f, ws: ws}
	b.summary, _ = f.create("hour", "min", "max", "avg", "sum", "count")
	b.tasks = createTable(c, base.ID, "Tasks")
	addRecords(c, b.tasks, "one", "two", "three")
	b.withHist = createSeries(c, s, base.ID, "Logged", map[string]any{"historyPerRecord": true})
	addRecordsWith(c, b.withHist.table.ID, []api.RecordInput{
		b.withHist.reading(f.day0, "a", 1), b.withHist.reading(f.day0.Add(time.Hour), "a", 2)})
	// A late reading, and a range for the summary to compute again (put in
	// by hand: the refresh the reading queues would take it out at any time).
	late := f.day0.Add(-48 * time.Hour)
	addRecordsWith(c, f.ts.table.ID, []api.RecordInput{f.ts.reading(late, "a", 100)})
	f.settle(b.summary.ID, "the late reading", func() bool {
		return f.state(b.summary.ID).PendingRanges == 0 && len(f.aggregate(f.dayQuery()).Groups) == 3
	})
	if _, err := s.owner().Exec(context.Background(), `INSERT INTO deskdb.summary_dirty (summary_id, from_ts, to_ts) VALUES ($1, $2, $3)`,
		b.summary.ID, late.Truncate(time.Hour), late.Truncate(time.Hour).Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *snapSeriesBase) take(t *testing.T, name string) snapshots.SnapshotInfo {
	t.Helper()
	var run snapshots.SnapshotRun
	b.f.c.ok(http.MethodPost, url("bases", b.f.base.ID.String(), "snapshots"), map[string]string{"name": name}, &run)
	if run = waitSnapRun(t, b.f.c, run.ID); run.State != "done" {
		t.Fatalf("taking the snapshot failed: %s", run.Error)
	}
	for _, sn := range (&snapInstance{}).snapshots(b.f.c, b.f.base.ID) {
		if sn.Name == name {
			return sn
		}
	}
	t.Fatalf("snapshot %q not listed", name)
	return snapshots.SnapshotInfo{}
}

func (b *snapSeriesBase) restore(t *testing.T, sn snapshots.SnapshotInfo) {
	t.Helper()
	var run snapshots.SnapshotRun
	b.f.c.ok(http.MethodPost, url("snapshots", sn.ID.String(), "restore"), nil, &run)
	if r := waitSnapRun(t, b.f.c, run.ID); r.State != "done" {
		t.Fatalf("restore: %s", r.Error)
	}
}

func (b *snapSeriesBase) restoreNotes(tableID uuid.UUID) int {
	return b.f.s.count(`SELECT count(*) FROM deskdb.record_history WHERE table_id = $1 AND action = 'restore'`, tableID)
}

// A snapshot restore notes itself in the history of the records of tables
// that keep one: not in a summary, not in a time series without a history per
// record, and not record by record in a large table (C5).
func TestSnapshotRestoreNotesHistoryOnlyWhereTablesKeepIt(t *testing.T) {
	b := buildSnapSeriesBase(t)
	s := b.f.s
	sn := b.take(t, "series")
	b.restore(t, sn)
	for _, c := range []struct {
		name  string
		table uuid.UUID
		want  int
	}{{"standard table", b.tasks.ID, 3}, {"time series with history", b.withHist.table.ID, 2},
		{"time series without history", b.f.ts.table.ID, 0}, {"summary", b.summary.ID, 0}} {
		if n := b.restoreNotes(c.table); n != c.want {
			t.Errorf("%s: %d restore entries, want %d", c.name, n, c.want)
		}
	}

	// From storage.large_rows records on, the audit event names the table instead.
	s.app.Snapshots.SetLargeRows(func(context.Context) int64 { return 3 })
	b.restore(t, sn)
	if n := b.restoreNotes(b.tasks.ID); n != 3 {
		t.Fatalf("a large table got %d restore entries in all, want the 3 of the first restore", n)
	}
	if n := b.restoreNotes(b.withHist.table.ID); n != 4 {
		t.Fatalf("a small table got %d restore entries, want 4", n)
	}
	var details []byte
	if err := s.pool.QueryRow(context.Background(), `SELECT details FROM deskdb.audit_events WHERE action = $1 ORDER BY created_at DESC LIMIT 1`,
		string(audit.SnapshotRestore)).Scan(&details); err != nil {
		t.Fatal(err)
	}
	var d struct {
		Large []uuid.UUID `json:"largeTablesWithoutRecordHistory"`
	}
	if err := json.Unmarshal(details, &d); err != nil || !slices.Equal(d.Large, []uuid.UUID{b.tasks.ID}) {
		t.Fatalf("audit details %s: %v", details, err)
	}
}

// A summary table with its definition and the ranges it still has to compute
// comes back from a base backup, a snapshot restore and a fork; the copy is a
// summary of the copy's source and answers aggregates as the source does (S5).
func TestSummaryTableInBackupsSnapshotsAndForks(t *testing.T) {
	b := buildSnapSeriesBase(t)
	f, s := b.f, b.f.s
	ctx := context.Background()
	dirty := s.count(`SELECT count(*) FROM deskdb.summary_dirty WHERE summary_id = $1`, b.summary.ID)
	rows := s.count(`SELECT count(*) FROM ` + quoteIdent(tableSchema(s, b.summary.ID)) + `.` + quoteIdent(tablePhysical(s, b.summary.ID)))
	sn := b.take(t, "with a summary")
	path, _ := writeArchive(t, s.engine(t.TempDir()), backup.OneBase(f.base.ID))

	// The source moves on; restores bring the state of the snapshot back.
	f.settle(b.summary.ID, "the waiting range", func() bool { return f.state(b.summary.ID).PendingRanges == 0 })
	want := f.aggregate(f.dayQuery())
	if want.Source != "summary" {
		t.Fatalf("source answer from %q", want.Source)
	}
	check := func(what string, summary, source uuid.UUID) {
		t.Helper()
		var src uuid.UUID
		var state string
		if err := s.pool.QueryRow(ctx, `SELECT source_id, state FROM deskdb.summaries WHERE table_id = $1`, summary).Scan(&src, &state); err != nil || src != source {
			t.Fatalf("%s: summary row: source %s (want %s), state %s, %v", what, src, source, state, err)
		}
		if n := s.count(`SELECT count(*) FROM deskdb.summary_dirty WHERE summary_id = $1`, summary); n != dirty {
			t.Fatalf("%s: %d ranges to compute again, want %d", what, n, dirty)
		}
		if n := s.count(`SELECT count(*) FROM ` + quoteIdent(tableSchema(s, summary)) + `.` + quoteIdent(tablePhysical(s, summary))); n != rows {
			t.Fatalf("%s: %d summary rows, want %d", what, n, rows)
		}
		tbl := getTable(f.c, summary)
		if tbl.Storage.Kind != "summary" || tbl.Storage.SummaryOf == nil || *tbl.Storage.SummaryOf != source {
			t.Fatalf("%s: storage %+v", what, tbl.Storage)
		}
		// The refresh computes the waiting range, and the copy answers like the source.
		g := *f
		g.ts.table = getTable(f.c, source)
		g.ts.time, g.ts.device, g.ts.value = fieldNamed(f.c, g.ts.table, "At"), fieldNamed(f.c, g.ts.table, "Device"), fieldNamed(f.c, g.ts.table, "Value")
		g.base = api.Base{ID: tbl.BaseID}
		g.settle(summary, what+": the waiting range", func() bool { return g.state(summary).PendingRanges == 0 })
		got := g.aggregate(g.dayQuery())
		if got.Source != "summary" || jsonText(got.Groups) != jsonText(want.Groups) {
			t.Fatalf("%s: answer from %q:\n%s\nwant\n%s", what, got.Source, jsonText(got.Groups), jsonText(want.Groups))
		}
	}

	// 1. A base backup restored over the base, and 2. forked while the base
	// holds the same ranges to compute (summary_dirty ids are a sequence's).
	if _, err := s.engine(t.TempDir()).Restore(ctx, openArchive(t, path), backup.RestoreOptions{Replace: true}); err != nil {
		t.Fatalf("restore over the base: %v", err)
	}
	res, err := s.engine(t.TempDir()).Restore(ctx, openArchive(t, path), backup.RestoreOptions{
		Fork: &backup.ForkOptions{Workspace: b.ws.ID}, TargetSchema: "b_summaryfork"})
	if err != nil {
		t.Fatalf("fork: %v", err)
	}
	check("base restore", b.summary.ID, f.ts.table.ID)
	forked := map[string]uuid.UUID{}
	for _, sum := range listTables(f.c, res.BaseID) {
		forked[sum.Name] = sum.ID
	}
	check("fork", forked["Hourly"], forked["Readings"])

	// 3. The snapshot, restored and forked.
	b.restore(t, sn)
	check("snapshot restore", b.summary.ID, f.ts.table.ID)
	var run snapshots.SnapshotRun
	f.c.ok(http.MethodPost, url("snapshots", sn.ID.String(), "fork"), map[string]any{"name": "Copy"}, &run)
	r := waitSnapRun(t, f.c, run.ID)
	if r.State != "done" || r.ResultBaseID == nil {
		t.Fatalf("snapshot fork: %+v", r)
	}
	forked = map[string]uuid.UUID{}
	for _, sum := range listTables(f.c, *r.ResultBaseID) {
		forked[sum.Name] = sum.ID
	}
	check("snapshot fork", forked["Hourly"], forked["Readings"])
	var st manage.SummaryState
	f.c.ok(http.MethodGet, retentionURL(forked["Hourly"], *r.ResultBaseID, "/summary"), nil, &st)
	if st.State != "current" {
		t.Fatalf("the forked summary is %q", st.State)
	}
}
