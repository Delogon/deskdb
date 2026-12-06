package integration

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/records"
)

// M7-D10: time buckets and chart views.

type chartFixture struct {
	s     *server
	ada   *client
	table api.Table
	when  api.Field // date and time
	day   api.Field // date
	kind  api.Field // single select
	value api.Field // number
}

func newChartFixture(t testing.TB) *chartFixture {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Readings")
	f := &chartFixture{s: s, ada: ada, table: createTable(ada, base.ID, "Readings")}
	f.when = addField(ada, f.table.ID, "Taken", "dateTime", nil)
	f.day = addField(ada, f.table.ID, "Day", "date", nil)
	f.kind = addField(ada, f.table.ID, "Kind", "singleSelect", map[string]any{
		"options": []map[string]string{{"name": "Temp"}, {"name": "Load"}},
	})
	f.value = addField(ada, f.table.ID, "Value", "number", map[string]any{"format": "integer"})
	return f
}

func (f *chartFixture) add(instants ...string) {
	inputs := make([]api.RecordInput, 0, len(instants))
	for i, at := range instants {
		inputs = append(inputs, api.RecordInput{Values: map[string]any{
			f.when.ID.String(): at, f.day.ID.String(): at[:10], f.value.ID.String(): i + 1,
		}})
	}
	addRecordsWith(f.ada, f.table.ID, inputs)
}

func (f *chartFixture) aggregate(c *client, q records.AggregateQuery) (records.AggregateAnswer, response) {
	var out records.AggregateAnswer
	r := c.send(http.MethodPost, url("tables", f.table.ID.String(), "records", "aggregate"), q)
	if r.status == http.StatusOK {
		r.into(&out)
	}
	return out, r
}

func starts(a records.AggregateAnswer) []string {
	var out []string
	for _, g := range a.Groups {
		out = append(out, fmt.Sprint(g.Values[0]))
	}
	return out
}

func counts(a records.AggregateAnswer) []int64 {
	var out []int64
	for _, g := range a.Groups {
		out = append(out, g.Count)
	}
	return out
}

func sameBuckets(got, want []string) bool { return strings.Join(got, "|") == strings.Join(want, "|") }

func TestBucketsFollowTheTimeZoneAcrossDaylightSavingChanges(t *testing.T) {
	f := newChartFixture(t)
	// Berlin springs forward on 2026-03-29 (a 23 hour day), falls back on
	// 2026-10-25 (25 hours); New York springs forward on 2026-03-08.
	f.add(
		"2026-03-28T10:00:00Z", "2026-03-29T10:00:00Z", "2026-03-30T10:00:00Z",
		"2026-03-08T04:00:00Z", "2026-03-08T12:00:00Z",
		"2026-10-24T22:30:00Z", "2026-10-25T22:30:00Z", "2026-10-27T10:00:00Z",
	)
	day := func(zone string, from, to string) records.AggregateAnswer {
		a, r := f.aggregate(f.ada, records.AggregateQuery{
			GroupBy: []records.AggregateGroupBy{{FieldID: f.when.ID, Bucket: "day", TimeZone: zone}},
			Filter: &api.Filter{Operator: "and", Args: []api.Filter{
				{Operator: "gte", FieldID: &f.when.ID, Value: from}, {Operator: "lt", FieldID: &f.when.ID, Value: to},
			}},
		})
		r.wantStatus(http.StatusOK)
		return a
	}
	// Berlin: midnight is 23:00 UTC before the change and 22:00 UTC after it.
	got := starts(day("Europe/Berlin", "2026-03-28T00:00:00Z", "2026-03-31T00:00:00Z"))
	want := []string{"2026-03-27T23:00:00Z", "2026-03-28T23:00:00Z", "2026-03-29T22:00:00Z"}
	if !sameBuckets(got, want) {
		t.Errorf("Berlin spring: %v, want %v", got, want)
	}
	// New York: 05:00 UTC before, 04:00 UTC after.
	got = starts(day("America/New_York", "2026-03-08T00:00:00Z", "2026-03-09T00:00:00Z"))
	want = []string{"2026-03-07T05:00:00Z", "2026-03-08T05:00:00Z"}
	if !sameBuckets(got, want) {
		t.Errorf("New York spring: %v, want %v", got, want)
	}
	// Both 22:30 UTC records are on the 25th of October in Berlin (00:30 CEST
	// and 23:30 CET): that day has 25 hours and is one bucket.
	autumn := day("Europe/Berlin", "2026-10-24T00:00:00Z", "2026-10-26T00:00:00Z")
	if got := starts(autumn); !sameBuckets(got, []string{"2026-10-24T22:00:00Z"}) || autumn.Groups[0].Count != 2 {
		t.Errorf("Berlin autumn: %v %v", got, counts(autumn))
	}
	// With fill the 25 hour day is one bucket and nothing is doubled or lost.
	a, r := f.aggregate(f.ada, records.AggregateQuery{
		GroupBy: []records.AggregateGroupBy{{FieldID: f.when.ID, Bucket: "day", TimeZone: "Europe/Berlin", Fill: true}},
		Filter:  &api.Filter{Operator: "gte", FieldID: &f.when.ID, Value: "2026-10-24T00:00:00Z"},
	})
	r.wantStatus(http.StatusOK)
	// 25 Oct (25 hours), 26 Oct (empty, filled), 27 Oct.
	if !sameBuckets(starts(a), []string{"2026-10-24T22:00:00Z", "2026-10-25T23:00:00Z", "2026-10-26T23:00:00Z"}) || counts(a)[1] != 0 {
		t.Errorf("fill across the autumn change: %v", starts(a))
	}
}

func TestBucketsAtMonthAndYearEndsAndForDateFields(t *testing.T) {
	f := newChartFixture(t)
	f.add("2025-12-31T23:30:00Z", "2026-01-31T23:30:00Z", "2026-02-01T00:00:00Z", "2026-03-31T22:30:00Z")
	bucket := func(unit, zone string, field uuid.UUID) []string {
		a, r := f.aggregate(f.ada, records.AggregateQuery{GroupBy: []records.AggregateGroupBy{{FieldID: field, Bucket: unit, TimeZone: zone}}})
		r.wantStatus(http.StatusOK)
		return starts(a)
	}
	// 23:30 UTC on New Year's Eve is already 2026 in Berlin, still 2025 in New York.
	if got := bucket("year", "Europe/Berlin", f.when.ID); !sameBuckets(got, []string{"2025-12-31T23:00:00Z"}) {
		t.Errorf("Berlin years: %v", got)
	}
	if got := bucket("year", "America/New_York", f.when.ID); len(got) != 2 {
		t.Errorf("New York years: %v", got)
	}
	months := bucket("month", "Europe/Berlin", f.when.ID)
	// Dec 31 23:30Z, Jan 31 23:30Z and Feb 1 00:00Z are Jan 1, Feb 1, Feb 1 in Berlin.
	want := []string{"2025-12-31T23:00:00Z", "2026-01-31T23:00:00Z", "2026-03-31T22:00:00Z"}
	if len(months) != 3 || months[0] != want[0] || months[1] != want[1] {
		t.Errorf("Berlin months: %v, want %v", months, want)
	}
	if got := bucket("quarter", "UTC", f.when.ID); !sameBuckets(got, []string{"2025-10-01T00:00:00Z", "2026-01-01T00:00:00Z"}) {
		t.Errorf("quarters: %v", got)
	}
	// A date field has no time zone: its buckets are days.
	if got := bucket("month", "", f.day.ID); !sameBuckets(got, []string{"2025-12-01", "2026-01-01", "2026-02-01", "2026-03-01"}) {
		t.Errorf("date months: %v", got)
	}
	// Weeks start on Monday: 2025-12-31 is a Wednesday.
	if got := bucket("week", "", f.day.ID); got[0] != "2025-12-29" {
		t.Errorf("date weeks: %v", got)
	}
	_, r := f.aggregate(f.ada, records.AggregateQuery{GroupBy: []records.AggregateGroupBy{{FieldID: f.day.ID, Bucket: "hour"}}})
	r.wantStatus(http.StatusUnprocessableEntity)
}

func TestFillAddsEmptyBucketsAndTheCapNamesTheNextCoarserBucket(t *testing.T) {
	f := newChartFixture(t)
	f.add("2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z", "2026-01-04T10:00:00Z")
	a, r := f.aggregate(f.ada, records.AggregateQuery{
		GroupBy: []records.AggregateGroupBy{{FieldID: f.when.ID, Bucket: "day", Fill: true}},
		Metrics: []records.AggregateMetricQuery{{Operator: "sum", FieldID: f.value.ID}},
	})
	r.wantStatus(http.StatusOK)
	if got := counts(a); len(got) != 4 || got[0] != 2 || got[1] != 0 || got[2] != 0 || got[3] != 1 {
		t.Errorf("filled counts: %v", got)
	}
	if a.Groups[1].Metrics[0] != nil || a.Groups[0].Metrics[0] == nil {
		t.Errorf("an empty bucket has an empty sum: %+v", a.Groups)
	}
	// Without fill, only the buckets with records.
	a, _ = f.aggregate(f.ada, records.AggregateQuery{GroupBy: []records.AggregateGroupBy{{FieldID: f.when.ID, Bucket: "day"}}})
	if len(a.Groups) != 2 {
		t.Errorf("unfilled: %v", starts(a))
	}
	// Fill with a second group field is refused, and so is a bucket on a select.
	_, r = f.aggregate(f.ada, records.AggregateQuery{GroupBy: []records.AggregateGroupBy{{FieldID: f.when.ID, Bucket: "day", Fill: true}, {FieldID: f.kind.ID}}})
	r.wantStatus(http.StatusUnprocessableEntity)
	_, r = f.aggregate(f.ada, records.AggregateQuery{GroupBy: []records.AggregateGroupBy{{FieldID: f.kind.ID, Bucket: "day"}}})
	r.wantStatus(http.StatusUnprocessableEntity)
	_, r = f.aggregate(f.ada, records.AggregateQuery{GroupBy: []records.AggregateGroupBy{{FieldID: f.when.ID, Bucket: "day", TimeZone: "Mars/Olympus"}}})
	r.wantStatus(http.StatusUnprocessableEntity)

	// More than 2,000 minutes: refused, naming the hour. The same records by hour pass.
	var batch []api.RecordInput
	start := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 2100; i++ {
		batch = append(batch, api.RecordInput{Values: map[string]any{f.when.ID.String(): start.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)}})
		if len(batch) == 500 || i == 2099 {
			addRecordsWith(f.ada, f.table.ID, batch)
			batch = nil
		}
	}
	_, r = f.aggregate(f.ada, records.AggregateQuery{GroupBy: []records.AggregateGroupBy{{FieldID: f.when.ID, Bucket: "minute"}}})
	r.wantStatus(http.StatusUnprocessableEntity)
	if !strings.Contains(string(r.body), "'hour'") {
		t.Errorf("the refusal does not name the next coarser bucket: %s", r.body)
	}
	a, r = f.aggregate(f.ada, records.AggregateQuery{GroupBy: []records.AggregateGroupBy{{FieldID: f.when.ID, Bucket: "hour"}}})
	r.wantStatus(http.StatusOK)
	if len(a.Groups) < 35 || a.Truncated {
		t.Errorf("hours: %d groups, truncated %v", len(a.Groups), a.Truncated)
	}
	// Filling a range of minutes that is too long is refused as well.
	_, r = f.aggregate(f.ada, records.AggregateQuery{GroupBy: []records.AggregateGroupBy{{FieldID: f.when.ID, Bucket: "minute", Fill: true}},
		Filter: &api.Filter{Operator: "or", Args: []api.Filter{
			{Operator: "lt", FieldID: &f.when.ID, Value: "2026-05-01T00:30:00Z"}, {Operator: "gt", FieldID: &f.when.ID, Value: "2026-05-02T00:00:00Z"},
		}}})
	r.wantStatus(http.StatusUnprocessableEntity)
}

func TestChartAggregatesRespectHiddenAndPersonalFields(t *testing.T) {
	h := newPersonalBase(t)
	when := addField(h.ada, h.people.ID, "Joined", "dateTime", nil)
	addRecordsWith(h.ada, h.people.ID, []api.RecordInput{{Values: map[string]any{h.name.ID.String(): "Ann", when.ID.String(): "2026-02-03T10:00:00Z", h.salary.ID.String(): 4242}}})
	agg := func(c *client, q records.AggregateQuery) response {
		return c.send(http.MethodPost, url("tables", h.people.ID.String(), "records", "aggregate"), q)
	}
	bucketed := records.AggregateQuery{
		GroupBy: []records.AggregateGroupBy{{FieldID: when.ID, Bucket: "month"}},
		Metrics: []records.AggregateMetricQuery{{Operator: "sum", FieldID: h.salary.ID}},
	}
	if r := agg(h.ada, bucketed); r.status != http.StatusOK || !strings.Contains(string(r.body), "4242") {
		t.Fatalf("an admin sees the sum: %d %s", r.status, r.body)
	}
	for role, c := range h.restricted() {
		r := agg(c, bucketed)
		if r.status == http.StatusOK || strings.Contains(string(r.body), "4242") || strings.Contains(string(r.body), personalSalary) {
			t.Errorf("%s: a sum over a personal field: %d %s", role, r.status, r.body)
		}
		// The chart can still count by month, and groups by a field they see.
		ok := agg(c, records.AggregateQuery{GroupBy: bucketed.GroupBy})
		ok.wantStatus(http.StatusOK)
		// Grouping by the personal field is refused too.
		agg(c, records.AggregateQuery{GroupBy: []records.AggregateGroupBy{{FieldID: h.salary.ID}}}).wantStatus(http.StatusUnprocessableEntity)
	}
}

// chartView creates a view of a kind and saves its configuration.
func chartView(f *chartFixture, kind string, config map[string]any, out *api.View) response {
	var view api.View
	f.ada.ok(http.MethodPost, url("tables", f.table.ID.String(), "views"), map[string]any{"name": "View " + uuid.NewString()[:8], "kind": kind}, &view)
	r := f.ada.send(http.MethodPatch, urlPathView(view.ID.String()), map[string]any{"config": config})
	if out != nil && r.status == http.StatusOK {
		r.into(out)
	}
	return r
}

func TestChartViewConfigurationIsChecked(t *testing.T) {
	f := newChartFixture(t)
	create := func(config map[string]any) response {
		return chartView(f, "chart", config, nil)
	}
	good := map[string]any{"chart": map[string]any{
		"type":         "line",
		"x":            map[string]any{"fieldId": f.when.ID.String(), "bucket": "auto", "timeZone": "Europe/Berlin"},
		"y":            []map[string]any{{"operator": "count"}, {"operator": "average", "fieldId": f.value.ID.String()}},
		"splitFieldId": f.kind.ID.String(),
		"range":        map[string]any{"preset": "month"},
	}}
	create(good).wantStatus(http.StatusOK)
	byKind := map[string]any{"chart": map[string]any{
		"type": "stackedBar", "x": map[string]any{"fieldId": f.kind.ID.String()},
		"y": []map[string]any{{"operator": "sum", "fieldId": f.value.ID.String()}},
	}}
	create(byKind).wantStatus(http.StatusOK)

	mutate := func(edit func(c map[string]any)) map[string]any {
		c := map[string]any{
			"type": "line", "x": map[string]any{"fieldId": f.when.ID.String(), "bucket": "day"},
			"y": []map[string]any{{"operator": "count"}},
		}
		edit(c)
		return map[string]any{"chart": c}
	}
	bad := map[string]map[string]any{
		"type":             mutate(func(c map[string]any) { c["type"] = "pie" }),
		"x a number":       mutate(func(c map[string]any) { c["x"] = map[string]any{"fieldId": f.value.ID.String()} }),
		"bucket on select": mutate(func(c map[string]any) { c["x"] = map[string]any{"fieldId": f.kind.ID.String(), "bucket": "day"} }),
		"unknown bucket":   mutate(func(c map[string]any) { c["x"] = map[string]any{"fieldId": f.when.ID.String(), "bucket": "decade"} }),
		"no metric":        mutate(func(c map[string]any) { c["y"] = []map[string]any{} }),
		"four metrics": mutate(func(c map[string]any) {
			c["y"] = []map[string]any{{"operator": "count"}, {"operator": "count"}, {"operator": "count"}, {"operator": "count"}}
		}),
		"sum of a date":     mutate(func(c map[string]any) { c["y"] = []map[string]any{{"operator": "sum", "fieldId": f.when.ID.String()}} }),
		"sum without field": mutate(func(c map[string]any) { c["y"] = []map[string]any{{"operator": "sum"}} }),
		"split by x":        mutate(func(c map[string]any) { c["splitFieldId"] = f.when.ID.String() }),
		"split by a number": mutate(func(c map[string]any) { c["splitFieldId"] = f.value.ID.String() }),
		"range preset":      mutate(func(c map[string]any) { c["range"] = map[string]any{"preset": "decade"} }),
		"custom backwards": mutate(func(c map[string]any) {
			c["range"] = map[string]any{"preset": "custom", "from": "2026-02-01", "to": "2026-01-01"}
		}),
		"time zone":     mutate(func(c map[string]any) { c["x"] = map[string]any{"fieldId": f.when.ID.String(), "timeZone": "'; drop"} }),
		"foreign field": mutate(func(c map[string]any) { c["x"] = map[string]any{"fieldId": uuid.NewString()} }),
	}
	for name, config := range bad {
		if r := create(config); r.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: status %d, want a refusal: %s", name, r.status, r.body)
		}
	}
	// Chart settings on another kind of view are refused.
	if r := chartView(f, "grid", good, nil); r.status == http.StatusOK {
		t.Errorf("chart settings on a grid view were accepted")
	}
}

func TestASharedChartShowsItsNumbersAsATable(t *testing.T) {
	f := newChartFixture(t)
	f.add("2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z", "2026-01-03T10:00:00Z")
	var view api.View
	chartView(f, "chart", map[string]any{
		"chart": map[string]any{
			"type": "bar", "x": map[string]any{"fieldId": f.when.ID.String(), "bucket": "day"},
			"y": []map[string]any{{"operator": "count"}, {"operator": "sum", "fieldId": f.value.ID.String()}},
		},
		"filter": api.Filter{Operator: "lt", FieldID: &f.value.ID, Value: 3},
	}, &view).wantStatus(http.StatusOK)
	var link struct{ Path string }
	f.ada.ok(http.MethodPost, urlPathView(view.ID.String())+"/link", map[string]any{}, &link)
	anonymous := f.s.browser()
	r := anonymous.send(http.MethodGet, link.Path, nil)
	r.wantStatus(http.StatusOK)
	body := string(r.body)
	// The view's filter applies (value below 3 leaves two records on one day), the
	// empty day is filled, and the numbers are there as text.
	for _, want := range []string{"<th>Taken (day, UTC)</th>", "<th>count</th>", "<th>sum(Value)</th>", "<td>2026-01-01</td>", "<td>2</td>", "<td>3</td>"} {
		if !strings.Contains(body, want) {
			t.Errorf("the shared chart lacks %q: %s", want, body)
		}
	}
	if strings.Contains(body, "2026-01-03") || strings.Contains(body, "<script") {
		t.Errorf("the shared chart shows a filtered record or runs a script: %s", body)
	}
}

// A million records bucketed by day inside a time bound.
func TestAMillionRecordsBucketByDayWithinABound(t *testing.T) {
	if testing.Short() {
		t.Skip("scale test")
	}
	f := newChartFixture(t)
	schema, table := f.s.physical(f.table.ID)
	cols := f.s.columns(f.table.ID)
	_ = cols
	var whenColumn string
	if err := f.s.pool.QueryRow(context.Background(), `SELECT physical_name FROM deskdb.fields WHERE id = $1`, f.when.ID).Scan(&whenColumn); err != nil {
		t.Fatal(err)
	}
	var idColumn string
	if err := f.s.pool.QueryRow(context.Background(), `SELECT column_name FROM information_schema.columns WHERE table_schema=$1 AND table_name=$2 AND data_type='uuid' ORDER BY ordinal_position LIMIT 1`, schema, table).Scan(&idColumn); err != nil {
		t.Fatal(err)
	}
	_, err := f.s.owner().Exec(context.Background(), fmt.Sprintf(
		`INSERT INTO %s.%s (%s, %s) SELECT gen_random_uuid(), timestamptz '2025-01-01 00:00:00+00' + (g * interval '31 seconds') FROM generate_series(1, 1000000) g`,
		schema, table, idColumn, whenColumn))
	if err != nil {
		t.Skipf("cannot load the rows directly (%v)", err)
	}
	began := time.Now()
	a, r := f.aggregate(f.ada, records.AggregateQuery{
		GroupBy: []records.AggregateGroupBy{{FieldID: f.when.ID, Bucket: "day", TimeZone: "Europe/Berlin", Fill: true}},
		Filter: &api.Filter{Operator: "and", Args: []api.Filter{
			{Operator: "gte", FieldID: &f.when.ID, Value: "2025-01-01T00:00:00Z"}, {Operator: "lt", FieldID: &f.when.ID, Value: "2026-01-01T00:00:00Z"},
		}},
	})
	r.wantStatus(http.StatusOK)
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("one million records took %v to bucket", took)
	}
	var total int64
	for _, c := range counts(a) {
		total += c
	}
	if len(a.Groups) < 350 || total < 900000 {
		t.Errorf("%d buckets with %d records", len(a.Groups), total)
	}
}

func TestMCPAggregateBucketsByMonth(t *testing.T) {
	sh := newShop(t)
	res := sh.read.call("deskdb_aggregate", map[string]any{
		"table": "Orders", "groupBy": []string{"Due"}, "bucket": "month", "time_zone": "Europe/Berlin", "fill": true,
		"metrics": []any{map[string]any{"operator": "sum", "field": "Amount"}},
	})
	var months []string
	for _, g := range rows(res) {
		months = append(months, fmt.Sprint(g["group"].(map[string]any)["Due"]))
	}
	if len(months) < 3 || months[0] > months[1] {
		t.Errorf("months are not in time order: %v", months)
	}
	for _, bad := range []map[string]any{
		{"table": "Orders", "bucket": "month"},
		{"table": "Orders", "groupBy": []string{"Status"}, "bucket": "month"},
		{"table": "Orders", "groupBy": []string{"Due"}, "bucket": "decade"},
		{"table": "Orders", "groupBy": []string{"Due"}, "time_zone": "Europe/Berlin"},
	} {
		if _, msg := sh.read.callRaw("deskdb_aggregate", bad); msg == "" {
			t.Errorf("aggregate %v was accepted", bad)
		}
	}
}
