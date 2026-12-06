package integration

// M7-D07: the scale rig of a time series. It fills a time series with a
// million readings (DESKDB_TIMESERIES_RIG=1; DESKDB_TIMESERIES_RIG_ROWS sets
// another count) and times, through the HTTP API, what the design bounds:
// the first page, one series over seven days, a count and a fetch by id.
// It is skipped by default: filling takes minutes.

import (
	"context"
	"net/http"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/api"
)

func TestTimeSeriesRig(t *testing.T) {
	if os.Getenv("DESKDB_TIMESERIES_RIG") == "" {
		t.Skip("set DESKDB_TIMESERIES_RIG=1 to run the time-series scale rig")
	}
	rows := 1_000_000
	if n, err := strconv.Atoi(os.Getenv("DESKDB_TIMESERIES_RIG_ROWS")); err == nil && n > 0 {
		rows = n
	}
	s, c, _, base := timeSeriesStart(t)
	ts := createSeries(c, s, base.ID, "Readings", nil)
	ctx := context.Background()

	// Readings over the last 400 days, 100 devices, through SQL: the id is
	// a UUIDv7 of the reading's time, as the write path makes it.
	now := time.Now().UTC()
	from := now.AddDate(0, 0, -400)
	table, err := s.app.Tables.Load(ctx, ts.table.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.app.TimeSeries.Ensure(ctx, table, from, now); err != nil {
		t.Fatal(err)
	}
	col := func(fieldID string) string {
		var name string
		if err := s.pool.QueryRow(ctx, `SELECT physical_name FROM deskdb.fields WHERE id = $1`, fieldID).Scan(&name); err != nil {
			t.Fatal(err)
		}
		return quoteIdent(name)
	}
	start := time.Now()
	fill := `INSERT INTO ` + quoteIdent(ts.schema) + `.` + quoteIdent(ts.physical) + ` (id, ` +
		col(ts.time.ID.String()) + `, ` + col(ts.device.ID.String()) + `, ` + col(ts.value.ID.String()) + `)
		SELECT (lpad(to_hex(ms), 12, '0') || '7' || substr(h, 1, 3) || '8' || substr(h, 4, 15))::uuid,
			to_timestamp(ms / 1000.0), 'dev-' || (g % 100), (g % 1000) / 10.0
		FROM (SELECT g, ($1::bigint + (g::bigint * $2::bigint)) AS ms, md5(g::text) AS h
			FROM generate_series(1, $3::int) g) x`
	spanMs := now.Sub(from).Milliseconds()
	if _, err := s.owner().Exec(ctx, fill, from.UnixMilli(), spanMs/int64(rows), rows); err != nil {
		t.Fatal(err)
	}
	if _, err := s.owner().Exec(ctx, `ANALYZE `+quoteIdent(ts.schema)+`.`+quoteIdent(ts.physical)); err != nil {
		t.Fatal(err)
	}
	t.Logf("filled %d readings in %s", rows, time.Since(start).Round(time.Second))

	median := func(name string, bound time.Duration, run func()) {
		run() // warm
		var times []time.Duration
		for range 9 {
			at := time.Now()
			run()
			times = append(times, time.Since(at))
		}
		slices.Sort(times)
		m := times[len(times)/2]
		t.Logf("%-28s median %6.1f ms  p95 %6.1f ms  bound %v", name, float64(m.Microseconds())/1000,
			float64(times[len(times)-1].Microseconds())/1000, bound)
		if m > bound {
			t.Errorf("%s: median %s over the bound %s", name, m, bound)
		}
	}
	queryURL := url("tables", ts.table.ID.String(), "records", "query")
	var first api.RecordsPage
	median("first page (newest 200)", 50*time.Millisecond, func() {
		c.ok(http.MethodPost, queryURL, api.RecordsQuery{}, &first)
	})
	week := &api.Filter{Operator: "and", Args: []api.Filter{
		{FieldID: &ts.device.ID, Operator: "eq", Value: "dev-7"},
		{FieldID: &ts.time.ID, Operator: "gte", Value: now.AddDate(0, 0, -7).Format(time.RFC3339)},
	}}
	median("one series over 7 days", 100*time.Millisecond, func() {
		var page api.RecordsPage
		c.ok(http.MethodPost, queryURL, api.RecordsQuery{Filter: week, Limit: 500}, &page)
	})
	median("count of one series, 7 days", 200*time.Millisecond, func() {
		var page api.RecordsPage
		c.ok(http.MethodPost, queryURL, api.RecordsQuery{Filter: week, Limit: 1, IncludeCount: true}, &page)
	})
	median("count of the table", 200*time.Millisecond, func() {
		var page api.RecordsPage
		c.ok(http.MethodPost, queryURL, api.RecordsQuery{Limit: 1, IncludeCount: true}, &page)
	})
	id := first.Records[len(first.Records)/2].ID
	median("fetch by id", 10*time.Millisecond, func() {
		getRecord(c, ts.table.ID, id).wantStatus(http.StatusOK)
	})
}
