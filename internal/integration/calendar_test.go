package integration

import (
	"net/http"
	"slices"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
)

func TestCalendarWindowFindsOverlappingEventsWithTableFilters(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	name := primary(admin, table).ID.String()
	startDate := addField(admin, table.ID, "Starts", "date", nil)
	endDate := addField(admin, table.ID, "Ends", "dateTime", nil)
	asRecord := func(title, starts, ends string) api.RecordInput {
		r := api.RecordInput{Values: map[string]any{name: title}}
		if starts != "" {
			r.Values[startDate.ID.String()] = starts
		}
		if ends != "" {
			r.Values[endDate.ID.String()] = ends
		}
		return r
	}
	addRecordsWith(admin, table.ID, []api.RecordInput{
		asRecord("Launch underway", "2026-03-27", "2026-03-28T23:00:00Z"),
		asRecord("Launch soon", "2026-03-31", ""),
		asRecord("Launch over", "2026-03-26", "2026-03-28T22:59:59Z"),
		asRecord("Launch after the window", "2026-04-05", ""),
		asRecord("Launch with missing start", "", "2026-03-29T05:00:00Z"),
		asRecord("Other project", "2026-03-31", ""),
	})
	window := api.CalendarWindow{
		StartFieldID: startDate.ID, EndFieldID: &endDate.ID,
		FromDate: "2026-03-29", BeforeDate: "2026-04-05",
		FromDateTime: "2026-03-28T23:00:00Z", BeforeDateTime: "2026-04-04T22:00:00Z",
	}
	q := api.RecordsQuery{CalendarWindow: &window, Search: "Launch", IncludeCount: true}
	page := query(admin, table.ID, q)
	if got := names(admin, table, page); !slices.Equal(got, []string{"Launch underway", "Launch soon"}) ||
		page.Total == nil || *page.Total != 2 {
		t.Fatalf("unexpected calendar window results: %v, total %v", got, page.Total)
	}

	window.StartFieldID = primary(admin, table).ID
	admin.send(http.MethodPost, url("tables", table.ID.String(), "records", "query"), q).
		wantStatus(http.StatusUnprocessableEntity)
}
