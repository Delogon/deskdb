package integration

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

// url joins the API prefix and path segments.
func url(segments ...string) string {
	return apiPrefix + "/" + strings.Join(segments, "/")
}

// unchanged reports whether the server's answer is what it was before. Two
// answers that decode to the same value describe the same state.
func unchanged(before, after any) bool {
	return reflect.DeepEqual(before, after)
}

// TestAStrangerSeesNothingOfAnotherWorkspace drives every endpoint that takes
// an id as a user who is not a member of the workspace the thing belongs to.
// Each must answer as if the thing did not exist, and nothing may change.
func TestAStrangerSeesNothingOfAnotherWorkspace(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	grace := s.stranger("grace@example.org", "Grace")

	// Ada's workspace, with something of every kind in it and two things in
	// the trash.
	base := createBase(ada, ws.ID, "Projects")
	created := createTable(ada, base.ID, "Tasks")
	priority := addField(ada, created.ID, "Priority", "number", nil)
	main := primary(ada, created).ID.String()
	priorityID := priority.ID.String()
	records := addRecordsWith(ada, created.ID, []api.RecordInput{
		{Values: map[string]any{main: "Keep", priorityID: 1}},
		{Values: map[string]any{main: "Gone", priorityID: 2}},
	})
	keep, gone := records[0], records[1]
	view := createView(ada, created.ID, "By priority")
	scratch := addField(ada, created.ID, "Scratch field", "text", nil)
	ada.send(http.MethodDelete, url("fields", scratch.ID.String()), nil).wantStatus(http.StatusNoContent)
	if n := deleteRecords(ada, created.ID, gone.ID); n != 1 {
		t.Fatalf("%d records deleted, want 1", n)
	}
	table := getTable(ada, created.ID)
	wsID, baseID, tableID := ws.ID.String(), base.ID.String(), table.ID.String()
	fieldID, viewID := priority.ID.String(), view.ID.String()

	// How everything is before Grace tries anything.
	basesBefore := listBases(ada, ws.ID)
	tablesBefore := listTables(ada, base.ID)
	recordsBefore := query(ada, table.ID, api.RecordsQuery{}).Records
	trashBefore := listTrash(ada, ws.ID)
	if len(trashBefore) != 2 {
		t.Fatalf("Ada's trash holds %d items, want a record and a field", len(trashBefore))
	}

	type endpoint struct {
		method, path string
		body         any
	}
	for _, e := range []endpoint{
		{http.MethodGet, url("workspaces", wsID, "trash"), nil},
		{http.MethodPatch, url("workspaces", wsID), map[string]string{"name": "Renamed"}},
		{http.MethodGet, url("workspaces", wsID, "bases"), nil},
		{http.MethodPost, url("workspaces", wsID, "bases"), map[string]string{"name": "Sneaked"}},

		{http.MethodGet, url("bases", baseID), nil},
		{http.MethodPatch, url("bases", baseID), map[string]string{"name": "Renamed"}},
		{http.MethodDelete, url("bases", baseID), nil},
		{http.MethodGet, url("bases", baseID, "tables"), nil},
		{http.MethodPost, url("bases", baseID, "tables"), map[string]string{"name": "Sneaked"}},
		{http.MethodGet, url("bases", baseID, "search") + "?q=Sneaked", nil},
		{http.MethodPut, url("bases", baseID, "tables", "order"), map[string]any{"ids": []uuid.UUID{table.ID}}},

		{http.MethodGet, url("tables", tableID), nil},
		{http.MethodPatch, url("tables", tableID), map[string]string{"name": "Renamed"}},
		{http.MethodDelete, url("tables", tableID), nil},
		{http.MethodPost, url("tables", tableID, "fields"), map[string]string{"name": "Sneaked", "type": "text"}},
		{http.MethodPut, url("tables", tableID, "fields", "order"), map[string]any{"ids": []uuid.UUID{priority.ID}}},
		{http.MethodPost, url("tables", tableID, "views"), map[string]string{"name": "Sneaked"}},
		{http.MethodPost, url("tables", tableID, "records", "query"), api.RecordsQuery{}},
		{http.MethodPost, url("tables", tableID, "records"), api.RecordsCreate{Records: []api.RecordInput{{Values: map[string]any{}}}}},
		{http.MethodPatch, url("tables", tableID, "records"),
			api.RecordsUpdate{Records: []api.RecordPatch{{ID: keep.ID, Values: map[string]any{priorityID: 99}}}}},
		{http.MethodPost, url("tables", tableID, "records", "delete"), map[string]any{"ids": []uuid.UUID{keep.ID}}},
		{http.MethodGet, url("tables", tableID, "records", keep.ID.String()), nil},

		{http.MethodPatch, url("fields", fieldID), map[string]any{"name": "Renamed"}},
		{http.MethodDelete, url("fields", fieldID), nil},
		{http.MethodPatch, url("views", viewID), map[string]string{"name": "Renamed"}},
		{http.MethodDelete, url("views", viewID), nil},
	} {
		grace.send(e.method, e.path, e.body).refused(http.StatusNotFound, "not found")
	}

	// The trash is closed to her as well: nothing can be brought back or
	// destroyed for good.
	for _, item := range trashBefore {
		restore(grace, item).wantStatus(http.StatusNotFound)
		purge(grace, item).wantStatus(http.StatusNotFound)
	}

	// A made-up id is refused in the same words, so the answers do not tell a
	// real id from an imagined one.
	grace.send(http.MethodGet, url("tables", uuid.NewString()), nil).refused(http.StatusNotFound, "table not found")

	// Nothing of Ada's changed.
	if got := listBases(ada, ws.ID); !unchanged(basesBefore, got) {
		t.Fatalf("Ada's bases went from %+v to %+v", basesBefore, got)
	}
	if got := listTables(ada, base.ID); !unchanged(tablesBefore, got) {
		t.Fatalf("Ada's tables went from %+v to %+v", tablesBefore, got)
	}
	if got := getTable(ada, table.ID); got.Name != table.Name || len(got.Fields) != len(table.Fields) || len(got.Views) != 2 {
		t.Fatalf("Ada's table went from %q with %d fields and 2 views to %q with %d and %d",
			table.Name, len(table.Fields), got.Name, len(got.Fields), len(got.Views))
	}
	if got := query(ada, table.ID, api.RecordsQuery{}).Records; !unchanged(recordsBefore, got) {
		t.Fatalf("Ada's records went from %+v to %+v", recordsBefore, got)
	}
	if got := len(listTrash(ada, ws.ID)); got != len(trashBefore) {
		t.Fatalf("Ada's trash went from %d items to %d", len(trashBefore), got)
	}
	// And the only thing Grace did that the audit log remembers is
	// signing in: every other action was refused before it happened.
	graceID := grace.session().User.ID
	if n := s.count(`SELECT count(*) FROM deskdb.audit_events WHERE actor_id = $1 AND action <> 'auth.sign_in'`, graceID); n != 0 {
		t.Fatalf("the audit log holds %d actions by Grace besides signing in", n)
	}

	// Grace's own list of workspaces does not mention Ada's.
	var mine []api.WorkspaceInfo
	grace.ok(http.MethodGet, url("workspaces"), nil, &mine)
	for _, w := range mine {
		if w.ID == ws.ID {
			t.Fatal("Ada's workspace is listed for Grace")
		}
	}
}
