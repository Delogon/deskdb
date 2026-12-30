package integration

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/pages/blocks"
)

// A chart, a tree and a network read their own records, so the view block
// hands them the block's filter with the values put in. It has to select what
// the server itself selects with that filter.
func TestTheViewBlockBindsTheFilterOfViewsThatReadTheirOwnData(t *testing.T) {
	f := newPageFixture(t)
	// Days are the workspace's, not UTC's.
	f.ada.ok(http.MethodPut, url("workspaces", f.ws.ID.String(), "time-zone"), api.WorkspaceTimeZone{TimeZone: "Europe/Berlin"}, nil)
	due := addField(f.ada, f.tasks.ID, "Due", "dateTime", nil)
	day := addField(f.ada, f.tasks.ID, "Day", "date", nil)
	inputs := []api.RecordInput{}
	for name, at := range map[string]string{
		"before": "2026-01-30T12:00:00+01:00", "first": "2026-01-31T00:00:00+01:00", "last": "2026-01-31T23:59:59+01:00",
		"next": "2026-02-01T00:00:00+01:00", "later": "2026-02-03T08:00:00+01:00", "none": "",
	} {
		values := map[string]any{f.title.ID.String(): name}
		if at != "" {
			values[due.ID.String()], values[day.ID.String()] = at, at[:10]
		}
		inputs = append(inputs, api.RecordInput{Values: values})
	}
	addRecordsWith(f.ada, f.tasks.ID, inputs)

	var chart api.View
	f.ada.ok(http.MethodPost, url("tables", f.tasks.ID.String(), "views"), map[string]any{"name": "Chart", "kind": "chart"}, &chart)
	operators := []string{"eq", "neq", "gt", "gte", "lt", "lte", "isEmpty", "isNotEmpty"}
	variables := []pages.Variable{{Name: "day", Type: pages.VarDate}, {Name: "span", Type: pages.VarDateRange}}
	blocks := []pages.Block{}
	cases := map[string]string{} // block id to what it has to select
	// A day on a date and time field and on a date field, and a range.
	want := map[string]map[string]string{
		"due day": {"eq": "first last", "neq": "before later next none", "gt": "later next", "gte": "first last later next",
			"lt": "before", "lte": "before first last"},
		"due span": {"eq": "first last next", "neq": "before later none", "gt": "later", "gte": "first last later next",
			"lt": "before", "lte": "before first last next"},
		"day day": {"eq": "first last", "neq": "before later next none", "gt": "later next", "gte": "first last later next",
			"lt": "before", "lte": "before first last"},
		"day span": {"eq": "first last next", "neq": "before later none", "gt": "later", "gte": "first last later next",
			"lt": "before", "lte": "before first last next"},
	}
	fields := map[string]api.Field{"due": due, "day": day}
	for _, name := range []string{"due day", "due span", "day day", "day span"} {
		field, variable, _ := strings.Cut(name, " ")
		for _, operator := range operators {
			filter := fieldIs(fields[field], operator, pageVar(variable))
			expected := want[name][operator]
			// A test for empty takes no value.
			if operator == "isEmpty" || operator == "isNotEmpty" {
				if variable != "day" {
					continue
				}
				filter.Value = nil
				expected = map[string]string{"isEmpty": "none", "isNotEmpty": "before first last later next"}[operator]
			}
			id := "b" + uuid.NewString()[:8]
			cases[id] = expected
			blocks = append(blocks, pageBlock(id, "view", len(blocks), map[string]any{"tableId": f.tasks.ID, "viewId": chart.ID, "filter": filter}))
		}
	}
	page := createPageWith(f.ada, f.base.ID, variables, blocks...)

	answer := pageData(f.ada, page.ID, map[string]any{"day": "2026-01-31", "span": map[string]any{"from": "2026-01-31", "to": "2026-02-01"}})
	for _, block := range blocks {
		var data struct {
			OK     bool
			Filter *api.Filter
		}
		if err := json.Unmarshal(answer.Blocks[block.ID], &data); err != nil || !data.OK || data.Filter == nil {
			t.Fatalf("%s: %v: %s", block.Props, err, answer.Blocks[block.ID])
		}
		got := names(f.ada, f.tasks, query(f.ada, f.tasks.ID, api.RecordsQuery{Filter: data.Filter}))
		slices.Sort(got)
		if strings.Join(got, " ") != cases[block.ID] {
			t.Errorf("%s: selects %v, want %q", block.Props, got, cases[block.ID])
		}
	}

	// Nothing set: nothing to narrow by.
	if got := string(pageData(f.ada, page.ID, nil, blocks[0].ID).Blocks[blocks[0].ID]); strings.Contains(got, `"filter"`) {
		t.Errorf("unset variables: %s", got)
	}
}

// A viewer gets the form without the fields they do not see. The data says how
// many fields the stored form fills in, so that the app refuses the rest.
func TestTheFormBlockCountsItsValuesForEveryViewer(t *testing.T) {
	f := newPageFixture(t)
	eve := f.s.member(f.ws.ID, "eve@example.org", "Eve", authz.RoleEditor)
	f.ada.ok(http.MethodPut, url("tables", f.log.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: f.note.ID, Access: api.RoleFieldAccess{Editor: "hide", Commenter: "edit", Viewer: "edit"}}},
	}, nil)
	page := createPage(f.ada, f.base.ID, "Log", pageBlock("b1", "form", 0, blocks.FormProps{TableID: f.log.ID,
		Fields: []blocks.FormBlockField{{FieldID: f.entry.ID}, {FieldID: f.note.ID, Default: "from the page"}}}))

	var seen pages.Page
	eve.ok(http.MethodGet, pagePath(page.ID), nil, &seen)
	if props := string(seen.Document.Blocks[0].Props); strings.Contains(props, f.note.ID.String()) {
		t.Fatalf("the hidden field is in the props: %s", props)
	}
	for _, c := range []*client{f.ada, eve} {
		var data blocks.FormData
		raw := pageData(c, page.ID, nil).Blocks["b1"]
		if err := json.Unmarshal(raw, &data); err != nil || data.Defaults != 1 {
			t.Fatalf("%v: %s", err, raw)
		}
	}
}
