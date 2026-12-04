package integration

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
)

// M4 review S8: the real cross-workspace risk is a member of one workspace
// putting another workspace's ids into a request. Each of these names Eve's
// objects, from the owner of a different workspace, and must be refused with
// 404 or 422 and change nothing.
func TestForeignIdsInRequestsAreRefusedAndChangeNothing(t *testing.T) {
	in := buildSnapInstance(t)
	ada := in.admin
	eve := in.s.stranger("eve@example.org", "Eve")
	other := createWorkspace(eve, "Eve's own")
	base := createBase(eve, other.ID, "Eve's base")
	table := createTable(eve, base.ID, "Eve's table")
	rec := addRecords(eve, table, "ZZ-EVE-MARKER")[0]
	eveMain := primary(eve, getTable(eve, table.ID))
	view := createView(eve, table.ID, "Eve's board")
	snap := in.take("Ada's snapshot")

	owners := fieldNamed(ada, getTable(ada, in.tasks.ID), "Owners")
	tableURL := func(id string, rest ...string) string { return url(append([]string{"tables", id}, rest...)...) }

	state := func() string {
		rows := in.s.rows(`
			SELECT 'bases ' || count(*) FROM deskdb.bases
			UNION ALL SELECT 'tables ' || count(*) FROM deskdb.tables
			UNION ALL SELECT 'fields ' || count(*) FROM deskdb.fields
			UNION ALL SELECT 'views ' || count(*) FROM deskdb.views
			UNION ALL SELECT 'links ' || count(*) FROM deskdb.links
			UNION ALL SELECT 'automations ' || count(*) FROM deskdb.automations
			UNION ALL SELECT 'webhooks ' || count(*) FROM deskdb.webhooks
			UNION ALL SELECT 'records ' || (SELECT count(*) FROM deskdb.record_history)
			UNION ALL SELECT 'runs ' || count(*) FROM deskdb.snapshot_runs
			ORDER BY 1`)
		return strings.Join(rows, "; ")
	}
	before := state()

	type attempt struct {
		name   string
		method string
		path   string
		body   any
	}
	attempts := []attempt{
		// Eve's ids in the body of a request to Ada's own objects.
		{"a link field to Eve's table", http.MethodPost, tableURL(in.tasks.ID.String(), "fields"),
			map[string]any{"name": "Foreign", "type": "link", "options": linkBody(table.ID, "", "")}},
		{"a lookup through Eve's field", http.MethodPost, tableURL(in.tasks.ID.String(), "fields"),
			map[string]any{"name": "Foreign lookup", "type": "lookup",
				"options": map[string]any{"linkFieldId": owners.ID, "targetFieldId": eveMain.ID, "mode": "first"}}},
		{"a link cell holding Eve's record", http.MethodPatch, tableURL(in.tasks.ID.String(), "records"),
			api.RecordsUpdate{Records: []api.RecordPatch{{ID: in.records[1].ID,
				Values: map[string]any{owners.ID.String(): []string{rec.ID.String()}}}}}},
		{"a fork into Eve's workspace", http.MethodPost, url("snapshots", snap.ID.String(), "fork"),
			map[string]any{"workspaceId": other.ID.String(), "name": "Stolen"}},
		{"an automation triggered by Eve's table", http.MethodPost, url("bases", in.base.ID.String(), "automations"),
			api.AutomationInput{Name: "Foreign", Enabled: true,
				Trigger: api.AutomationTrigger{Type: "record.created", TableID: &table.ID}}},
		{"an automation writing to Eve's table", http.MethodPost, url("bases", in.base.ID.String(), "automations"),
			api.AutomationInput{Name: "Foreign write", Enabled: true,
				Trigger: api.AutomationTrigger{Type: "record.created", TableID: &in.tasks.ID},
				Actions: []api.AutomationAction{{Type: "record.create", TableID: &table.ID,
					Values: map[string]api.AutomationValue{eveMain.ID.String(): fixed("x")}}}}},
		// Eve's ids in the path.
		{"reading Eve's table", http.MethodGet, tableURL(table.ID.String()), nil},
		{"changing Eve's table", http.MethodPatch, tableURL(table.ID.String()), map[string]any{"name": "Mine"}},
		{"deleting Eve's table", http.MethodDelete, tableURL(table.ID.String()), nil},
		{"reading Eve's records", http.MethodPost, tableURL(table.ID.String(), "records", "query"), api.RecordsQuery{}},
		{"adding a record to Eve's table", http.MethodPost, tableURL(table.ID.String(), "records"),
			api.RecordsCreate{Records: []api.RecordInput{{Values: map[string]any{eveMain.ID.String(): "x"}}}}},
		{"adding a field to Eve's table", http.MethodPost, tableURL(table.ID.String(), "fields"),
			map[string]any{"name": "Planted", "type": "text"}},
		{"changing Eve's field", http.MethodPatch, url("fields", eveMain.ID.String()), map[string]any{"name": "Mine"}},
		{"changing Eve's view", http.MethodPatch, url("views", view.ID.String()), map[string]any{"name": "Mine"}},
		{"duplicating Eve's view", http.MethodPost, url("views", view.ID.String(), "duplicate"), map[string]any{"name": "Copy"}},
		{"reading Eve's base", http.MethodGet, url("bases", base.ID.String()), nil},
		{"adding a table to Eve's base", http.MethodPost, url("bases", base.ID.String(), "tables"), map[string]any{"name": "Planted"}},
		{"snapshots of Eve's base", http.MethodPost, url("bases", base.ID.String(), "snapshots"), map[string]any{"name": "Taken"}},
		{"Eve's workspace", http.MethodGet, url("workspaces", other.ID.String()), nil},
		{"Eve's members", http.MethodGet, url("workspaces", other.ID.String(), "members"), nil},
		{"Eve's trash", http.MethodGet, url("workspaces", other.ID.String(), "trash"), nil},
		{"a base in Eve's workspace", http.MethodPost, url("workspaces", other.ID.String(), "bases"), map[string]any{"name": "Planted"}},
	}
	for _, a := range attempts {
		r := ada.send(a.method, a.path, a.body)
		if r.status != http.StatusNotFound && r.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: status %d, want 404 or 422: %.200s", a.name, r.status, r.body)
		}
		if strings.Contains(string(r.body), "ZZ-EVE-MARKER") || strings.Contains(string(r.body), "eve@example.org") {
			t.Errorf("%s: the answer shows something of Eve's: %.200s", a.name, r.body)
		}
	}
	if after := state(); after != before {
		t.Fatalf("a refused request changed something:\nbefore: %s\nafter:  %s", before, after)
	}
	if got := len(recordsOf(eve, table.ID)); got != 1 {
		t.Fatalf("Eve's table holds %d records, want 1", got)
	}
}
