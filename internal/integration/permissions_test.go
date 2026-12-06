package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/webhooks"
)

// Granular permissions (docs/PERMISSIONS.md). The leak tests below put a
// secret value in a hidden field and in a hidden table, and then ask for it
// through every path data leaves the server: as each restricted role, and
// as visitors of a published view and a published form. None may find it.

const (
	secretSalary = "987654"  // the hidden field's value
	secretBonus  = "1975308" // a formula over it
	secretCode   = "TOPSECRET"
)

// hrBase is a base with a hidden field, a hidden table, and fields that read
// them in every way a value can travel.
type hrBase struct {
	s         *server
	ada       *client
	ws        api.WorkspaceInfo
	base      api.Base
	people    api.Table
	teams     api.Table
	secret    api.Table
	name      api.Field
	salary    api.Field // hidden from editor, commenter and viewer
	email     api.Field // read-only for editors
	bonus     api.Field // formula over salary
	vault     api.Field // link to the hidden table
	vaultCode api.Field // lookup through it
	members   api.Field // Teams: link to People
	payroll   api.Field // Teams: rollup of salary
	person    api.Record
	team      api.Record
	roles     map[authz.Role]*client
}

func newHRBase(t *testing.T) *hrBase {
	// Several tests walk every role through many requests from one address.
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.Limits.RequestsPerMinute = 1_000_000
		cfg.Limits.UserRequestsPerMinute = 1_000_000
		cfg.Limits.TokenRequestsPerMinute = 1_000_000
	})
	ada, ws := s.admin()
	h := &hrBase{s: s, ada: ada, ws: ws}
	h.base = createBase(ada, ws.ID, "HR")
	h.people = createTable(ada, h.base.ID, "People")
	h.teams = createTable(ada, h.base.ID, "Teams")
	h.secret = createTable(ada, h.base.ID, "Vault")
	h.name = primary(ada, h.people)
	h.salary = addField(ada, h.people.ID, "Salary", "number", map[string]any{"format": "integer"})
	h.email = addField(ada, h.people.ID, "Email", "text", nil)
	h.bonus = addField(ada, h.people.ID, "Bonus", "formula", map[string]any{"formula": "{Salary} * 2"})
	h.vault = addField(ada, h.people.ID, "Vault", "link", linkBody(h.secret.ID, "", ""))
	code := primary(ada, h.secret)
	h.vaultCode = addField(ada, h.people.ID, "Vault code", "lookup",
		map[string]any{"linkFieldId": h.vault.ID, "targetFieldId": code.ID, "mode": "first"})
	h.members = addField(ada, h.teams.ID, "Members", "link", linkBody(h.people.ID, "", ""))
	h.payroll = addField(ada, h.teams.ID, "Payroll", "rollup",
		map[string]any{"linkFieldId": h.members.ID, "targetFieldId": h.salary.ID, "mode": "sum"})

	vaultRecord := addRecordsWith(ada, h.secret.ID, []api.RecordInput{{Values: map[string]any{code.ID.String(): secretCode}}})[0]
	// A record of the hidden table in the trash, labelled with the secret.
	doomed := addRecordsWith(ada, h.secret.ID, []api.RecordInput{{Values: map[string]any{code.ID.String(): secretCode + " old"}}})[0]
	deleteRecords(ada, h.secret.ID, doomed.ID)
	h.person = addRecordsWith(ada, h.people.ID, []api.RecordInput{{Values: map[string]any{
		h.name.ID.String(): "Grace", h.salary.ID.String(): 987654, h.email.ID.String(): "grace@example.org",
		h.vault.ID.String(): []string{vaultRecord.ID.String()},
	}}})[0]
	teamName := primary(ada, h.teams)
	h.team = addRecordsWith(ada, h.teams.ID, []api.RecordInput{{Values: map[string]any{
		teamName.ID.String(): "Research", h.members.ID.String(): []string{h.person.ID.String()},
	}}})[0]

	h.roles = map[authz.Role]*client{authz.RoleAdmin: s.member(ws.ID, "hr-admin@example.org", "Admin", authz.RoleAdmin)}
	for _, role := range authz.RestrictedRoles {
		h.roles[role] = s.member(ws.ID, "hr-"+string(role)+"@example.org", strings.ToUpper(string(role[:1]))+string(role[1:]), role)
	}

	// Before any rule, an editor sees the secret: what follows is the rules'
	// doing.
	if body := string(getRecord(h.roles[authz.RoleEditor], h.people.ID, h.person.ID).body); !strings.Contains(body, secretSalary) {
		t.Fatalf("before the rules an editor does not see the salary: %s", body)
	}

	hideAll := api.RoleTableAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}
	editAll := api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"}
	ada.ok(http.MethodPut, url("tables", h.secret.ID.String(), "permissions"),
		api.TableAccessRequest{Access: hideAll, Fields: []api.FieldAccessRule{}}, nil)
	ada.ok(http.MethodPut, url("tables", h.people.ID.String(), "permissions"), api.TableAccessRequest{
		Access: editAll,
		Fields: []api.FieldAccessRule{
			{FieldID: h.salary.ID, Access: api.RoleFieldAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}},
			{FieldID: h.email.ID, Access: api.RoleFieldAccess{Editor: "read_only", Commenter: "edit", Viewer: "edit"}},
		},
	}, nil)
	return h
}

// restricted are the clients the rules apply to.
func (h *hrBase) restricted() map[authz.Role]*client {
	return map[authz.Role]*client{
		authz.RoleEditor: h.roles[authz.RoleEditor], authz.RoleCommenter: h.roles[authz.RoleCommenter],
		authz.RoleViewer: h.roles[authz.RoleViewer],
	}
}

// noSecret fails when a body holds a secret value, or the id or name of a
// hidden field or table.
func (h *hrBase) noSecret(t *testing.T, what string, body []byte) {
	t.Helper()
	text := string(body)
	for _, secret := range []string{
		secretSalary, secretBonus, secretCode,
		h.salary.ID.String(), h.bonus.ID.String(), h.vault.ID.String(), h.vaultCode.ID.String(),
		h.payroll.ID.String(), h.secret.ID.String(), "Salary", "Payroll",
	} {
		if strings.Contains(text, secret) {
			t.Errorf("%s leaks %q: %s", what, secret, text)
		}
	}
}

func TestHiddenFieldsAndTablesNeverLeak(t *testing.T) {
	h := newHRBase(t)
	people, teams := h.people.ID.String(), h.teams.ID.String()

	for role, c := range h.restricted() {
		t.Run(string(role), func(t *testing.T) {
			// Schema: the table and field lists.
			h.noSecret(t, "the table", c.send(http.MethodGet, url("tables", people), nil).body)
			h.noSecret(t, "the fields", c.send(http.MethodGet, url("tables", people, "fields"), nil).body)
			h.noSecret(t, "the linked table", c.send(http.MethodGet, url("tables", teams), nil).body)
			h.noSecret(t, "the table list", c.send(http.MethodGet, url("bases", h.base.ID.String(), "tables"), nil).body)
			h.noSecret(t, "the overview", c.send(http.MethodGet, url("bases", h.base.ID.String(), "overview"), nil).body)
			c.send(http.MethodGet, url("tables", h.secret.ID.String()), nil).wantStatus(http.StatusNotFound)
			c.send(http.MethodPost, url("tables", h.secret.ID.String(), "records", "query"), api.RecordsQuery{}).
				wantStatus(http.StatusNotFound)
			c.send(http.MethodGet, url("fields", h.salary.ID.String()), nil).wantStatus(http.StatusNotFound)
			c.send(http.MethodGet, url("fields", h.salary.ID.String(), "impact"), nil).wantStatus(http.StatusNotFound)

			// Records: a page, one record, and the linked table's rollup.
			h.noSecret(t, "a page", c.send(http.MethodPost, url("tables", people, "records", "query"), api.RecordsQuery{}).body)
			h.noSecret(t, "a record", getRecord(c, h.people.ID, h.person.ID).body)
			h.noSecret(t, "the linked records", c.send(http.MethodPost, url("tables", teams, "records", "query"), api.RecordsQuery{}).body)

			// Asking for a hidden field by id is refused as if it did not
			// exist, in filters, sorts, groups, summaries and colours.
			gt := api.Filter{Operator: "gt", FieldID: &h.salary.ID, Value: 1}
			for what, body := range map[string]any{
				"filter":      api.RecordsQuery{Filter: &gt},
				"sort":        api.RecordsQuery{Sorts: []api.Sort{{FieldID: h.salary.ID, Direction: "asc"}}},
				"fields":      api.RecordsQuery{FieldIds: []uuid.UUID{h.salary.ID}},
				"search in":   api.RecordsQuery{Search: secretSalary, SearchFieldIds: []uuid.UUID{h.salary.ID}},
				"colour rule": api.RecordsQuery{ColorRules: []api.GridColorRule{{Color: "red", Filter: &gt}}},
			} {
				r := c.send(http.MethodPost, url("tables", people, "records", "query"), body)
				if r.status == http.StatusOK && what != "fields" && what != "search in" {
					t.Errorf("a %s on a hidden field: status 200: %s", what, r.body)
				}
				h.noSecret(t, what, r.body)
			}
			var page api.RecordsPage
			c.ok(http.MethodPost, url("tables", people, "records", "query"), api.RecordsQuery{Search: secretSalary}, &page)
			if len(page.Records) != 0 {
				t.Errorf("searching the records for the hidden value finds %d", len(page.Records))
			}
			r := c.send(http.MethodPost, url("tables", people, "records", "groups"),
				api.RecordGroupsQuery{GroupFields: []uuid.UUID{h.salary.ID}})
			if r.status == http.StatusOK {
				t.Errorf("grouping by a hidden field: status 200: %s", r.body)
			}
			h.noSecret(t, "the groups", r.body)
			r = c.send(http.MethodPost, url("tables", people, "records", "summaries"),
				api.RecordSummariesQuery{Columns: []api.ColumnSummary{{FieldID: h.salary.ID, Operator: "sum"}}})
			if r.status == http.StatusOK {
				t.Errorf("summing a hidden field: status 200: %s", r.body)
			}
			h.noSecret(t, "the summaries", r.body)
			r = c.send(http.MethodPost, url("tables", teams, "records", "summaries"),
				api.RecordSummariesQuery{Columns: []api.ColumnSummary{{FieldID: h.payroll.ID, Operator: "sum"}}})
			h.noSecret(t, "the summary of a rollup", r.body)

			// History, search and export.
			h.noSecret(t, "the history", c.send(http.MethodGet,
				url("tables", people, "records", h.person.ID.String(), "history"), nil).body)
			for _, term := range []string{secretSalary, secretCode, "Salary", "Vault", "Payroll"} {
				h.noSecret(t, "the base search for "+term, searchBase(c, h.base.ID, term, nil).body)
			}
			for _, format := range []string{"csv", "json"} {
				h.noSecret(t, "a "+format+" export", c.send(http.MethodPost, url("tables", people, "export"),
					api.ExportRequest{Format: format}).body)
			}
			h.noSecret(t, "an export of the hidden field", c.send(http.MethodPost, url("tables", people, "export"),
				api.ExportRequest{Format: "csv", FieldIDs: []uuid.UUID{h.salary.ID}}).body)

			// A shared view that filters and sorts by the hidden field shows
			// each member what they may see, and exports without failing.
			view := h.sharedView(t)
			h.noSecret(t, "the view export", c.send(http.MethodPost, url("tables", people, "export"),
				api.ExportRequest{Format: "csv", ViewID: &view.ID}).body)

			// The base itself says what the role may do there.
			var base api.Base
			c.ok(http.MethodGet, url("bases", h.base.ID.String()), nil, &base)
			if base.Role != string(role) {
				t.Errorf("base role = %q, want %q", base.Role, role)
			}
			for _, capability := range base.Capabilities {
				if authz.Structural(authz.Action(capability)) {
					t.Errorf("a narrowed role may %s", capability)
				}
			}
			// So does the trash.
			h.noSecret(t, "the trash", c.send(http.MethodGet, url("workspaces", h.ws.ID.String(), "trash"), nil).body)
		})
	}

	// Owners and admins see everything, rules or not.
	for _, c := range []*client{h.ada, h.roles[authz.RoleAdmin]} {
		if body := string(getRecord(c, h.people.ID, h.person.ID).body); !strings.Contains(body, secretSalary) ||
			!strings.Contains(body, secretBonus) || !strings.Contains(body, secretCode) {
			t.Errorf("an admin does not see every value: %s", body)
		}
		getTable(c, h.secret.ID)
	}
}

// sharedView makes a shared grid of People that filters and sorts by the
// hidden field, as an owner may.
func (h *hrBase) sharedView(t *testing.T) api.View {
	t.Helper()
	view := createView(h.ada, h.people.ID, "Well paid "+uuid.NewString()[:8])
	h.ada.ok(http.MethodPatch, urlPathView(view.ID.String()), map[string]any{"config": map[string]any{
		"filter": api.Filter{Operator: "gt", FieldID: &h.salary.ID, Value: 1},
		"sorts":  []map[string]any{{"fieldId": h.salary.ID.String(), "direction": "desc"}},
	}}, nil)
	return view
}

func TestHiddenValuesStayOutOfHistoryAfterChanges(t *testing.T) {
	h := newHRBase(t)
	h.ada.ok(http.MethodPatch, url("tables", h.people.ID.String(), "records"), api.RecordsUpdate{Records: []api.RecordPatch{
		{ID: h.person.ID, Values: map[string]any{h.salary.ID.String(): 1234567}},
	}}, nil)
	viewer := h.roles[authz.RoleViewer]
	body := viewer.send(http.MethodGet, url("tables", h.people.ID.String(), "records", h.person.ID.String(), "history"), nil).body
	h.noSecret(t, "the history", body)
	if strings.Contains(string(body), "1234567") {
		t.Errorf("the history shows the new hidden value: %s", body)
	}
	var page api.RecordHistoryPage
	viewer.ok(http.MethodGet, url("tables", h.people.ID.String(), "records", h.person.ID.String(), "history"), nil, &page)
	for _, entry := range page.Entries {
		if entry.Action == "update" {
			t.Errorf("an update of only a hidden field is listed: %+v", entry)
		}
	}
	// The owner sees the change.
	owner := string(h.ada.send(http.MethodGet, url("tables", h.people.ID.String(), "records", h.person.ID.String(), "history"), nil).body)
	if !strings.Contains(owner, "1234567") {
		t.Errorf("the owner does not see the change: %s", owner)
	}
}

func TestPublishedViewsAndFormsShowWhatViewersSee(t *testing.T) {
	h := newHRBase(t)
	anonymous := h.s.browser()

	// A view link: the hidden column is not shown, though the view filters
	// and sorts by it.
	view := h.sharedView(t)
	var link struct {
		Path string `json:"path"`
	}
	h.ada.ok(http.MethodPost, urlPathView(view.ID.String())+"/link", map[string]any{}, &link)
	page := anonymous.send(http.MethodGet, link.Path, nil)
	page.wantStatus(http.StatusOK)
	h.noSecret(t, "the view link", page.body)
	if !strings.Contains(string(page.body), "Grace") {
		t.Errorf("the view link does not show the visible values: %s", page.body)
	}

	// A view of the hidden table is not shared at all.
	secretView := getTable(h.ada, h.secret.ID).Views[0]
	h.ada.ok(http.MethodPost, urlPathView(secretView.ID.String())+"/link", map[string]any{}, &link)
	anonymous.send(http.MethodGet, link.Path, nil).wantStatus(http.StatusNotFound)

	// A form: the hidden field is no question, and a value for it is not
	// stored.
	var form api.View
	h.ada.ok(http.MethodPost, url("tables", h.people.ID.String(), "views"), map[string]any{"name": "Apply", "kind": "form"}, &form)
	h.ada.ok(http.MethodPost, urlPathView(form.ID.String())+"/form-link", map[string]any{}, &link)
	public := url("forms", strings.TrimPrefix(link.Path, "/forms/"))
	schema := anonymous.send(http.MethodGet, public, nil)
	schema.wantStatus(http.StatusOK)
	h.noSecret(t, "the form", schema.body)
	r := anonymous.send(http.MethodPost, public+"/responses", map[string]any{"values": map[string]any{
		h.name.ID.String(): "Applicant", h.salary.ID.String(): 5,
	}})
	if r.status == http.StatusNoContent {
		var stored int
		if err := h.s.pool.QueryRow(context.Background(), `SELECT count(*) FROM deskdb.record_history
			WHERE table_id = $1 AND changes::text LIKE '%'||$2||'%'`, h.people.ID, h.salary.ID.String()).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		// The person made in newHRBase set the salary; the applicant must not.
		if stored > 1 {
			t.Errorf("a published form stored a value of a hidden field")
		}
	}
}

func TestReadOnlyAndHiddenFieldsRefuseWrites(t *testing.T) {
	h := newHRBase(t)
	editor := h.roles[authz.RoleEditor]
	people := h.people.ID.String()

	// The table says which fields are read-only.
	table := getTable(editor, h.people.ID)
	email := fieldByName(t, table, "Email")
	if !email.ReadOnly || email.Access != "read_only" {
		t.Errorf("the email field is not marked read-only for an editor: %+v", email)
	}
	if name := fieldByName(t, table, "Name"); name.ReadOnly || name.Access != "" {
		t.Errorf("the name field is read-only for an editor: %+v", name)
	}

	update := func(values map[string]any) response {
		return editor.send(http.MethodPatch, url("tables", people, "records"),
			api.RecordsUpdate{Records: []api.RecordPatch{{ID: h.person.ID, Values: values}}})
	}
	update(map[string]any{h.email.ID.String(): "new@example.org"}).refused(http.StatusForbidden, "may only read the field \"Email\"")
	update(map[string]any{h.salary.ID.String(): 1}).refused(http.StatusUnprocessableEntity, "does not have")
	update(map[string]any{h.name.ID.String(): "Grace Hopper"}).wantStatus(http.StatusOK)
	editor.send(http.MethodPost, url("tables", people, "records"), api.RecordsCreate{Records: []api.RecordInput{
		{Values: map[string]any{h.email.ID.String(): "x@example.org"}},
	}}).refused(http.StatusForbidden, "may only read")

	// A record the editor creates or deletes keeps the hidden values intact:
	// the default of a hidden field still applies, and the trash keeps
	// every value.
	var created []api.Record
	editor.ok(http.MethodPost, url("tables", people, "records"), api.RecordsCreate{Records: []api.RecordInput{
		{Values: map[string]any{h.name.ID.String(): "New hire"}},
	}}, &created)
	h.noSecret(t, "the created record", toJSON(created))
	editor.ok(http.MethodPost, url("tables", people, "records", "delete"), map[string]any{"ids": []uuid.UUID{h.person.ID}}, nil)
	item := trashItem(h.ada, h.ws.ID, "record", h.person.ID)
	restore(h.ada, item).wantStatus(http.StatusOK)
	if body := string(getRecord(h.ada, h.people.ID, h.person.ID).body); !strings.Contains(body, secretSalary) {
		t.Errorf("deleting and restoring through an editor lost the hidden value: %s", body)
	}

	// The structure of a narrowed base belongs to owners and admins.
	editor.send(http.MethodPost, url("tables", people, "fields"), map[string]any{"name": "Notes", "type": "text"}).
		refused(http.StatusForbidden, "hidden from your role")
	editor.send(http.MethodPost, url("tables", h.teams.ID.String(), "duplicate"), map[string]any{"name": "Copy"}).
		refused(http.StatusForbidden, "hidden from your role")
	editor.send(http.MethodPost, url("bases", h.base.ID.String(), "tables"), map[string]any{"name": "More"}).
		refused(http.StatusForbidden, "hidden from your role")
	editor.send(http.MethodGet, url("bases", h.base.ID.String(), "template"), nil).
		refused(http.StatusForbidden, "hidden from your role")
	editor.send(http.MethodDelete, url("bases", h.base.ID.String()), nil).
		refused(http.StatusForbidden, "hidden from your role")
	editor.send(http.MethodPost, url("tables", people, "views"), map[string]any{"name": "Shared", "kind": "grid"}).
		refused(http.StatusForbidden, "hidden from your role")
	// A personal view is the editor's own, and cannot show a hidden field.
	var personal api.View
	editor.ok(http.MethodPost, url("tables", people, "views"), map[string]any{"name": "Mine", "personal": true}, &personal)
	editor.send(http.MethodPatch, urlPathView(personal.ID.String()), map[string]any{"config": map[string]any{
		"filter": api.Filter{Operator: "gt", FieldID: &h.salary.ID, Value: 1},
	}}).wantStatus(http.StatusUnprocessableEntity)

	// An import cannot map onto a read-only or hidden field.
	for _, field := range []uuid.UUID{h.email.ID, h.salary.ID} {
		plan := toJSON(api.ImportPlan{Mode: "append", HasHeader: true,
			Columns: []api.ImportColumnMap{{Index: 0, Action: "map", FieldID: &field}}})
		r := sendMultipart(editor, url("tables", people, "import"), map[string]string{"plan": string(plan)},
			"file", "rows.csv", []byte("Value\nx\n"))
		if r.status == http.StatusOK {
			t.Errorf("an import into a restricted field succeeded: %s", r.body)
		}
	}
}

func TestBaseRolesReplaceTheWorkspaceRoleInOneBase(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	inside := createBase(ada, ws.ID, "Inside")
	outside := createBase(ada, ws.ID, "Outside")
	inTable := createTable(ada, inside.ID, "Tasks")
	outTable := createTable(ada, outside.ID, "Tasks")
	viewer := s.member(ws.ID, "base-viewer@example.org", "Viewer", authz.RoleViewer)
	admin := s.member(ws.ID, "base-admin@example.org", "Admin", authz.RoleAdmin)
	viewerID := userID(s, "base-viewer@example.org")
	stranger := s.stranger("base-stranger@example.org", "Stranger")

	create := func(c *client, table api.Table) response {
		return c.send(http.MethodPost, url("tables", table.ID.String(), "records"),
			api.RecordsCreate{Records: []api.RecordInput{{Values: map[string]any{}}}})
	}
	create(viewer, inTable).wantStatus(http.StatusForbidden)

	roleURL := url("bases", inside.ID.String(), "members", viewerID.String(), "role")
	var perms api.BasePermissions
	ada.ok(http.MethodPut, roleURL, api.BaseRoleRequest{Role: "editor"}, &perms)
	found := false
	for _, m := range perms.Members {
		if m.UserID == viewerID {
			found = m.BaseRole == "editor" && m.WorkspaceRole == "viewer"
		}
	}
	if !found {
		t.Errorf("the permissions do not list the base role: %+v", perms.Members)
	}
	create(viewer, inTable).wantStatus(http.StatusCreated)
	create(viewer, outTable).wantStatus(http.StatusForbidden)
	var base api.Base
	viewer.ok(http.MethodGet, url("bases", inside.ID.String()), nil, &base)
	if base.Role != "editor" || !containsString(base.Capabilities, "records.write") {
		t.Errorf("the base does not report the base role: %+v", base)
	}

	// Owners and admins have their role everywhere, and only they set roles.
	adminID := userID(s, "base-admin@example.org")
	ada.send(http.MethodPut, url("bases", inside.ID.String(), "members", adminID.String(), "role"),
		api.BaseRoleRequest{Role: "viewer"}).refused(http.StatusUnprocessableEntity, "every base")
	viewer.send(http.MethodPut, roleURL, api.BaseRoleRequest{Role: "editor"}).wantStatus(http.StatusForbidden)
	stranger.send(http.MethodPut, roleURL, api.BaseRoleRequest{Role: "editor"}).wantStatus(http.StatusNotFound)
	admin.ok(http.MethodPut, roleURL, api.BaseRoleRequest{Role: "workspace"}, nil)
	create(viewer, inTable).wantStatus(http.StatusForbidden)

	// A base role goes with the membership.
	admin.ok(http.MethodPut, roleURL, api.BaseRoleRequest{Role: "commenter"}, nil)
	ada.send(http.MethodDelete, url("workspaces", ws.ID.String(), "members", viewerID.String()), nil).wantStatus(http.StatusNoContent)
	if n := s.count(`SELECT count(*) FROM deskdb.base_roles WHERE user_id = $1`, viewerID); n != 0 {
		t.Errorf("%d base roles outlived the membership", n)
	}
}

func TestPermissionChangesAreAuditedAndAnnounced(t *testing.T) {
	h := newHRBase(t)
	if n := h.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE action = 'permission.table' AND workspace_id = $1`, h.ws.ID); n != 2 {
		t.Errorf("%d audit events for table rules, want 2", n)
	}
	var perms api.BasePermissions
	h.ada.ok(http.MethodGet, url("bases", h.base.ID.String(), "permissions"), nil, &perms)
	for _, table := range perms.Tables {
		if table.TableID == h.secret.ID && table.Access.Viewer != "hide" {
			t.Errorf("the hidden table reads as %+v", table.Access)
		}
		for _, f := range table.Fields {
			if f.FieldID == h.salary.ID && f.Access.Editor != "hide" {
				t.Errorf("the salary reads as %+v", f.Access)
			}
		}
	}

	// The primary field cannot be hidden: links show it.
	h.ada.send(http.MethodPut, url("tables", h.people.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: h.name.ID, Access: api.RoleFieldAccess{Editor: "edit", Commenter: "edit", Viewer: "hide"}}},
	}).refused(http.StatusUnprocessableEntity, "primary field")

	// Everyone following the base hears of a change.
	conn := openLive(t, h.s, ticket(t, h.ada).Ticket)
	conn.expect(api.MsgReady)
	conn.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceBase, ID: h.base.ID.String()})
	conn.expect(api.MsgSubscribed)

	// Lifting the rules gives the value back at once.
	h.ada.ok(http.MethodPut, url("tables", h.people.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"}, Fields: []api.FieldAccessRule{},
	}, nil)
	if body := string(getRecord(h.roles[authz.RoleViewer], h.people.ID, h.person.ID).body); !strings.Contains(body, secretSalary) {
		t.Errorf("the salary is still hidden after the rule went: %s", body)
	}
	for {
		if m := conn.expect(api.MsgEvent); m.Name == "permissions.changed" {
			break
		}
	}
}

func TestNotificationsAboutHiddenTablesAreUnavailable(t *testing.T) {
	f := newNotifyFixture(t)
	f.notify(f.mention("before the rule"))

	// Hiding the table from editors hides what Grace was already told.
	f.ada.ok(http.MethodPut, url("tables", f.table.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "hide", Commenter: "edit", Viewer: "edit"}, Fields: []api.FieldAccessRule{},
	}, nil)
	page := inbox(f.grace, "")
	if len(page.Items) != 1 || page.Items[0].Available || page.Items[0].Excerpt != "" || page.Items[0].Title != "" {
		t.Fatalf("an entry about a hidden table shows %+v", page.Items)
	}
	// And she is told nothing new about it.
	if id := f.notify(f.mention("after the rule")); id != uuid.Nil {
		t.Fatal("Grace was notified about a table hidden from her")
	}

	// Lifting the rule makes it available again.
	f.ada.ok(http.MethodPut, url("tables", f.table.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"}, Fields: []api.FieldAccessRule{},
	}, nil)
	if page := inbox(f.grace, ""); len(page.Items) != 1 || !page.Items[0].Available {
		t.Fatalf("after the rule went: %+v", page.Items)
	}
}

func TestWebhookPayloadsLeaveOutWhatTheOwnerMayNotSee(t *testing.T) {
	s := startWebhooks(t)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "HR")
	people := createTable(admin, base.ID, "People")
	salary := addField(admin, people.ID, "Salary", "number", nil)
	rc := newReceiver(t)

	owner := s.member(ws.ID, "hooks@example.org", "Hugo", authz.RoleAdmin)
	createWebhook(owner, base.ID, api.WebhookCreate{
		Name: "Sync", URL: rc.srv.URL, Events: []string{webhooks.EventRecordCreated},
	})
	admin.ok(http.MethodPut, url("tables", people.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{{FieldID: salary.ID, Access: api.RoleFieldAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}}},
	}, nil)
	// The owner becomes an editor: they can no longer manage webhooks, so the
	// webhook is turned off and sends nothing, narrowed or not (P6).
	admin.ok(http.MethodPatch, url("workspaces", ws.ID.String(), "members", userID(s, "hooks@example.org").String()),
		map[string]string{"role": "editor"}, nil)

	addRecordsWith(admin, people.ID, []api.RecordInput{{Values: map[string]any{salary.ID.String(): 987654}}})
	waitFor(t, s, 0, "the webhook to be turned off", func() bool {
		var enabled bool
		if err := s.pool.QueryRow(context.Background(), `SELECT enabled FROM deskdb.webhooks WHERE base_id = $1`, base.ID).Scan(&enabled); err != nil {
			t.Fatal(err)
		}
		return !enabled
	})
	for _, g := range rc.all() {
		if body := string(g.body); strings.Contains(body, "987654") || strings.Contains(body, salary.ID.String()) {
			t.Fatalf("a webhook payload carries a field hidden from its owner: %s", body)
		}
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// An automation acts as its owner, and its runs keep what the owner could
// read. A member the rules narrow must not read those values, nor see
// automations that name what is hidden from them.
func TestAutomationHistoryAndDefinitionsLeaveOutWhatIsHidden(t *testing.T) {
	h := newHRBase(t)
	adaID := userID(h.s, adminEmail)
	nameRef := "trigger.record.values." + h.name.ID.String()
	salaryRef := "trigger.record.values." + h.salary.ID.String()
	notify := func(body string) []api.AutomationAction {
		return []api.AutomationAction{{
			Type: "user.notify", To: []api.AutomationValue{fixed(adaID.String())},
			Subject: &api.AutomationValue{Template: "New {{" + nameRef + "}}"},
			Body:    &api.AutomationValue{Template: body},
		}}
	}
	trigger := api.AutomationTrigger{Type: "record.created", TableID: &h.people.ID}
	reads := createAutomation(h.ada, h.base.ID, api.AutomationInput{
		Name: "Pay slip", Enabled: true, Trigger: trigger, Actions: notify("Pay {{" + salaryRef + "}}"),
	})
	plain := createAutomation(h.ada, h.base.ID, api.AutomationInput{
		Name: "Welcome", Enabled: true, Trigger: trigger, Actions: notify("Welcome aboard"),
	})
	vaultAutomation := createAutomation(h.ada, h.base.ID, api.AutomationInput{
		Name: "Vault watch", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &h.secret.ID},
	})

	addRecordsWith(h.ada, h.people.ID, []api.RecordInput{{Values: map[string]any{
		h.name.ID.String(): "Heidi", h.salary.ID.String(): 555111,
	}}})
	addRecordsWith(h.ada, h.secret.ID, []api.RecordInput{{Values: map[string]any{
		primary(h.ada, h.secret).ID.String(): secretCode + " new",
	}}})
	waitRuns(h.ada, reads.ID, 1)
	waitRuns(h.ada, plain.ID, 1)
	waitRuns(h.ada, vaultAutomation.ID, 1)

	// The owner sees the salary in the history: the values are really there.
	adminBody := h.ada.send(http.MethodGet, url("automations", reads.ID.String(), "runs"), nil).body
	if !strings.Contains(string(adminBody), "555111") {
		t.Fatalf("the admin's run history lacks the values: %s", adminBody)
	}

	for role, c := range h.restricted() {
		// The editor is allowed to manage automations; the others are not
		// and see nothing at all.
		list := c.send(http.MethodGet, url("bases", h.base.ID.String(), "automations"), nil)
		if role != authz.RoleEditor {
			list.wantStatus(http.StatusForbidden)
			continue
		}
		list.wantStatus(http.StatusOK)
		var found []api.Automation
		list.into(&found)
		if len(found) != 1 || found[0].ID != plain.ID {
			t.Fatalf("%s sees automations %+v, want only %q", role, found, plain.Name)
		}
		h.noSecret(t, string(role)+" automation list", list.body)
		for _, hidden := range []api.Automation{reads, vaultAutomation} {
			c.send(http.MethodGet, url("automations", hidden.ID.String()), nil).wantStatus(http.StatusNotFound)
			c.send(http.MethodGet, url("automations", hidden.ID.String(), "runs"), nil).wantStatus(http.StatusNotFound)
			c.send(http.MethodPost, url("automations", hidden.ID.String(), "test"), map[string]any{}).wantStatus(http.StatusNotFound)
			c.send(http.MethodPatch, url("automations", hidden.ID.String()), map[string]any{"name": "x"}).wantStatus(http.StatusNotFound)
		}
		runs := c.send(http.MethodGet, url("automations", plain.ID.String(), "runs"), nil)
		runs.wantStatus(http.StatusOK)
		h.noSecret(t, string(role)+" run history", runs.body)
		if strings.Contains(string(runs.body), "555111") {
			t.Errorf("%s reads hidden values or step data of a run: %s", role, runs.body)
		}
		var page api.AutomationRunsPage
		runs.into(&page)
		if len(page.Runs) != 1 || page.Runs[0].Status != "succeeded" || len(page.Runs[0].Steps) != 1 {
			t.Fatalf("%s sees runs %+v", role, page.Runs)
		}
	}
}

// Trash restore and automations follow the member's role in the base, both
// when it is lower and when it is higher than their workspace role.
func TestTrashRestoreAndAutomationsUseTheBaseRole(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Finance")
	table := createTable(ada, base.ID, "Ledger")
	title := primary(ada, table)
	demoted := s.member(ws.ID, "demoted@example.org", "Demoted", authz.RoleEditor)
	promoted := s.member(ws.ID, "promoted@example.org", "Promoted", authz.RoleViewer)
	ada.ok(http.MethodPut, url("bases", base.ID.String(), "members", userID(s, "demoted@example.org").String(), "role"),
		api.BaseRoleRequest{Role: "viewer"}, nil)
	ada.ok(http.MethodPut, url("bases", base.ID.String(), "members", userID(s, "promoted@example.org").String(), "role"),
		api.BaseRoleRequest{Role: "editor"}, nil)

	gone := addRecords(ada, table, "one", "two")
	deleteRecords(ada, table.ID, gone[0].ID, gone[1].ID)
	restore(demoted, trashItem(ada, ws.ID, "record", gone[0].ID)).wantStatus(http.StatusForbidden)
	restore(promoted, trashItem(ada, ws.ID, "record", gone[1].ID)).wantStatus(http.StatusOK)
	if len(listTrash(ada, ws.ID)) != 1 {
		t.Fatalf("the trash holds %+v", listTrash(ada, ws.ID))
	}

	in := api.AutomationInput{
		Name:    "Ledger watch",
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &table.ID},
		Actions: []api.AutomationAction{{Type: "record.create", TableID: &table.ID, Values: values(title, fixed("x"))}},
	}
	automationsURL := url("bases", base.ID.String(), "automations")
	demoted.send(http.MethodPost, automationsURL, in).wantStatus(http.StatusForbidden)
	demoted.send(http.MethodGet, automationsURL, nil).wantStatus(http.StatusForbidden)
	promoted.send(http.MethodPost, automationsURL, in).wantStatus(http.StatusCreated)
}

// A notification an automation sends to a member is written with what that
// member may see: fields their rules hide are left out of it.
func TestAutomationNotificationsLeaveOutFieldsHiddenFromTheRecipient(t *testing.T) {
	h := newHRBase(t)
	adaID := userID(h.s, adminEmail)
	viewerID := userID(h.s, "hr-viewer@example.org")
	nameRef := "trigger.record.values." + h.name.ID.String()
	salaryRef := "trigger.record.values." + h.salary.ID.String()
	a := createAutomation(h.ada, h.base.ID, api.AutomationInput{
		Name: "Announce", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &h.people.ID},
		Actions: []api.AutomationAction{{
			Type: "user.notify", To: []api.AutomationValue{fixed(adaID.String()), fixed(viewerID.String())},
			Subject: &api.AutomationValue{Template: "{{" + nameRef + "}} joined"},
			Body:    &api.AutomationValue{Template: "Pay {{" + salaryRef + "}}"},
		}},
	})
	addRecordsWith(h.ada, h.people.ID, []api.RecordInput{{Values: map[string]any{
		h.name.ID.String(): "Heidi", h.salary.ID.String(): 555111,
	}}})
	waitRuns(h.ada, a.ID, 1)

	admin := inbox(h.ada, "").Items
	if len(admin) != 1 || admin[0].Title != "Heidi joined" || admin[0].Excerpt != "Pay 555111" {
		t.Fatalf("the owner's inbox: %+v", admin)
	}
	viewer := inbox(h.roles[authz.RoleViewer], "")
	if len(viewer.Items) != 1 || viewer.Items[0].Title != "Heidi joined" {
		t.Fatalf("the viewer's inbox: %+v", viewer.Items)
	}
	h.noSecret(t, "the viewer's notification", mustJSON(t, viewer))
	if strings.Contains(viewer.Items[0].Excerpt, "555111") {
		t.Fatalf("the viewer reads the salary: %+v", viewer.Items[0])
	}
}

// A copy of a table or of a field has the rules of its source, so copying
// reveals nothing the rules hide.
func TestDuplicatesKeepTheRulesOfTheirSource(t *testing.T) {
	h := newHRBase(t)

	var salaryCopy api.Field
	h.ada.ok(http.MethodPost, url("fields", h.salary.ID.String(), "duplicate"),
		map[string]any{"name": "Salary copy", "copyValues": true}, &salaryCopy)
	vaultCopy := duplicateTable(h.ada, h.secret.ID, "Vault copy", true)
	peopleCopy := duplicateTable(h.ada, h.people.ID, "People copy", true)

	for role, c := range h.restricted() {
		// The copy of the hidden field is hidden with its values.
		body := getRecord(c, h.people.ID, h.person.ID).body
		if strings.Contains(string(body), secretSalary) || strings.Contains(string(body), salaryCopy.ID.String()) {
			t.Errorf("%s sees the copy of a hidden field: %s", role, body)
		}
		// The copy of the hidden table is hidden.
		c.send(http.MethodGet, url("tables", vaultCopy.ID.String()), nil).wantStatus(http.StatusNotFound)
		// A copy of People hides the same fields as People.
		var copied api.Table
		c.ok(http.MethodGet, url("tables", peopleCopy.ID.String()), nil, &copied)
		page := query(c, peopleCopy.ID, api.RecordsQuery{})
		h.noSecret(t, string(role)+" reads the copy of People", mustJSON(t, copied))
		h.noSecret(t, string(role)+" reads the records of the copy of People", mustJSON(t, page))
	}
}
