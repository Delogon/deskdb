package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/pages"
)

// The chart and the metric block (M8-P07).

type numberAnswer struct {
	OK        bool
	Code      string
	Value     any
	CountKind string
	Hidden    bool
	Previous  *struct {
		Value  any
		Hidden bool
	}
	Period string
	Format struct{ Style, Currency string }
	// the chart
	Bucket, TimeZone string
	Groups           []struct {
		Values      []any
		Count       int64
		Metrics     []any
		CountHidden bool
	}
}

func numbers(t *testing.T, c *client, pageID uuid.UUID) map[string]numberAnswer {
	t.Helper()
	got := pageData(c, pageID, nil)
	out := map[string]numberAnswer{}
	for id, raw := range got.Blocks {
		var a numberAnswer
		if err := json.Unmarshal(raw, &a); err != nil {
			t.Fatalf("block %s: %v: %s", id, err, raw)
		}
		out[id] = a
	}
	return out
}

func metricBlock(id string, y int, tableID uuid.UUID, props map[string]any) pages.Block {
	props["tableId"] = tableID
	if props["label"] == nil {
		props["label"] = id
	}
	return pageBlock(id, "metric", y, props)
}

func chartBlock(id string, y int, tableID, groupBy uuid.UUID, props map[string]any) pages.Block {
	props["tableId"], props["groupBy"], props["title"] = tableID, groupBy, id
	if props["values"] == nil {
		props["values"] = []map[string]any{{"fn": "count"}}
	}
	return pageBlock(id, "chart", y, props)
}

// The periods of a comparison are those of the workspace's calendar: a record
// made just before its midnight belongs to the month before, whatever UTC says.
func TestMetricPeriodsFollowTheWorkspaceZone(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	ada.ok(http.MethodPut, apiPrefix+"/workspaces/"+ws.ID.String()+"/time-zone", api.WorkspaceTimeZone{TimeZone: "Pacific/Auckland"}, nil)
	zone, err := time.LoadLocation("Pacific/Auckland")
	if err != nil {
		t.Fatal(err)
	}
	base := createBase(ada, ws.ID, "Shop")
	table := createTable(ada, base.ID, "Orders")
	name := primary(ada, table)
	at := addField(ada, table.ID, "Ordered at", "dateTime", nil)
	day := addField(ada, table.ID, "Due", "date", nil)
	amount := addField(ada, table.ID, "Amount", "number", map[string]any{"format": "currency", "currency": "NZD", "precision": 2})

	now := time.Now().In(zone)
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, zone)
	last := month.AddDate(0, -1, 0)
	var rows []api.RecordInput
	for _, r := range []struct {
		at     time.Time
		amount float64
	}{
		{month, 1}, {month.Add(-time.Second), 20}, {last, 300}, {last.Add(-time.Second), 4000},
	} {
		rows = append(rows, api.RecordInput{Values: map[string]any{
			name.ID.String(): r.at.Format(time.RFC3339), at.ID.String(): r.at.UTC().Format(time.RFC3339),
			day.ID.String(): r.at.Format(time.DateOnly), amount.ID.String(): r.amount,
		}})
	}
	addRecordsWith(ada, table.ID, rows)

	sum := map[string]any{"fn": "sum", "fieldId": amount.ID}
	page := createPageWith(ada, base.ID, nil,
		metricBlock("moment", 0, table.ID, map[string]any{"aggregate": sum, "compare": map[string]any{"period": "month", "dateFieldId": at.ID}}),
		metricBlock("day", 1, table.ID, map[string]any{"aggregate": map[string]any{"fn": "count"}, "compare": map[string]any{"period": "month", "dateFieldId": day.ID}}),
		metricBlock("other", 2, table.ID, map[string]any{"aggregate": map[string]any{"fn": "max", "fieldId": amount.ID},
			"filter": fieldIs(amount, "lt", 100), "compare": map[string]any{"filter": fieldIs(amount, "gt", 100)}}),
		metricBlock("none", 3, table.ID, map[string]any{"aggregate": map[string]any{"fn": "average", "fieldId": amount.ID}, "filter": fieldIs(amount, "gt", 1e9)}),
		chartBlock("months", 4, table.ID, at.ID, map[string]any{"bucket": "month", "values": []map[string]any{sum}}),
		chartBlock("auto", 5, table.ID, day.ID, map[string]any{}),
	)
	got := numbers(t, ada, page.ID)
	check := func(id, value, previous string) {
		t.Helper()
		b := got[id]
		if !b.OK || fmt.Sprint(b.Value) != value || b.Previous == nil || fmt.Sprint(b.Previous.Value) != previous {
			t.Errorf("%s: %+v previous %+v, want %s and %s", id, b, b.Previous, value, previous)
		}
	}
	check("moment", "1", "320")
	check("day", "1", "2")
	check("other", "20", "4000")
	if b := got["moment"]; b.Period != "month" || b.Format.Style != "currency" || b.Format.Currency != "NZD" {
		t.Errorf("format: %+v", b)
	}
	if b := got["none"]; !b.OK || b.Value != nil {
		t.Errorf("an average over nothing: %+v", b)
	}
	m := got["months"]
	if m.Bucket != "month" || m.TimeZone != "Pacific/Auckland" || len(m.Groups) != 3 ||
		fmt.Sprint(m.Groups[0].Metrics, m.Groups[1].Metrics, m.Groups[2].Metrics) != "[4000] [320] [1]" {
		t.Errorf("months: %+v", m)
	}
	if b := got["auto"]; b.Bucket != "day" || len(b.Groups) < 28 {
		t.Errorf("an automatic bucket over two months: %s %d", b.Bucket, len(b.Groups))
	}
}

// A number over a field that the viewer gets reduced is refused, never
// computed on the clear values; so is a comparison by such a date.
func TestNumberBlocksRefuseReducedFields(t *testing.T) {
	h := newReducedBase(t)
	born := addField(h.ada, h.people.ID, "Born", "date", nil)
	h.ada.ok(http.MethodPatch, url("fields", born.ID.String()), map[string]any{"personalData": true}, nil)
	sum := map[string]any{"fn": "sum", "fieldId": h.salary.ID}
	page := createPageWith(h.ada, h.base.ID, nil,
		metricBlock("sum", 0, h.people.ID, map[string]any{"aggregate": sum}),
		metricBlock("byBirth", 1, h.people.ID, map[string]any{"aggregate": map[string]any{"fn": "count"},
			"compare": map[string]any{"period": "year", "dateFieldId": born.ID}}),
		chartBlock("pay", 2, h.people.ID, h.name.ID, map[string]any{"values": []map[string]any{sum}}),
		chartBlock("births", 3, h.people.ID, born.ID, map[string]any{}),
		chartBlock("cities", 4, h.people.ID, h.city.ID, map[string]any{}),
		metricBlock("all", 5, h.people.ID, map[string]any{"aggregate": map[string]any{"fn": "count"}}),
	)
	for _, role := range []authz.Role{authz.RoleViewer, authz.RoleEditor} {
		got := pageData(h.roles[role], page.ID, nil)
		h.noRaw(t, "the numbers", got.body)
		for _, id := range []string{"sum", "byBirth", "pay", "births"} {
			if string(got.Blocks[id]) != `{"code":"not_available","ok":false}` {
				t.Errorf("%s %s: %s", role, id, got.Blocks[id])
			}
		}
		n := numbers(t, h.roles[role], page.ID)
		if fmt.Sprint(n["all"].Value) != "4" {
			t.Errorf("%s: the count of all: %+v", role, n["all"])
		}
		for _, g := range n["cities"].Groups {
			if !g.CountHidden || g.Count != 0 {
				t.Errorf("%s: a small group shows its size: %s", role, got.Blocks["cities"])
			}
		}
	}
	if got := numbers(t, h.ada, page.ID); fmt.Sprint(got["sum"].Value) != "1.962963e+06" || !got["byBirth"].OK || !got["births"].OK {
		t.Errorf("for the owner: %+v", got)
	}
}

// On a large table a count goes by the rules of the list: an estimate of the
// whole table, and a filtered count only up to a cap.
func TestMetricCountsOnALargeTableAreCapped(t *testing.T) {
	f := newAdvisorFixture(t, 30000)
	f.largeFrom(20000)
	count := map[string]any{"fn": "count"}
	page := createPageWith(f.admin, f.base.ID, nil,
		metricBlock("all", 0, f.table.ID, map[string]any{"aggregate": count}),
		metricBlock("many", 1, f.table.ID, map[string]any{"aggregate": count, "filter": fieldIs(f.amount, "gte", 0)}),
		metricBlock("few", 2, f.table.ID, map[string]any{"aggregate": count, "filter": fieldIs(f.customer, "eq", "cust-42")}),
	)
	got := numbers(t, f.admin, page.ID)
	if b := got["all"]; !b.OK || b.CountKind != "estimate" {
		t.Errorf("all: %+v", b)
	}
	if b := got["many"]; !b.OK || b.CountKind != "capped" || fmt.Sprint(b.Value) != "10000" {
		t.Errorf("many: %+v", b)
	}
	if b := got["few"]; !b.OK || b.CountKind != "" || fmt.Sprint(b.Value) != "6" {
		t.Errorf("few: %+v", b)
	}
}

func TestNumberBlocksAreChecked(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Shop")
	table := createTable(ada, base.ID, "Orders")
	name := primary(ada, table)
	day := addField(ada, table.ID, "Due", "date", nil)
	for why, block := range map[string]pages.Block{
		"sum of text":       metricBlock("b1", 0, table.ID, map[string]any{"aggregate": map[string]any{"fn": "sum", "fieldId": name.ID}}),
		"sum of nothing":    metricBlock("b1", 0, table.ID, map[string]any{"aggregate": map[string]any{"fn": "sum"}}),
		"no currency":       metricBlock("b1", 0, table.ID, map[string]any{"aggregate": map[string]any{"fn": "count"}, "format": "currency"}),
		"half a comparison": metricBlock("b1", 0, table.ID, map[string]any{"aggregate": map[string]any{"fn": "count"}, "compare": map[string]any{"period": "month"}}),
		"period by text":    metricBlock("b1", 0, table.ID, map[string]any{"aggregate": map[string]any{"fn": "count"}, "compare": map[string]any{"period": "month", "dateFieldId": name.ID}}),
		"hours of a day":    chartBlock("b1", 0, table.ID, day.ID, map[string]any{"bucket": "hour"}),
		"a bucket of text":  chartBlock("b1", 0, table.ID, name.ID, map[string]any{"bucket": "day"}),
		"a split pie":       chartBlock("b1", 0, table.ID, day.ID, map[string]any{"type": "pie", "splitBy": name.ID}),
		"four numbers":      chartBlock("b1", 0, table.ID, day.ID, map[string]any{"values": []map[string]any{{"fn": "count"}, {"fn": "count"}, {"fn": "count"}, {"fn": "count"}}}),
	} {
		r := ada.send(http.MethodPost, url("bases", base.ID.String(), "pages"), pages.CreateInput{Name: why,
			Document: &pages.Document{Version: 1, Blocks: []pages.Block{block}}})
		if r.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", why, r.status, r.body)
		}
	}
}
