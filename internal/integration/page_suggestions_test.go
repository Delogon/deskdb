package integration

// Page templates as suggestions: who is told, about which tables, and when a
// page or a dismissal takes the suggestion away.

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

func TestPageSuggestions(t *testing.T) {
	s := start(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "Desk")
	table := createTable(admin, base.ID, "Tasks")
	addField(admin, table.ID, "Assignee", "collaborator", nil)

	// open lists the page suggestions c is given for the table, hidden or not.
	find := func(c *client) []tablehealth.FindingView {
		var out []tablehealth.FindingView
		for _, f := range findingsOf(c, base.ID, table.ID) {
			if f.Kind == "page.task_tracker" {
				out = append(out, f)
			}
		}
		return out
	}
	count := func(c *client) int {
		var n tablehealth.SuggestionCount
		c.ok(http.MethodGet, url("bases", base.ID.String(), "suggestions", "count"), nil, &n)
		return n.Count
	}
	if got := find(admin); len(got) != 0 {
		t.Fatalf("an incomplete fit is suggested: %+v", got)
	}
	before := count(admin)

	// The count follows a new field without waiting for the daily check.
	due := addField(admin, table.ID, "Due date", "date", nil)
	if got := count(admin); got != before+1 {
		t.Fatalf("count = %d, want %d", got, before+1)
	}
	got := find(admin)
	if len(got) != 1 || !got[0].Suggestion || got[0].Evidence["template"] != "task_tracker" || got[0].Action != nil {
		t.Fatalf("suggestion = %+v", got)
	}
	var fields []uuid.UUID
	for _, f := range got[0].Fields {
		fields = append(fields, f.ID)
	}
	if !slices.Contains(fields, due.ID) {
		t.Fatalf("fields = %+v", got[0].Fields)
	}

	// Only people who may create pages are told.
	editor := s.member(ws.ID, "editor@example.org", "Editor", authz.RoleEditor)
	if len(find(editor)) != 1 || count(editor) == 0 {
		t.Fatal("an editor may create pages")
	}
	viewer := s.member(ws.ID, "viewer@example.org", "Viewer", authz.RoleViewer)
	if len(find(viewer)) != 0 || count(viewer) != 0 {
		t.Fatal("a viewer is told")
	}

	// Nor is somebody from whom the base keeps something: they cannot change
	// its structure, and the suggestion could name what they do not see.
	other := createTable(admin, base.ID, "People")
	addField(admin, other.ID, "Phone", "phone", nil)
	admin.ok(http.MethodPatch, url("fields", primary(admin, other).ID.String()), map[string]any{"personalData": true}, nil)
	if _, err := s.pool.Exec(context.Background(), `UPDATE deskdb.memberships SET personal_data = false
		WHERE user_id = (SELECT id FROM deskdb.users WHERE email = 'editor@example.org')`); err != nil {
		t.Fatal(err)
	}
	if len(find(editor)) != 0 || count(editor) != 0 {
		t.Fatal("a narrowed editor is told")
	}
	before = count(admin) - 1

	// Dismissed for good, and back.
	hide := func(how string) {
		admin.send(http.MethodPost, url("bases", base.ID.String(), "tables", table.ID.String(), "suggestions", "dismissals"),
			tablehealth.HideRequest{Kind: "page.task_tracker", FieldIDs: fields, How: how}).wantStatus(http.StatusOK)
	}
	hide("never")
	if got := find(admin); len(got) != 1 || !got[0].Dismissed || count(admin) != before {
		t.Fatalf("after never: %+v, count %d", got, count(admin))
	}
	hide("restore")
	if count(admin) != before+1 {
		t.Fatal("not restored")
	}

	// The page made from it takes it away, while it is a draft already.
	var made struct {
		Page          pages.Page  `json:"page"`
		CreatedTables []uuid.UUID `json:"createdTables"`
	}
	fromTemplate(admin, base.ID, "task_tracker", map[string]any{"access": "draft"}).
		into(&made)
	if got := find(admin); len(got) != 0 || count(admin) != before {
		t.Fatalf("with a page: %+v, count %d", got, count(admin))
	}
	admin.send(http.MethodDelete, url("pages", made.Page.ID.String()), nil).wantStatus(http.StatusNoContent)
	if count(admin) != before+1 {
		t.Fatal("not back after the page is gone")
	}
}
