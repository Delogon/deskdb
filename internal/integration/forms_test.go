package integration

import (
	"net/http"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
)

func TestFormSubmissionChecksSavedFields(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Projects")
	table := createTable(admin, base.ID, "Tasks")
	primary := primary(admin, table)
	notes := fieldNamed(admin, table, "Notes")
	var view api.View
	admin.ok(http.MethodPost, url("tables", table.ID.String(), "views"), map[string]any{
		"name": "Intake", "kind": "form", "personal": true,
	}, &view)
	config := map[string]any{
		"form": map[string]any{"fields": []any{
			map[string]any{"fieldId": primary.ID, "label": "Request name", "help": "Use a short title", "required": true},
		}},
	}
	admin.send(http.MethodPatch, url("views", view.ID.String()), map[string]any{"config": config}).wantStatus(http.StatusOK)

	path := url("tables", table.ID.String(), "records")
	submit := func(actor *client, values map[string]any) response {
		return actor.send(http.MethodPost, path, api.RecordsCreate{
			FormViewID: &view.ID, Records: []api.RecordInput{{Values: values}},
		})
	}
	submit(admin, map[string]any{primary.ID.String(): "  "}).
		refused(http.StatusUnprocessableEntity, "Enter a value for Request name")
	submit(admin, map[string]any{primary.ID.String(): "Launch", notes.ID.String(): "A hidden value"}).
		refused(http.StatusUnprocessableEntity, "not shown")
	if got := query(admin, table.ID, api.RecordsQuery{}).Records; len(got) != 0 {
		t.Fatalf("rejected form submissions created records: %+v", got)
	}
	valid := submit(admin, map[string]any{primary.ID.String(): "Launch"})
	valid.wantStatus(http.StatusCreated)
	var records []api.Record
	valid.into(&records)
	if len(records) != 1 || records[0].Values[primary.ID.String()] != "Launch" {
		t.Fatalf("created records = %+v", records)
	}
	const otherEmail = "editor@example.org"
	other := s.stranger(otherEmail, "Editor")
	if _, err := s.pool.Exec(t.Context(), `
		INSERT INTO deskdb.memberships (workspace_id, user_id, role)
		SELECT $1, id, 'editor' FROM deskdb.users WHERE email = $2`, ws.ID, otherEmail); err != nil {
		t.Fatal(err)
	}
	submit(other, map[string]any{primary.ID.String(): "Private view URL"}).wantStatus(http.StatusNotFound)
}
