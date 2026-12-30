package integration

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/pages/blocks"
)

// convertNow converts a field, previewing it first.
func convertNow(c *client, field api.Field, target string) {
	c.t.Helper()
	c.ok(http.MethodPost, url("fields", field.ID.String(), "conversion"),
		map[string]any{"type": target, "token": conversionPreview(c, field.ID, target).Token}, nil)
}

// A page whose fields changed their type since it was saved is exported as it
// is, and the export has to be importable: the copy says what to choose again.
func TestATemplateWithADriftedPageIsImported(t *testing.T) {
	f := newAutomationFixture(t)
	day := addField(f.ada, f.tasks.ID, "Day", "date", nil)
	at := addField(f.ada, f.tasks.ID, "At", "dateTime", nil)
	price := addField(f.ada, f.tasks.ID, "Price", "number", map[string]any{"format": "currency", "currency": "EUR"})
	owner := addField(f.ada, f.tasks.ID, "Owner", "collaborator", nil)
	me := f.ada.session().User.ID
	form := func(id string, y int, value any) pages.Block {
		return pageBlock(id, "form", y, blocks.FormProps{TableID: f.tasks.ID, Fields: []blocks.FormBlockField{{FieldID: f.count.ID, Default: value}}})
	}
	page := createPageWith(f.ada, f.base.ID, []pages.Variable{{Name: "n", Type: pages.VarNumber}},
		chartBlock("months", 0, f.tasks.ID, day.ID, map[string]any{"bucket": "month", "range": "year"}),
		chartBlock("hours", 1, f.tasks.ID, at.ID, map[string]any{"bucket": "hour"}),
		metricBlock("price", 2, f.tasks.ID, map[string]any{"aggregate": map[string]any{"fn": "sum", "fieldId": price.ID}, "format": "currency"}),
		metricBlock("mine", 3, f.tasks.ID, map[string]any{"aggregate": map[string]any{"fn": "count"},
			"compare": map[string]any{"filter": fieldIs(owner, "eq", me), "label": "Mine"}}),
		form("fixed", 4, 5), form("var", 5, pageVar("n")),
		button("button", 6, blocks.ButtonProps{Label: "New", TableID: &f.tasks.ID, Action: blocks.ButtonAction{
			Type: "create_record", Values: []blocks.ButtonValue{{FieldID: f.count.ID, Value: pageVar("n")}}}}),
	)
	convertNow(f.ada, day, "text")
	convertNow(f.ada, at, "text")
	convertNow(f.ada, f.count, "text")
	updateField(f.ada, price.ID, map[string]any{"options": map[string]any{"format": "decimal", "precision": 2}}).wantStatus(http.StatusOK)

	doc, _, _ := exportTemplate(f.ada, f.base.ID, false)
	base := importOK(f.ada, f.ws.ID, map[string]any{"template": doc})
	got := getPage(f.ada, listPages(f.ada, base.ID)[0].ID)
	var broken []string
	for _, p := range got.Problems {
		broken = append(broken, p.BlockID)
	}
	slices.Sort(broken)
	want := []string{"button", "fixed", "hours", "mine", "months", "price", "var"}
	if broken = slices.Compact(broken); !slices.Equal(broken, want) {
		t.Errorf("problems in %v, want %v: %+v", broken, want, got.Problems)
	}
	if len(getPage(f.ada, page.ID).Problems) == 0 {
		t.Error("the page itself has no problems")
	}

	// What is wrong with the document itself is still refused.
	for what, bad := range map[string]string{
		"an unsafe address": `{"version":1,"blocks":[{"id":"b1","type":"links","x":0,"y":0,"w":4,"h":1,"props":{"items":[{"label":"x","url":"javascript:alert(1)"}]}}]}`,
		"a wrong variable":  `{"version":1,"variables":[{"name":"a","type":"nothing"}],"blocks":[]}`,
	} {
		doc.Pages[0].Document = []byte(bad)
		if r := importTemplate(f.ada, f.ws.ID, map[string]any{"template": doc}); r.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", what, r.status, r.body)
		}
	}
}

// A number or a chart whose filter names a hidden field would count other
// records than it says, so it has no data; a list says that a filter is
// missing, and not which.
func TestAFilterOnAHiddenFieldIsNotDroppedInSilence(t *testing.T) {
	h := newHRBase(t)
	secret := fieldIs(h.salary, "gt", 1_000_000)
	view := createView(h.ada, h.people.ID, "Rich")
	h.ada.ok(http.MethodPatch, url("views", view.ID.String()), map[string]any{"config": map[string]any{"filter": secret}}, nil)
	count := map[string]any{"fn": "count"}
	list := func(id string, y int, filter *api.Filter) pages.Block {
		return pageBlock(id, "list", y, blocks.ListProps{TableID: h.people.ID, FieldIDs: []uuid.UUID{h.name.ID}, Filter: filter})
	}
	page := createPageWith(h.ada, h.base.ID, nil,
		metricBlock("metric", 0, h.people.ID, map[string]any{"aggregate": count, "filter": allOf(fieldIs(h.name, "contains", "Gr"), secret)}),
		metricBlock("compared", 1, h.people.ID, map[string]any{"aggregate": count, "compare": map[string]any{"filter": secret}}),
		chartBlock("chart", 2, h.people.ID, h.name.ID, map[string]any{"filter": secret}),
		list("list", 3, secret), list("whole", 4, fieldIs(h.name, "contains", "Gr")),
		viewBlock("view", 5, view, nil),
		metricBlock("open", 6, h.people.ID, map[string]any{"aggregate": count, "filter": fieldIs(h.name, "contains", "Gr")}),
	)
	for role, c := range h.restricted() {
		got := pageData(c, page.ID, nil)
		h.noSecret(t, "the page data", got.body)
		for _, id := range []string{"metric", "compared", "chart"} {
			if string(got.Blocks[id]) != `{"code":"not_available","ok":false}` {
				t.Errorf("%s %s: %s", role, id, got.Blocks[id])
			}
		}
		for _, id := range []string{"list", "view"} {
			if b := got.good(t, id); !b.FilterIncomplete || len(b.Records) != 1 {
				t.Errorf("%s %s: %s", role, id, got.Blocks[id])
			}
		}
		if got.good(t, "whole").FilterIncomplete || !got.good(t, "open").OK || strings.Contains(string(got.body), "dropped") {
			t.Errorf("%s: %s", role, got.body)
		}
	}
	if got := pageData(h.ada, page.ID, nil); strings.Contains(string(got.body), "filterIncomplete") || !got.good(t, "metric").OK || !got.good(t, "chart").OK {
		t.Errorf("for the owner: %s", got.body)
	}
}

// The number of a period is what has happened up to now: what is planned for
// later today, or for later in the period, does not count.
func TestAMetricsPeriodEndsNow(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	zone := otherDay(t)
	ada.ok(http.MethodPut, apiPrefix+"/workspaces/"+ws.ID.String()+"/time-zone", api.WorkspaceTimeZone{TimeZone: zone.String()}, nil)
	base := createBase(ada, ws.ID, "Shop")
	table := createTable(ada, base.ID, "Orders")
	at := addField(ada, table.ID, "At", "dateTime", nil)
	day := addField(ada, table.ID, "Day", "date", nil)
	now := time.Now().In(zone)
	var rows []api.RecordInput
	add := func(f api.Field, v string) {
		rows = append(rows, api.RecordInput{Values: map[string]any{f.ID.String(): v}})
	}
	add(at, now.Add(-time.Second).UTC().Format(time.RFC3339))
	add(at, now.Add(2*time.Minute).UTC().Format(time.RFC3339))
	add(day, now.Format(time.DateOnly))
	add(day, now.AddDate(0, 0, 1).Format(time.DateOnly))
	// The whole year before counts, its last day too.
	add(day, time.Date(now.Year()-1, 12, 31, 0, 0, 0, 0, zone).Format(time.DateOnly))
	add(day, time.Date(now.Year()-1, 1, 1, 0, 0, 0, 0, zone).Format(time.DateOnly))
	addRecordsWith(ada, table.ID, rows)
	count := map[string]any{"fn": "count"}
	page := createPageWith(ada, base.ID, nil,
		metricBlock("at", 0, table.ID, map[string]any{"aggregate": count, "compare": map[string]any{"period": "year", "dateFieldId": at.ID}}),
		metricBlock("day", 1, table.ID, map[string]any{"aggregate": count, "compare": map[string]any{"period": "year", "dateFieldId": day.ID}}),
	)
	got := numbers(t, ada, page.ID)
	if v := got["at"].Value; v != float64(1) {
		t.Errorf("up to now: %v, want 1", v)
	}
	if b := got["day"]; b.Value != float64(1) || b.Previous.Value != float64(2) {
		t.Errorf("up to today: %+v previous %+v, want 1 and 2", b, b.Previous)
	}
}

// The audit log is read by admins, who do not see the draft of somebody else.
func TestTheAuditLogDoesNotNameADraft(t *testing.T) {
	f := newPageFixture(t)
	eve := f.s.member(f.ws.ID, "eve@example.org", "Eve", authz.RoleEditor)
	draft := pageFor(eve, f.base.ID, "Secret plan", pages.AccessDraft)
	patchPage(eve, draft.ID, map[string]any{"name": "Secret plan B"})
	eve.send(http.MethodDelete, pagePath(draft.ID), nil).wantStatus(http.StatusNoContent)
	restore(eve, trashItem(eve, f.ws.ID, "page", draft.ID)).wantStatus(http.StatusOK)
	events := f.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE object_id = $1`, draft.ID.String())
	named := f.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE details::text LIKE '%Secret plan%'`)
	if events < 4 || named != 0 {
		t.Errorf("%d of %d events name the draft", named, events)
	}
	// Published, it has a name.
	eve.ok(http.MethodPatch, pagePath(draft.ID), map[string]any{"access": "base"}, nil)
	if n := f.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE details->>'name' = 'Secret plan B'`); n != 1 {
		t.Errorf("%d events name the published page, want 1", n)
	}
}

// A document is worked on only for somebody who may write it, and not at all
// when it has too many blocks.
func TestTooManyBlocksAreRefusedAtOnce(t *testing.T) {
	f := newPageFixture(t)
	viewer := f.s.member(f.ws.ID, "vic@example.org", "Vic", authz.RoleViewer)
	page := createPage(f.ada, f.base.ID, "Page")
	doc := map[string]any{"version": 1, "blocks": slices.Repeat([]any{map[string]any{"id": "", "type": "divider", "x": 0, "y": 0, "w": 1, "h": 1, "props": map[string]any{}}}, 12_000)}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	for _, path := range []string{url("bases", f.base.ID.String(), "pages"), pagePath(page.ID), pagePath(page.ID) + "/data"} {
		method, body := http.MethodPost, map[string]any{"name": "x", "document": doc}
		if path == pagePath(page.ID) {
			method = http.MethodPatch
		}
		if strings.HasSuffix(path, "/data") {
			delete(body, "name")
		}
		viewer.send(method, path, body).wantStatus(http.StatusForbidden)
		got := f.ada.send(method, path, body)
		got.wantStatus(http.StatusUnprocessableEntity)
		if !strings.Contains(string(got.body), "Split it into two pages") {
			t.Errorf("%s %s = %.300s, want the size refused", method, path, got.body)
		}
	}
	if ctx.Err() != nil {
		t.Error("refusing too many blocks took too long")
	}
}
