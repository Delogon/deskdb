package integration

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/records"
)

// C7: the workspace time zone is the default of buckets, charts and share
// links that name none.
func TestWorkspaceTimeZoneIsTheDefaultOfBucketsAndCharts(t *testing.T) {
	f := newChartFixture(t)
	ws := f.ada.session().Workspaces[0]
	path := apiPrefix + "/workspaces/" + ws.ID.String() + "/time-zone"

	var zone api.WorkspaceTimeZone
	f.ada.ok(http.MethodGet, path, nil, &zone)
	if zone.TimeZone != "UTC" {
		t.Fatalf("default time zone %q, want UTC", zone.TimeZone)
	}
	// 23:30 UTC on the 28th is already the 29th in Berlin (winter time, UTC+1).
	f.add("2026-01-28T23:30:00Z")
	daily := func(zone string) []string {
		a, r := f.aggregate(f.ada, records.AggregateQuery{
			GroupBy: []records.AggregateGroupBy{{FieldID: f.when.ID, Bucket: "day", TimeZone: zone}},
		})
		r.wantStatus(http.StatusOK)
		return starts(a)
	}
	if got := daily(""); !sameBuckets(got, []string{"2026-01-28T00:00:00Z"}) {
		t.Errorf("before the change: %v", got)
	}

	// A chart saved before the change keeps the zone it was saved with.
	chart := map[string]any{"chart": map[string]any{
		"type": "bar", "x": map[string]any{"fieldId": f.when.ID.String(), "bucket": "day"},
		"y": []map[string]any{{"operator": "count"}},
	}}
	var utcChart api.View
	chartView(f, "chart", chart, &utcChart).wantStatus(http.StatusOK)

	f.ada.ok(http.MethodPut, path, api.WorkspaceTimeZone{TimeZone: "europe/berlin"}, &zone)
	if zone.TimeZone != "Europe/Berlin" {
		t.Fatalf("the zone is stored as %q", zone.TimeZone)
	}
	if got := daily(""); !sameBuckets(got, []string{"2026-01-28T23:00:00Z"}) {
		t.Errorf("default zone Berlin: %v", got)
	}
	if got := daily("UTC"); !sameBuckets(got, []string{"2026-01-28T00:00:00Z"}) {
		t.Errorf("an explicit zone wins: %v", got)
	}
	var info api.WorkspaceInfo
	f.ada.ok(http.MethodGet, apiPrefix+"/workspaces/"+ws.ID.String(), nil, &info)
	if info.TimeZone != "Europe/Berlin" {
		t.Errorf("the workspace says %q", info.TimeZone)
	}

	// A chart saved now stores the resolved zone; the old one keeps UTC.
	var berlinChart api.View
	chartView(f, "chart", chart, &berlinChart).wantStatus(http.StatusOK)
	storedZone := func(v api.View) string {
		cfg, _ := v.Config.(map[string]any)["chart"].(map[string]any)
		x, _ := cfg["x"].(map[string]any)
		z, _ := x["timeZone"].(string)
		return z
	}
	if got := storedZone(berlinChart); got != "Europe/Berlin" {
		t.Errorf("a new chart stores the zone %q", got)
	}
	if got := storedZone(utcChart); got != "UTC" {
		t.Errorf("an old chart changed its zone to %q", got)
	}
	// The share link of a chart shows the table in the chart's zone.
	var link struct{ Path string }
	f.ada.ok(http.MethodPost, urlPathView(berlinChart.ID.String())+"/link", map[string]any{}, &link)
	shared := f.s.browser().send(http.MethodGet, link.Path, nil)
	shared.wantStatus(http.StatusOK)
	body := string(shared.body)
	if !strings.Contains(body, "(day, Europe/Berlin)") || !strings.Contains(body, "2026-01-29") {
		t.Errorf("the shared chart is not in the workspace zone: %s", body)
	}

	// Bad names are refused, and only an admin may change the zone.
	for _, bad := range []string{"Mars/Base", "'; drop table x; --", "", strings.Repeat("a", 70)} {
		if r := f.ada.send(http.MethodPut, path, api.WorkspaceTimeZone{TimeZone: bad}); r.status != http.StatusUnprocessableEntity {
			t.Errorf("zone %q: status %d, want 422", bad, r.status)
		}
	}
	f.ada.ok(http.MethodGet, path, nil, &zone)
	if zone.TimeZone != "Europe/Berlin" {
		t.Errorf("a refused change moved the zone to %q", zone.TimeZone)
	}
}
