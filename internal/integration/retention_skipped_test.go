package integration

// M7 review C13: a retention skipped for more than a day is a finding on the
// table, with the reason.

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/timeseries/manage"
)

func TestRetentionSkippedForADayIsAFinding(t *testing.T) {
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", map[string]any{"partitionWidth": "month"})
	addRecordsWith(c, ts.table.ID, []api.RecordInput{
		ts.reading(monthStart(4).Add(36*time.Hour), "a", 1), ts.reading(time.Now().UTC().Add(-time.Hour), "a", 2)})
	c.ok(http.MethodPut, retentionURL(ts.table.ID, base.ID, "/retention"), map[string]any{"days": 30, "confirm": "Readings"}, nil)
	ctx := context.Background()
	findings := func() []tablehealth.Finding {
		t.Helper()
		tbl, err := s.app.Tables.Load(ctx, ts.table.ID)
		if err != nil {
			t.Fatal(err)
		}
		return s.app.Retention.SkippedSource().Findings(ctx, tablehealth.Snapshot{Table: tbl})
	}

	// A conversion holds the table: the run skips it and says why.
	if _, err := s.owner().Exec(ctx, `UPDATE deskdb.tables SET write_block = $2 WHERE id = $1`, ts.table.ID,
		`{"reason":"convert","jobId":"`+uuid.NewString()+`"}`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if skips, err := s.app.Retention.RunAll(ctx); err != nil || len(skips) != 1 {
			t.Fatalf("skips %+v %v", skips, err)
		}
	}
	if n := s.count(`SELECT count(*) FROM deskdb.heavy_jobs WHERE table_id = $1 AND kind = $2 AND phase = 'skipped:converting'`,
		ts.table.ID, manage.HeavyRetention); n != 2 {
		t.Fatalf("%d runs recorded the skip", n)
	}
	// Skipped today only: no finding yet.
	if f := findings(); len(f) != 0 {
		t.Fatalf("findings after a fresh skip: %+v", f)
	}
	// Skipped since two days.
	if _, err := s.owner().Exec(ctx, `UPDATE deskdb.heavy_jobs SET created_at = created_at - interval '2 days' WHERE table_id = $1`, ts.table.ID); err != nil {
		t.Fatal(err)
	}
	f := findings()
	if len(f) != 1 || f[0].Kind != "retention.skipped" || f[0].Severity != tablehealth.Attention ||
		f[0].Evidence["reason"] != manage.SkipConverting || f[0].Evidence["runs"] != 2 {
		t.Fatalf("findings: %+v", f)
	}

	// A run that is not skipped ends it.
	if _, err := s.owner().Exec(ctx, `UPDATE deskdb.tables SET write_block = NULL WHERE id = $1`, ts.table.ID); err != nil {
		t.Fatal(err)
	}
	if skips, err := s.app.Retention.RunAll(ctx); err != nil || len(skips) != 0 {
		t.Fatalf("skips %+v %v", skips, err)
	}
	if f := findings(); len(f) != 0 {
		t.Fatalf("findings after a run: %+v", f)
	}
}
