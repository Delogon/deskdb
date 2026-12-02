package integration

import (
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

func TestManagePersonalAndSharedViews(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	const editorEmail = "editor@example.org"
	editor := s.stranger(editorEmail, "Editor")
	if _, err := s.pool.Exec(t.Context(), `
		INSERT INTO deskdb.memberships (workspace_id, user_id, role)
		SELECT $1, id, 'editor' FROM deskdb.users WHERE email = $2`, ws.ID, editorEmail); err != nil {
		t.Fatal(err)
	}

	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	viewsURL := url("tables", table.ID.String(), "views")
	initial := table.Views[0]
	var personal, shared, copy api.View
	admin.ok(http.MethodPost, viewsURL, map[string]any{
		"name": "Private notes", "kind": "list", "personal": true,
	}, &personal)
	admin.ok(http.MethodPost, viewsURL, map[string]any{
		"name": "Schedule", "kind": "calendar",
	}, &shared)
	if personal.Kind != "list" || !personal.Personal || shared.Kind != "calendar" || shared.Personal {
		t.Fatalf("unexpected view kinds or visibility: personal=%+v shared=%+v", personal, shared)
	}
	personalURL := url("views", personal.ID.String())
	sharedURL := url("views", shared.ID.String())
	checkVisible := func(actor *client, ids ...uuid.UUID) {
		t.Helper()
		var actual []uuid.UUID
		for _, view := range getTable(actor, table.ID).Views {
			actual = append(actual, view.ID)
		}
		if !slices.Equal(actual, ids) {
			t.Fatalf("visible views = %v, want %v", actual, ids)
		}
	}
	checkVisible(admin, initial.ID, shared.ID, personal.ID)
	checkVisible(editor, initial.ID, shared.ID)
	editor.send(http.MethodPatch, personalURL, map[string]any{"name": "Read"}).wantStatus(http.StatusNotFound)
	editor.send(http.MethodPost, personalURL+"/duplicate", map[string]any{"name": "Copy"}).wantStatus(http.StatusNotFound)
	editor.send(http.MethodDelete, personalURL, nil).wantStatus(http.StatusNotFound)

	config := map[string]any{"columns": map[string]any{}, "search": "Budget"}
	admin.ok(http.MethodPatch, sharedURL, map[string]any{"config": config, "locked": true}, &shared)
	if !shared.Locked || !sameJSON(shared.Config, config) {
		t.Fatalf("shared configuration = %+v", shared)
	}
	editor.send(http.MethodPatch, sharedURL, map[string]any{"config": map[string]string{"search": "changed"}}).
		wantStatus(http.StatusConflict)
	admin.ok(http.MethodPost, sharedURL+"/duplicate", map[string]any{"name": "Schedule copy"}, &copy)
	if copy.Locked || copy.Kind != shared.Kind || !sameJSON(copy.Config, config) {
		t.Fatalf("duplicate configuration = %+v", copy)
	}
	admin.send(http.MethodPut, viewsURL+"/order", map[string]any{
		"ids": []uuid.UUID{copy.ID, initial.ID, shared.ID},
	}).wantStatus(http.StatusNoContent)
	checkVisible(admin, copy.ID, initial.ID, shared.ID, personal.ID)
	checkVisible(editor, copy.ID, initial.ID, shared.ID)

	admin.send(http.MethodDelete, personalURL, nil).wantStatus(http.StatusNoContent)
	item := trashItem(admin, ws.ID, "view", personal.ID)
	if got := listTrash(editor, ws.ID); len(got) != 0 {
		t.Fatalf("private view trash is visible to an editor: %+v", got)
	}
	restore(editor, item).wantStatus(http.StatusNotFound)
	purge(editor, item).wantStatus(http.StatusNotFound)
	restore(admin, item).wantStatus(http.StatusOK)
	checkVisible(admin, copy.ID, initial.ID, shared.ID, personal.ID)
	checkVisible(editor, copy.ID, initial.ID, shared.ID)
}

func TestKanbanStacksUseSupportedFieldsInTheSameTable(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	other := createTable(admin, base.ID, "Other")
	status := fieldNamed(admin, table, "Status")
	assignee := addField(admin, table.ID, "Assignee", "collaborator", nil)
	var view api.View
	admin.ok(http.MethodPost, url("tables", table.ID.String(), "views"), map[string]any{
		"name": "Board", "kind": "kanban",
	}, &view)
	stackBy := func(field uuid.UUID) map[string]any {
		return map[string]any{"config": map[string]any{"kanban": map[string]any{"stackFieldId": field}}}
	}
	path := url("views", view.ID.String())
	admin.send(http.MethodPatch, path, stackBy(status.ID)).wantStatus(http.StatusOK)
	admin.send(http.MethodPatch, path, stackBy(assignee.ID)).wantStatus(http.StatusOK)
	admin.send(http.MethodPatch, path, stackBy(primary(admin, table).ID)).wantStatus(http.StatusUnprocessableEntity)
	admin.send(http.MethodPatch, path, stackBy(fieldNamed(admin, other, "Status").ID)).wantStatus(http.StatusUnprocessableEntity)
	admin.send(http.MethodPatch, url("views", table.Views[0].ID.String()), stackBy(status.ID)).wantStatus(http.StatusUnprocessableEntity)
}

func TestGalleryFitIsSavedAndValidated(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	var view api.View
	admin.ok(http.MethodPost, url("tables", table.ID.String(), "views"), map[string]any{
		"name": "Gallery", "kind": "gallery",
	}, &view)
	body := func(fit string) map[string]any {
		return map[string]any{"config": map[string]any{"gallery": map[string]string{"fit": fit}}}
	}
	path := url("views", view.ID.String())
	admin.send(http.MethodPatch, path, body("contain")).wantStatus(http.StatusOK)
	admin.send(http.MethodPatch, path, body("stretch")).wantStatus(http.StatusUnprocessableEntity)
	admin.send(http.MethodPatch, url("views", table.Views[0].ID.String()), body("contain")).wantStatus(http.StatusUnprocessableEntity)
	config := getTable(admin, table.ID).Views[1].Config.(map[string]any)
	if !sameJSON(config["gallery"], map[string]string{"fit": "contain"}) {
		t.Fatalf("gallery configuration = %+v", config)
	}
}
