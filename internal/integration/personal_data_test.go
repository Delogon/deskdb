package integration

import (
	"context"
	"net/http"
	neturl "net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/webhooks"
)

// Personal data (M6-A19, docs/PERMISSIONS.md "Personal data"). The tests put
// personal values in a flagged field, in a flagged table, and in fields that
// read them, and ask for them through every path data leaves the server: as
// each role without the permission, as a token without the capability, and as
// visitors of a published view and form. None may find them. The same paths
// then show them to those who may see them.

const (
	personalSalary = "987654"  // the flagged field's value
	personalBonus  = "1975308" // a formula over it
	personalCode   = "PERSONALCODE"
	personalBand   = "987" // a formula over the salary marked "not personal data"
)

func init() {
	// The endpoints of personal data in the role matrix and the audit tests.
	roleCases = append(roleCases,
		roleCase{"getPersonalData", authz.ActionMembersManage, send(http.MethodGet,
			func(f *roleFixture) string { return url("bases", f.base.ID.String(), "personal-data") }, nil)},
		roleCase{"getPersonalDataImpact", authz.ActionSchemaEdit, send(http.MethodGet,
			func(f *roleFixture) string { return url("bases", f.base.ID.String(), "personal-data", "impact") }, nil)},
		// Marking the fixture table would hide it from everyone after the
		// owner: the case marks it as the member and the first owner takes
		// the mark off again.
		roleCase{"setTablePersonalData", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
			path := url("tables", f.table.ID.String(), "personal-data")
			r := c.send(http.MethodPut, path, map[string]any{"personalData": true})
			f.ada.ok(http.MethodPut, path, map[string]any{"personalData": false}, nil)
			return r
		}},
		// The permission is given and taken back by the first owner, so that
		// every call is a change that gives it.
		roleCase{"setMemberPersonalData", authz.ActionMembersManage, func(f *roleFixture, c *client) response {
			id := userID(f.s, "role-editor@example.org")
			path := url("workspaces", f.ws.ID.String(), "members", id.String(), "personal-data")
			r := c.send(http.MethodPut, path, api.PersonalDataRequest{PersonalData: true})
			f.ada.ok(http.MethodPut, path, api.PersonalDataRequest{PersonalData: false}, nil)
			return r
		}},
		roleCase{"setBaseMemberPersonalData", authz.ActionMembersManage, func(f *roleFixture, c *client) response {
			id := userID(f.s, "role-editor@example.org")
			path := url("bases", f.base.ID.String(), "members", id.String(), "personal-data")
			yes := true
			r := c.send(http.MethodPut, path, api.BasePersonalDataRequest{PersonalData: &yes})
			f.ada.ok(http.MethodPut, path, api.BasePersonalDataRequest{PersonalData: nil}, nil)
			return r
		}},
	)
	auditedBy["setTablePersonalData"] = audit.PersonalFlagSet
	auditedBy["setMemberPersonalData"] = audit.PersonalPermissionGive
	auditedBy["setBaseMemberPersonalData"] = audit.PersonalPermissionGive
	auditReadOnly = append(auditReadOnly, "getPersonalData", "getPersonalDataImpact")
	auditedElsewhere[audit.PersonalFlagRemove] = "TestPersonalFlagFollowsWhatItReads"
	auditedElsewhere[audit.PersonalNotPersonalSet] = "TestPersonalFlagFollowsWhatItReads"
	auditedElsewhere[audit.PersonalNotPersonalOff] = "TestPersonalFlagFollowsWhatItReads"
	auditedElsewhere[audit.PersonalPermissionTake] = "TestThePermissionIsPerMemberAndPerBase"
	auditedElsewhere[audit.PersonalExport] = "TestPersonalExportsAreAudited"
	auditedElsewhere[audit.PersonalPayloadSet] = "TestWebhooksAndAutomationsCarryPersonalDataOnlyOnRequest"
}

// personalBase is a base with a flagged field, a flagged table and fields
// that read them in every way a value can travel.
type personalBase struct {
	s         *server
	ada       *client
	ws        api.WorkspaceInfo
	base      api.Base
	people    api.Table
	teams     api.Table
	vault     api.Table // flagged as a whole
	name      api.Field
	note      api.Field // not personal
	salary    api.Field // flagged
	bonus     api.Field // formula over salary
	band      api.Field // formula over salary, marked not personal
	vaultLink api.Field // link to the flagged table
	vaultCode api.Field // lookup through it
	members   api.Field // Teams: link to People
	payroll   api.Field // Teams: rollup of salary
	person    api.Record
	roles     map[authz.Role]*client
}

func newPersonalBase(t *testing.T) *personalBase {
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.Outbound.AllowedNetworks = loopback
		cfg.Limits.RequestsPerMinute = 1_000_000
		cfg.Limits.UserRequestsPerMinute = 1_000_000
		cfg.Limits.TokenRequestsPerMinute = 1_000_000
		cfg.Limits.SignInPerMinute = 1_000_000
	})
	ada, ws := s.admin()
	h := &personalBase{s: s, ada: ada, ws: ws}
	h.base = createBase(ada, ws.ID, "HR")
	h.people = createTable(ada, h.base.ID, "People")
	h.teams = createTable(ada, h.base.ID, "Teams")
	h.vault = createTable(ada, h.base.ID, "Vault")
	h.name = primary(ada, h.people)
	h.note = addField(ada, h.people.ID, "Note", "text", nil)
	h.salary = addField(ada, h.people.ID, "Salary", "number", map[string]any{"format": "integer"})
	h.bonus = addField(ada, h.people.ID, "Bonus", "formula", map[string]any{"formula": "{Salary} * 2"})
	h.band = addField(ada, h.people.ID, "Band", "formula", map[string]any{"formula": "{Salary} / 1000"})
	h.vaultLink = addField(ada, h.people.ID, "Vault", "link", linkBody(h.vault.ID, "", ""))
	code := primary(ada, h.vault)
	h.vaultCode = addField(ada, h.people.ID, "Vault code", "lookup",
		map[string]any{"linkFieldId": h.vaultLink.ID, "targetFieldId": code.ID, "mode": "first"})
	h.members = addField(ada, h.teams.ID, "Members", "link", linkBody(h.people.ID, "", ""))
	h.payroll = addField(ada, h.teams.ID, "Payroll", "rollup",
		map[string]any{"linkFieldId": h.members.ID, "targetFieldId": h.salary.ID, "mode": "sum"})

	vaultRecord := addRecordsWith(ada, h.vault.ID, []api.RecordInput{{Values: map[string]any{code.ID.String(): personalCode}}})[0]
	h.person = addRecordsWith(ada, h.people.ID, []api.RecordInput{{Values: map[string]any{
		h.name.ID.String(): "Grace", h.note.ID.String(): "a visible note", h.salary.ID.String(): 987654,
	}}})[0]
	updateRecords(ada, h.people.ID, api.RecordPatch{ID: h.person.ID, Values: map[string]any{h.vaultLink.ID.String(): []string{vaultRecord.ID.String()}}})
	teamName := primary(ada, h.teams)
	team := addRecordsWith(ada, h.teams.ID, []api.RecordInput{{Values: map[string]any{
		teamName.ID.String(): "Research",
	}}})[0]
	updateRecords(ada, h.teams.ID, api.RecordPatch{ID: team.ID, Values: map[string]any{h.members.ID.String(): []string{h.person.ID.String()}}})

	h.roles = map[authz.Role]*client{authz.RoleAdmin: s.member(ws.ID, "hr-admin@example.org", "Admin", authz.RoleAdmin)}
	for _, role := range authz.RestrictedRoles {
		h.roles[role] = s.member(ws.ID, "hr-"+string(role)+"@example.org", strings.ToUpper(string(role[:1]))+string(role[1:]), role)
	}
	// Before anything is marked, an editor sees everything.
	if body := string(getRecord(h.roles[authz.RoleEditor], h.people.ID, h.person.ID).body); !strings.Contains(body, personalSalary) {
		t.Fatalf("before the mark an editor does not see the salary: %s", body)
	}

	// The field and the table are marked; the rest follows from what reads them.
	ada.ok(http.MethodPatch, url("fields", h.salary.ID.String()), map[string]any{"personalData": true}, nil)
	ada.ok(http.MethodPut, url("tables", h.vault.ID.String(), "personal-data"), map[string]any{"personalData": true}, nil)
	// The age band is computed from the salary on purpose, and says so.
	ada.ok(http.MethodPatch, url("fields", h.band.ID.String()), map[string]any{"notPersonal": true}, nil)
	return h
}

func (h *personalBase) restricted() map[authz.Role]*client {
	return map[authz.Role]*client{
		authz.RoleEditor: h.roles[authz.RoleEditor], authz.RoleCommenter: h.roles[authz.RoleCommenter],
		authz.RoleViewer: h.roles[authz.RoleViewer],
	}
}

// personalFieldIDs are the fields no one without the permission may see or name.
func (h *personalBase) personalFieldIDs() []api.Field {
	return []api.Field{h.salary, h.bonus, h.vaultLink, h.vaultCode, h.payroll}
}

// noSecret fails when a body holds a personal value, or the id or name of a
// personal field.
func (h *personalBase) noSecret(t *testing.T, what string, body []byte) {
	t.Helper()
	text := string(body)
	for _, secret := range []string{personalSalary, personalBonus, personalCode, "Salary", "Payroll", "Vault code"} {
		if strings.Contains(text, secret) {
			t.Errorf("%s leaks %q: %s", what, secret, text)
		}
	}
	for _, f := range h.personalFieldIDs() {
		if strings.Contains(text, f.ID.String()) {
			t.Errorf("%s names the personal field %q: %s", what, f.Name, text)
		}
	}
}

func (h *personalBase) setPermission(workspace bool, who string, allowed bool) {
	h.s.t.Helper()
	id := userID(h.s, who)
	h.ada.ok(http.MethodPut, url("workspaces", h.ws.ID.String(), "members", id.String(), "personal-data"),
		api.PersonalDataRequest{PersonalData: allowed}, nil)
}

func TestPersonalFlagFollowsWhatItReads(t *testing.T) {
	h := newPersonalBase(t)
	table := getTable(h.ada, h.people.ID)
	for _, f := range table.Fields {
		want := map[uuid.UUID]bool{h.salary.ID: true, h.bonus.ID: true, h.vaultLink.ID: true, h.vaultCode.ID: true}[f.ID]
		if f.Personal != want {
			t.Errorf("%s: personal = %v, want %v", f.Name, f.Personal, want)
		}
		if f.PersonalData != (f.ID == h.salary.ID) {
			t.Errorf("%s: personalData = %v", f.Name, f.PersonalData)
		}
		if want && f.PersonalAccess != "clear" {
			t.Errorf("%s: personalAccess = %q for an owner", f.Name, f.PersonalAccess)
		}
	}
	if !tableField(t, table, "Band").NotPersonal {
		t.Errorf("the age band does not report its exception")
	}
	teams := getTable(h.ada, h.teams.ID)
	if !tableField(t, teams, "Payroll").Personal {
		t.Errorf("a rollup of a personal field is not personal")
	}
	if !getTable(h.ada, h.vault.ID).PersonalData {
		t.Errorf("the flagged table does not say so")
	}
	// Every field of the flagged table is personal, also future ones.
	later := addField(h.ada, h.vault.ID, "Later", "text", nil)
	if f := tableField(t, getTable(h.ada, h.vault.ID), later.Name); !f.Personal || f.PersonalData {
		t.Errorf("a field added to a flagged table: %+v", f)
	}

	// An exception is only for computed fields, and only for owners and admins.
	h.ada.send(http.MethodPatch, url("fields", h.note.ID.String()), map[string]any{"notPersonal": true}).
		refused(http.StatusUnprocessableEntity, "computed")
	h.ada.send(http.MethodPatch, url("fields", h.band.ID.String()), map[string]any{"notPersonal": true, "personalData": true}).
		refused(http.StatusUnprocessableEntity, "not both")
	h.setPermission(true, "hr-editor@example.org", true)
	editor := h.roles[authz.RoleEditor]
	editor.send(http.MethodPatch, url("fields", h.bonus.ID.String()), map[string]any{"notPersonal": true}).
		wantStatus(http.StatusForbidden)
	editor.send(http.MethodPatch, url("fields", h.salary.ID.String()), map[string]any{"personalData": false}).
		wantStatus(http.StatusForbidden)
	editor.send(http.MethodPut, url("tables", h.vault.ID.String(), "personal-data"), map[string]any{"personalData": false}).
		wantStatus(http.StatusForbidden)
	// Changing what an excepted field computes would carry the exception
	// over to anything, the raw salary included.
	editor.send(http.MethodPatch, url("fields", h.band.ID.String()), map[string]any{"options": map[string]any{"formula": "{Salary}"}}).
		wantStatus(http.StatusForbidden)
	editor.send(http.MethodPatch, url("fields", h.band.ID.String()), map[string]any{"description": "Salary in thousands"}).
		wantStatus(http.StatusOK)
	h.setPermission(true, "hr-editor@example.org", false)

	// The owner takes the exception off: the band follows the salary again.
	h.ada.ok(http.MethodPatch, url("fields", h.band.ID.String()), map[string]any{"notPersonal": false}, nil)
	if f := tableField(t, getTable(h.ada, h.people.ID), "Band"); !f.Personal || f.NotPersonal {
		t.Errorf("the band after the exception went: %+v", f)
	}
	// And the salary can be unmarked by an owner: everything follows.
	h.ada.ok(http.MethodPatch, url("fields", h.salary.ID.String()), map[string]any{"personalData": false}, nil)
	if f := tableField(t, getTable(h.ada, h.people.ID), "Bonus"); f.Personal {
		t.Errorf("the bonus is still personal after the salary was unmarked: %+v", f)
	}
	if n := h.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE workspace_id = $1 AND action = ANY($2)`,
		h.ws.ID, []string{string(audit.PersonalFlagRemove), string(audit.PersonalNotPersonalSet), string(audit.PersonalNotPersonalOff)}); n != 3 {
		t.Errorf("%d audit events for taking marks off and exceptions, want 3", n)
	}
}

func TestMembersWithoutThePermissionNeverSeePersonalData(t *testing.T) {
	h := newPersonalBase(t)
	people, teams := h.people.ID.String(), h.teams.ID.String()
	view := createView(h.ada, h.people.ID, "Well paid")
	h.ada.ok(http.MethodPatch, urlPathView(view.ID.String()), map[string]any{"config": map[string]any{
		"filter": api.Filter{Operator: "gt", FieldID: &h.salary.ID, Value: 1},
		"sorts":  []map[string]any{{"fieldId": h.salary.ID.String(), "direction": "desc"}},
	}}, nil)
	// A record of the flagged table in the trash, and one of People.
	spare := addRecordsWith(h.ada, h.vault.ID, []api.RecordInput{{Values: map[string]any{primary(h.ada, h.vault).ID.String(): personalCode}}})[0]
	deleteRecords(h.ada, h.vault.ID, spare.ID)

	for role, c := range h.restricted() {
		t.Run(string(role), func(t *testing.T) {
			// Schema: the table and field lists say what is hidden, by count.
			h.noSecret(t, "the table", c.send(http.MethodGet, url("tables", people), nil).body)
			h.noSecret(t, "the fields", c.send(http.MethodGet, url("tables", people, "fields"), nil).body)
			h.noSecret(t, "the linked table", c.send(http.MethodGet, url("tables", teams), nil).body)
			h.noSecret(t, "the flagged table", c.send(http.MethodGet, url("tables", h.vault.ID.String()), nil).body)
			h.noSecret(t, "the table list", c.send(http.MethodGet, url("bases", h.base.ID.String(), "tables"), nil).body)
			h.noSecret(t, "the overview", c.send(http.MethodGet, url("bases", h.base.ID.String(), "overview"), nil).body)
			c.send(http.MethodGet, url("fields", h.salary.ID.String()), nil).wantStatus(http.StatusNotFound)
			c.send(http.MethodGet, url("fields", h.salary.ID.String(), "impact"), nil).wantStatus(http.StatusNotFound)
			table := getTable(c, h.people.ID)
			if table.HiddenPersonalFields != 4 {
				t.Errorf("the table counts %d hidden personal fields, want 4", table.HiddenPersonalFields)
			}
			if f := tableField(t, table, "Band"); f.Personal {
				t.Errorf("the age band is personal for %s", role)
			}
			if f := tableField(t, table, "Note"); f.Personal || f.PersonalAccess != "" {
				t.Errorf("the note is personal for %s: %+v", role, f)
			}
			if got := getTable(c, h.vault.ID); len(got.Fields) != 0 || !got.PersonalData || got.HiddenPersonalFields < 2 {
				t.Errorf("the flagged table for %s: %d fields, %d hidden", role, len(got.Fields), got.HiddenPersonalFields)
			}

			// Records: a page, one record, the linked tables.
			page := c.send(http.MethodPost, url("tables", people, "records", "query"), api.RecordsQuery{})
			h.noSecret(t, "a page", page.body)
			if !strings.Contains(string(page.body), "a visible note") {
				t.Errorf("the visible values are gone: %s", page.body)
			}
			if !strings.Contains(string(page.body), personalBand) {
				t.Errorf("the age band is not shown: %s", page.body)
			}
			h.noSecret(t, "a record", getRecord(c, h.people.ID, h.person.ID).body)
			h.noSecret(t, "the linked records", c.send(http.MethodPost, url("tables", teams, "records", "query"), api.RecordsQuery{}).body)
			h.noSecret(t, "the flagged table's records", c.send(http.MethodPost, url("tables", h.vault.ID.String(), "records", "query"), api.RecordsQuery{}).body)

			// A personal field cannot be a filter, sort, search or group:
			// no oracle for the value.
			gt := api.Filter{Operator: "gt", FieldID: &h.salary.ID, Value: 1}
			for what, body := range map[string]any{
				"filter":      api.RecordsQuery{Filter: &gt},
				"sort":        api.RecordsQuery{Sorts: []api.Sort{{FieldID: h.salary.ID, Direction: "asc"}}},
				"fields":      api.RecordsQuery{FieldIds: []uuid.UUID{h.salary.ID}},
				"colour rule": api.RecordsQuery{ColorRules: []api.GridColorRule{{Color: "red", Filter: &gt}}},
			} {
				r := c.send(http.MethodPost, url("tables", people, "records", "query"), body)
				if r.status == http.StatusOK && what != "fields" {
					t.Errorf("a %s on a personal field: status 200: %s", what, r.body)
				}
				h.noSecret(t, what, r.body)
			}
			var found api.RecordsPage
			c.ok(http.MethodPost, url("tables", people, "records", "query"), api.RecordsQuery{Search: personalSalary}, &found)
			if len(found.Records) != 0 {
				t.Errorf("searching the records for the personal value finds %d", len(found.Records))
			}
			r := c.send(http.MethodPost, url("tables", people, "records", "groups"), api.RecordGroupsQuery{GroupFields: []uuid.UUID{h.salary.ID}})
			if r.status == http.StatusOK {
				t.Errorf("grouping by a personal field: status 200: %s", r.body)
			}
			r = c.send(http.MethodPost, url("tables", people, "records", "summaries"),
				api.RecordSummariesQuery{Columns: []api.ColumnSummary{{FieldID: h.salary.ID, Operator: "sum"}}})
			if r.status == http.StatusOK {
				t.Errorf("summing a personal field: status 200: %s", r.body)
			}
			r = c.send(http.MethodPost, url("tables", teams, "records", "summaries"),
				api.RecordSummariesQuery{Columns: []api.ColumnSummary{{FieldID: h.payroll.ID, Operator: "sum"}}})
			h.noSecret(t, "the summary of a rollup", r.body)

			// History, search and export.
			h.noSecret(t, "the history", c.send(http.MethodGet, url("tables", people, "records", h.person.ID.String(), "history"), nil).body)
			for _, term := range []string{personalSalary, personalCode, "Salary", "Payroll"} {
				h.noSecret(t, "the base search for "+term, searchBase(c, h.base.ID, term, nil).body)
			}
			for _, format := range []string{"csv", "json"} {
				h.noSecret(t, "a "+format+" export", c.send(http.MethodPost, url("tables", people, "export"), api.ExportRequest{Format: format}).body)
			}
			h.noSecret(t, "an export of the personal field", c.send(http.MethodPost, url("tables", people, "export"),
				api.ExportRequest{Format: "csv", FieldIDs: []uuid.UUID{h.salary.ID}}).body)
			h.noSecret(t, "the view export", c.send(http.MethodPost, url("tables", people, "export"),
				api.ExportRequest{Format: "csv", ViewID: &view.ID}).body)

			// A view filtered and sorted by personal data comes without those
			// parts and says why.
			var views []api.View
			c.ok(http.MethodGet, url("tables", people, "views"), nil, &views)
			noticed := false
			for _, v := range views {
				h.noSecret(t, "the views", toJSON(v))
				noticed = noticed || (v.ID == view.ID && v.PersonalNotice)
			}
			if !noticed {
				t.Errorf("the view that uses personal data carries no notice for %s", role)
			}

			// The base template and the structure belong to those who see everything.
			c.send(http.MethodGet, url("bases", h.base.ID.String(), "template"), nil).refused(http.StatusForbidden, "personal data")
			c.send(http.MethodPost, url("tables", people, "fields"), map[string]any{"name": "Extra", "type": "text"}).
				refused(http.StatusForbidden, "")
			c.send(http.MethodPost, url("tables", teams, "duplicate"), map[string]any{"name": "Copy"}).
				refused(http.StatusForbidden, "")
			// The trash shows no label of a personal record, and no personal field.
			h.noSecret(t, "the trash", c.send(http.MethodGet, url("workspaces", h.ws.ID.String(), "trash"), nil).body)
			for _, item := range listTrash(c, h.ws.ID) {
				if item.Kind == "record" && item.Label == personalCode {
					t.Errorf("the trash shows the label of a personal record")
				}
			}
		})
	}

	// Owners and admins see everything, a template included.
	for _, c := range []*client{h.ada, h.roles[authz.RoleAdmin]} {
		if body := string(getRecord(c, h.people.ID, h.person.ID).body); !strings.Contains(body, personalSalary) ||
			!strings.Contains(body, personalBonus) || !strings.Contains(body, personalCode) {
			t.Errorf("an admin does not see every value: %s", body)
		}
		if f := tableField(t, getTable(c, h.people.ID), "Salary"); f.PersonalAccess != "clear" {
			t.Errorf("an admin's personalAccess = %q", f.PersonalAccess)
		}
	}
	h.roles[authz.RoleAdmin].ok(http.MethodGet, url("bases", h.base.ID.String(), "template"), nil, nil)
}

func TestThePermissionIsPerMemberAndPerBase(t *testing.T) {
	h := newPersonalBase(t)
	editor, viewer := h.roles[authz.RoleEditor], h.roles[authz.RoleViewer]
	editorID, viewerID := userID(h.s, "hr-editor@example.org"), userID(h.s, "hr-viewer@example.org")
	sees := func(c *client) bool {
		return strings.Contains(string(getRecord(c, h.people.ID, h.person.ID).body), personalSalary)
	}
	if sees(editor) || sees(viewer) {
		t.Fatal("a new member sees personal data")
	}

	// The switch is in the members list.
	h.setPermission(true, "hr-editor@example.org", true)
	var members []api.WorkspaceMember
	h.ada.ok(http.MethodGet, url("workspaces", h.ws.ID.String(), "members"), nil, &members)
	for _, m := range members {
		wants := m.Role == "owner" || m.Role == "admin" || m.ID == editorID
		if m.PersonalData != wants {
			t.Errorf("%s (%s): personalData = %v", m.Name, m.Role, m.PersonalData)
		}
	}
	if !sees(editor) || sees(viewer) {
		t.Errorf("giving the permission to the editor: editor %v, viewer %v", sees(editor), sees(viewer))
	}
	if f := tableField(t, getTable(editor, h.people.ID), "Salary"); f.PersonalAccess != "clear" {
		t.Errorf("the editor's personalAccess = %q", f.PersonalAccess)
	}
	// Only owners and admins give it, and not to those who always have it.
	editor.send(http.MethodPut, url("workspaces", h.ws.ID.String(), "members", viewerID.String(), "personal-data"),
		api.PersonalDataRequest{PersonalData: true}).wantStatus(http.StatusForbidden)
	h.ada.send(http.MethodPut, url("workspaces", h.ws.ID.String(), "members", userID(h.s, "hr-admin@example.org").String(), "personal-data"),
		api.PersonalDataRequest{PersonalData: false}).refused(http.StatusUnprocessableEntity, "always")

	// One base may say otherwise: the viewer gets it in this base only.
	override := url("bases", h.base.ID.String(), "members", viewerID.String(), "personal-data")
	yes, no := true, false
	h.ada.ok(http.MethodPut, override, api.BasePersonalDataRequest{PersonalData: &yes}, nil)
	if !sees(viewer) {
		t.Error("the base permission does not give the viewer personal data")
	}
	// ... and takes it from the editor in this base.
	h.ada.ok(http.MethodPut, url("bases", h.base.ID.String(), "members", editorID.String(), "personal-data"),
		api.BasePersonalDataRequest{PersonalData: &no}, nil)
	if sees(editor) {
		t.Error("the base permission does not take personal data from the editor")
	}
	var perms api.BasePermissions
	h.ada.ok(http.MethodGet, url("bases", h.base.ID.String(), "permissions"), nil, &perms)
	for _, m := range perms.Members {
		switch m.UserID {
		case viewerID:
			if !m.PersonalData || m.BasePersonalData == nil || !*m.BasePersonalData {
				t.Errorf("the viewer's base permission: %+v", m)
			}
		case editorID:
			if m.PersonalData || m.BasePersonalData == nil || *m.BasePersonalData {
				t.Errorf("the editor's base permission: %+v", m)
			}
		}
	}
	// The base role next to it stays: removing it keeps the permission.
	h.ada.ok(http.MethodPut, url("bases", h.base.ID.String(), "members", viewerID.String(), "role"), api.BaseRoleRequest{Role: "workspace"}, nil)
	if !sees(viewer) {
		t.Error("removing the base role removed the base permission")
	}
	h.ada.ok(http.MethodPut, override, api.BasePersonalDataRequest{PersonalData: nil}, nil)
	h.ada.ok(http.MethodPut, url("bases", h.base.ID.String(), "members", editorID.String(), "personal-data"),
		api.BasePersonalDataRequest{PersonalData: nil}, nil)
	if sees(viewer) || !sees(editor) {
		t.Errorf("back to the workspace setting: viewer %v, editor %v", sees(viewer), sees(editor))
	}
	if n := h.s.count(`SELECT count(*) FROM deskdb.base_roles WHERE base_id = $1`, h.base.ID); n != 0 {
		t.Errorf("%d base role rows are left over", n)
	}

	// Taking it away hides the data again, and both changes are audited.
	h.setPermission(true, "hr-editor@example.org", false)
	if sees(editor) {
		t.Error("the editor still sees personal data after the permission went")
	}
	for action, want := range map[audit.Action]int{audit.PersonalPermissionGive: 3, audit.PersonalPermissionTake: 3} {
		if n := h.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE workspace_id = $1 AND action = $2`, h.ws.ID, string(action)); n < want {
			t.Errorf("%d %s events, want at least %d", n, action, want)
		}
	}
	// A removed member takes the permission with the membership.
	h.ada.send(http.MethodDelete, url("workspaces", h.ws.ID.String(), "members", viewerID.String()), nil).wantStatus(http.StatusNoContent)
}

func TestFlaggingShowsHowManyMembersLoseTheField(t *testing.T) {
	h := newPersonalBase(t)
	h.setPermission(true, "hr-viewer@example.org", true)
	var impact api.PersonalImpact
	h.roles[authz.RoleEditor].ok(http.MethodGet, url("bases", h.base.ID.String(), "personal-data", "impact"), nil, &impact)
	if impact.MembersWithout != 2 {
		t.Errorf("members without the permission = %d, want 2 (editor and commenter)", impact.MembersWithout)
	}
	h.roles[authz.RoleViewer].send(http.MethodGet, url("bases", h.base.ID.String(), "personal-data", "impact"), nil).
		wantStatus(http.StatusForbidden)

	// The page is for owners and admins.
	h.roles[authz.RoleEditor].send(http.MethodGet, url("bases", h.base.ID.String(), "personal-data"), nil).wantStatus(http.StatusForbidden)
	addField(h.ada, h.people.ID, "Birthday", "date", nil)
	addField(h.ada, h.people.ID, "Product name", "text", nil)
	addField(h.ada, h.people.ID, "Contact e-mail", "email", nil)
	var page api.PersonalDataPage
	h.ada.ok(http.MethodGet, url("bases", h.base.ID.String(), "personal-data"), nil, &page)
	listed, suggested := map[string]string{}, map[string]string{}
	for _, f := range page.Fields {
		listed[f.Name] = f.Source
	}
	for _, f := range page.Suggestions {
		suggested[f.Name] = f.Source
	}
	for name, source := range map[string]string{"Salary": "field", "Bonus": "computed", "Vault": "computed", "Vault code": "computed", "Later": ""} {
		if got, ok := listed[name]; source != "" && (!ok || got != source) {
			t.Errorf("%s listed as %q (%v), want %q", name, got, ok, source)
		}
	}
	if listed["Code"] == "" && listed["Name"] == "" && len(page.Fields) == 0 {
		t.Errorf("the page lists no field")
	}
	if suggested["Birthday"] != "name" || suggested["Contact e-mail"] == "" {
		t.Errorf("suggestions = %v", suggested)
	}
	if _, ok := suggested["Product name"]; ok {
		t.Errorf("a product name is suggested: %v", suggested)
	}
	if _, ok := suggested["Salary"]; ok {
		t.Errorf("a marked field is suggested again")
	}
	// Nothing is marked silently.
	if f := tableField(t, getTable(h.ada, h.people.ID), "Birthday"); f.Personal {
		t.Errorf("a suggested field was marked")
	}
	viewerSees := false
	for _, m := range page.Members {
		if m.UserID == userID(h.s, "hr-viewer@example.org") {
			viewerSees = m.PersonalData && m.Source == "workspace"
		}
	}
	if !viewerSees {
		t.Errorf("the page does not show who may see personal data: %+v", page.Members)
	}
}

func TestATokenSeesPersonalDataOnlyWithTheCapability(t *testing.T) {
	h := newPersonalBase(t)
	bot := func(c *client, caps ...string) *client {
		created := createGrantToken(c, "bot "+strings.Join(caps, "+"), api.TokenGrant{WorkspaceID: h.ws.ID, Capabilities: caps})
		return &client{t: h.s.t, base: h.s.url, http: &http.Client{Transport: bearerTransport{created.Secret}, Timeout: c.http.Timeout}}
	}
	body := func(c *client) string { return string(getRecord(c, h.people.ID, h.person.ID).body) }

	// The owner's token without the capability gets nothing personal.
	plain := bot(h.ada, "read")
	if got := body(plain); strings.Contains(got, personalSalary) || strings.Contains(got, personalCode) {
		t.Errorf("a token without the capability sees personal data: %s", got)
	}
	h.noSecret(t, "the table for a token", plain.send(http.MethodGet, url("tables", h.people.ID.String()), nil).body)
	h.noSecret(t, "the export for a token", plain.send(http.MethodPost, url("tables", h.people.ID.String(), "export"), api.ExportRequest{Format: "csv"}).body)
	plain.send(http.MethodGet, url("bases", h.base.ID.String(), "template"), nil).wantStatus(http.StatusForbidden)
	withIt := bot(h.ada, "read", "personal")
	if got := body(withIt); !strings.Contains(got, personalSalary) {
		t.Errorf("a token with the capability does not see personal data: %s", got)
	}

	// Without the permission the capability is not enough ...
	h.setPermission(true, "hr-editor@example.org", false)
	editor := h.roles[authz.RoleEditor]
	editor.send(http.MethodPost, url("tokens"), api.APITokenCreate{Name: "greedy", ExpiresInDays: 30,
		Grants: []api.TokenGrant{{WorkspaceID: h.ws.ID, Capabilities: []string{"read", "personal"}}}}).
		refused(http.StatusForbidden, "personal data")
	// ... and with it a token still needs the capability.
	h.setPermission(true, "hr-editor@example.org", true)
	if got := body(bot(editor, "read")); strings.Contains(got, personalSalary) {
		t.Errorf("the editor's token without the capability sees personal data: %s", got)
	}
	if got := body(bot(editor, "read", "personal")); !strings.Contains(got, personalSalary) {
		t.Errorf("the editor's token with the capability does not: %s", got)
	}
	// A token that has the capability but whose owner loses the permission
	// sees nothing personal again.
	token := bot(editor, "read", "personal")
	h.setPermission(true, "hr-editor@example.org", false)
	if got := body(token); strings.Contains(got, personalSalary) {
		t.Errorf("a token keeps personal data after its owner lost the permission: %s", got)
	}
	// The page lists the tokens that hold the capability.
	var page api.PersonalDataPage
	h.ada.ok(http.MethodGet, url("bases", h.base.ID.String(), "personal-data"), nil, &page)
	if len(page.Tokens) < 2 {
		t.Errorf("the page lists %d tokens with the capability", len(page.Tokens))
	}
}

func TestPersonalFieldsAreWrittenOnlyByThoseWhoSeeThem(t *testing.T) {
	h := newPersonalBase(t)
	editor := h.roles[authz.RoleEditor]
	people := url("tables", h.people.ID.String(), "records")
	// The owner gives the salary a default: it still applies to records
	// created by people who may not see the field.
	h.ada.ok(http.MethodPatch, url("fields", h.salary.ID.String()), map[string]any{"defaultValue": 1000}, nil)

	// A value one may not read back is not written either: the editor's own
	// record would show it to them (reduced or not), which answers whether a
	// guessed value is anyone's (review AS1).
	create := func(c *client, values map[string]any, query string) response {
		return c.send(http.MethodPost, people+query, api.RecordsCreate{Records: []api.RecordInput{{Values: values}}})
	}
	refusal := create(editor, map[string]any{h.name.ID.String(): "Heidi", h.salary.ID.String(): 555111}, "")
	refusal.refused(http.StatusForbidden, "personal data")
	h.noSecret(t, "the refusal", refusal.body)
	create(editor, map[string]any{h.name.ID.String(): "Ivo", h.salary.ID.String(): 555111}, "?dryRun=true").
		refused(http.StatusForbidden, "personal data")
	if n := h.s.count(`SELECT count(*) FROM deskdb.record_history WHERE table_id = $1 AND changes::text LIKE '%555111%'`, h.people.ID); n != 0 {
		t.Errorf("a refused personal value was recorded %d times", n)
	}

	// Without the field the record is created, and the default applies.
	var created []api.Record
	editor.ok(http.MethodPost, people, api.RecordsCreate{Records: []api.RecordInput{{Values: map[string]any{
		h.name.ID.String(): "Heidi",
	}}}}, &created)
	h.noSecret(t, "the created record", toJSON(created))
	stored := string(getRecord(h.ada, h.people.ID, created[0].ID).body)
	if !strings.Contains(stored, "1000") || !strings.Contains(stored, "2000") {
		t.Errorf("the default of the personal field (and the bonus over it) is missing: %s", stored)
	}
	h.noSecret(t, "the record as the editor reads it", getRecord(editor, h.people.ID, created[0].ID).body)

	// Changing or clearing it needs the permission too, and a computed field
	// cannot be set at all.
	patch := func(values map[string]any) response {
		return editor.send(http.MethodPatch, people, api.RecordsUpdate{Records: []api.RecordPatch{{ID: created[0].ID, Values: values}}})
	}
	patch(map[string]any{h.salary.ID.String(): 1}).refused(http.StatusForbidden, "personal data")
	patch(map[string]any{h.salary.ID.String(): nil}).refused(http.StatusForbidden, "personal data")
	patch(map[string]any{h.name.ID.String(): "Heidi K."}).wantStatus(http.StatusOK)
	if !strings.Contains(string(getRecord(h.ada, h.people.ID, created[0].ID).body), "1000") {
		t.Error("an editor without the permission changed a personal value")
	}
	create(editor, map[string]any{h.bonus.ID.String(): 1}, "").wantStatus(http.StatusForbidden)

	// A token whose owner sees personal data but which lacks the capability
	// is told what the token needs.
	h.setPermission(true, "hr-editor@example.org", true)
	weak := createGrantToken(editor, "no personal", api.TokenGrant{WorkspaceID: h.ws.ID, Capabilities: []string{"read", "records"}})
	bot := &client{t: h.s.t, base: h.s.url, http: &http.Client{Transport: bearerTransport{weak.Secret}, Timeout: editor.http.Timeout}}
	create(bot, map[string]any{h.name.ID.String(): "Bot", h.salary.ID.String(): 1}, "").refused(http.StatusForbidden, "capability")

	// With the permission it can be set and changed.
	patch(map[string]any{h.salary.ID.String(): 777}).wantStatus(http.StatusOK)
	create(editor, map[string]any{h.name.ID.String(): "Jo", h.salary.ID.String(): 555111}, "").wantStatus(http.StatusCreated)

	// A published form may collect it, and a published view never shows it.
	h.setPermission(true, "hr-editor@example.org", false)
	var form api.View
	h.ada.ok(http.MethodPost, url("tables", h.people.ID.String(), "views"), map[string]any{"name": "Apply", "kind": "form"}, &form)
	var link struct {
		Path string `json:"path"`
	}
	h.ada.ok(http.MethodPost, urlPathView(form.ID.String())+"/form-link", map[string]any{}, &link)
	anonymous := h.s.browser()
	public := url("forms", strings.TrimPrefix(link.Path, "/forms/"))
	schema := anonymous.send(http.MethodGet, public, nil)
	schema.wantStatus(http.StatusOK)
	if !strings.Contains(string(schema.body), h.salary.ID.String()) {
		t.Errorf("the form does not ask for the personal field: %s", schema.body)
	}
	if strings.Contains(string(schema.body), personalSalary) || strings.Contains(string(schema.body), h.bonus.ID.String()) {
		t.Errorf("the form shows personal data: %s", schema.body)
	}
	anonymous.send(http.MethodPost, public+"/responses", map[string]any{"values": map[string]any{
		h.name.ID.String(): "Applicant", h.salary.ID.String(): 424242,
	}}).wantStatus(http.StatusNoContent)
	if n := h.s.count(`SELECT count(*) FROM deskdb.record_history WHERE table_id = $1 AND changes::text LIKE '%424242%'`, h.people.ID); n != 1 {
		t.Errorf("the form's personal value was recorded %d times, want 1", n)
	}
	var pageLink struct {
		Path string `json:"path"`
	}
	h.ada.ok(http.MethodPost, urlPathView(createView(h.ada, h.people.ID, "Shared").ID.String())+"/link", map[string]any{}, &pageLink)
	shared := anonymous.send(http.MethodGet, pageLink.Path, nil)
	shared.wantStatus(http.StatusOK)
	h.noSecret(t, "the view link", shared.body)
	if !strings.Contains(string(shared.body), "Grace") {
		t.Errorf("the view link shows nothing: %s", shared.body)
	}
}

func TestPersonalLabelsStayOutOfTitlesAndTheTrash(t *testing.T) {
	h := newPersonalBase(t)
	// People's primary field is the name; mark it as personal.
	h.ada.ok(http.MethodPatch, url("fields", h.name.ID.String()), map[string]any{"personalData": true}, nil)
	h.setPermission(true, "hr-commenter@example.org", false)
	commenter := h.roles[authz.RoleCommenter]

	// A comment that mentions someone who may not see the name is announced
	// without it.
	editorID := userID(h.s, "hr-editor@example.org")
	h.ada.ok(http.MethodPost, url("tables", h.people.ID.String(), "records", h.person.ID.String(), "comments"),
		api.CommentInput{Body: "<p>" + mention(editorID, "Editor") + " please look</p>"}, nil)
	page := inbox(h.roles[authz.RoleEditor], "")
	if len(page.Items) != 1 {
		t.Fatalf("the editor has %d notifications", len(page.Items))
	}
	if strings.Contains(page.Items[0].Title, "Grace") || page.Items[0].Title != "People" {
		t.Errorf("the notification calls the record %q", page.Items[0].Title)
	}
	h.setPermission(true, "hr-editor@example.org", true)
	h.ada.ok(http.MethodPost, url("tables", h.people.ID.String(), "records", h.person.ID.String(), "comments"),
		api.CommentInput{Body: "<p>" + mention(editorID, "Editor") + " again</p>"}, nil)
	if got := inbox(h.roles[authz.RoleEditor], "").Items; len(got) != 2 || got[0].Title != "Grace" {
		t.Errorf("a member who may see the name is told it: %+v", got)
	}

	// A comment by the commenter, who sees no name: the title falls back to the table.
	commenter.ok(http.MethodPost, url("tables", h.people.ID.String(), "records", h.person.ID.String(), "comments"),
		api.CommentInput{Body: "<p>" + mention(editorID, "Editor") + " third</p>"}, nil)
	if got := inbox(h.roles[authz.RoleEditor], "").Items; len(got) != 3 || got[0].Title != "People" {
		t.Errorf("a title made by a member who sees no name: %+v", got)
	}

	// The trash shows the name of a deleted record only to those who may see it.
	deleteRecords(h.ada, h.people.ID, h.person.ID)
	h.setPermission(true, "hr-editor@example.org", false)
	for _, item := range listTrash(h.roles[authz.RoleEditor], h.ws.ID) {
		if item.Kind == "record" && strings.Contains(item.Label, "Grace") {
			t.Errorf("the trash shows the name of a personal record: %+v", item)
		}
	}
	found := false
	for _, item := range listTrash(h.ada, h.ws.ID) {
		found = found || (item.Kind == "record" && strings.Contains(item.Label, "Grace"))
	}
	if !found {
		t.Errorf("the owner does not see the label in the trash")
	}
	// Restoring a record shows no name to those who may not see it either.
	item := trashItem(h.ada, h.ws.ID, "record", h.person.ID)
	r := restore(h.roles[authz.RoleEditor], item)
	r.wantStatus(http.StatusOK)
	if strings.Contains(string(r.body), "Grace") {
		t.Errorf("restoring shows the name: %s", r.body)
	}
}

func TestTrashedPersonalFieldsAreNotListedToThoseWhoCannotSeeThem(t *testing.T) {
	h := newPersonalBase(t)
	extra := addField(h.ada, h.people.ID, "Passport", "text", nil)
	h.ada.ok(http.MethodPatch, url("fields", extra.ID.String()), map[string]any{"personalData": true}, nil)
	h.ada.send(http.MethodDelete, url("fields", extra.ID.String()), nil).wantStatus(http.StatusNoContent)
	for _, item := range listTrash(h.roles[authz.RoleEditor], h.ws.ID) {
		if item.Kind == "field" && strings.Contains(item.Label, "Passport") {
			t.Errorf("the trash lists a personal field: %+v", item)
		}
	}
	if len(listTrash(h.ada, h.ws.ID)) == 0 {
		t.Error("the owner's trash is empty")
	}
	// An editor cannot bring structure back into a base that holds personal data.
	item := trashItem(h.ada, h.ws.ID, "field", extra.ID)
	restore(h.roles[authz.RoleEditor], item).wantStatus(http.StatusForbidden)
	restore(h.ada, item).wantStatus(http.StatusOK)
	if f := tableField(t, getTable(h.ada, h.people.ID), "Passport"); !f.PersonalData {
		t.Errorf("a restored field lost its mark: %+v", f)
	}
}

func TestCopiesAndTemplatesKeepTheMark(t *testing.T) {
	h := newPersonalBase(t)
	// Duplicating a table keeps the flags of the table and its fields.
	var dup api.Table
	h.ada.ok(http.MethodPost, url("tables", h.vault.ID.String(), "duplicate"), map[string]any{"name": "Vault 2"}, &dup)
	if !dup.PersonalData {
		t.Errorf("the copy of a flagged table is not flagged")
	}
	peopleCopy := api.Table{}
	h.ada.ok(http.MethodPost, url("tables", h.people.ID.String(), "duplicate"), map[string]any{"name": "People 2"}, &peopleCopy)
	if f := tableField(t, peopleCopy, "Salary"); !f.PersonalData || !f.Personal {
		t.Errorf("the copy of the salary lost its mark: %+v", f)
	}
	if f := tableField(t, peopleCopy, "Band"); !f.NotPersonal || f.Personal {
		t.Errorf("the copy of the band lost its exception: %+v", f)
	}
	// Duplicating a field keeps it too.
	var fieldCopy api.Field
	h.ada.ok(http.MethodPost, url("fields", h.salary.ID.String(), "duplicate"), map[string]any{"name": "Salary 2"}, &fieldCopy)
	if !fieldCopy.PersonalData {
		t.Errorf("the copy of a personal field is not personal")
	}
	// A template carries the marks and imports them.
	var doc api.Template
	h.ada.ok(http.MethodGet, url("bases", h.base.ID.String(), "template"), nil, &doc)
	var imported api.Base
	h.ada.ok(http.MethodPost, url("workspaces", h.ws.ID.String(), "bases", "import"),
		api.ImportBaseRequest{Template: doc, Name: "HR copy"}, &imported)
	for _, summary := range listTables(h.ada, imported.ID) {
		table := getTable(h.ada, summary.ID)
		switch table.Name {
		case "Vault":
			if !table.PersonalData {
				t.Errorf("the imported vault is not flagged")
			}
		case "People":
			if f := tableField(t, table, "Salary"); !f.PersonalData {
				t.Errorf("the imported salary is not flagged: %+v", f)
			}
			if f := tableField(t, table, "Band"); !f.NotPersonal {
				t.Errorf("the imported band lost its exception: %+v", f)
			}
		}
	}
}

func TestPersonalExportsAreAudited(t *testing.T) {
	h := newPersonalBase(t)
	count := func() int {
		return h.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE workspace_id = $1 AND action = $2`, h.ws.ID, string(audit.PersonalExport))
	}
	h.ada.ok(http.MethodPost, url("tables", h.people.ID.String(), "export"), api.ExportRequest{Format: "csv"}, nil)
	if n := count(); n != 1 {
		t.Errorf("%d personal export events after an export, want 1", n)
	}
	h.ada.ok(http.MethodGet, url("bases", h.base.ID.String(), "template"), nil, nil)
	if n := count(); n != 2 {
		t.Errorf("%d personal export events after a template, want 2", n)
	}
	// An export without personal fields is no such event.
	h.ada.ok(http.MethodPost, url("tables", h.people.ID.String(), "export"),
		api.ExportRequest{Format: "csv", FieldIDs: []uuid.UUID{h.note.ID}}, nil)
	if n := count(); n != 2 {
		t.Errorf("%d personal export events after an export without personal fields, want 2", n)
	}
	// No audit entry holds a value.
	rows, err := h.s.pool.Query(context.Background(), `SELECT details::text FROM deskdb.audit_events WHERE workspace_id = $1`, h.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var details string
		if err := rows.Scan(&details); err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{personalSalary, personalBonus, personalCode} {
			if strings.Contains(details, secret) {
				t.Errorf("an audit entry holds %q: %s", secret, details)
			}
		}
	}
}

func TestWebhooksAndAutomationsCarryPersonalDataOnlyOnRequest(t *testing.T) {
	h := newPersonalBase(t)
	rc := newReceiver(t)
	hook := createWebhook(h.ada, h.base.ID, api.WebhookCreate{
		Name: "Sync", URL: rc.srv.URL, Events: []string{webhooks.EventRecordCreated}, TableID: &h.people.ID,
	})
	if hook.Webhook.IncludePersonalData {
		t.Fatal("a new webhook includes personal data")
	}
	add := func(name string, salary int) {
		addRecordsWith(h.ada, h.people.ID, []api.RecordInput{{Values: map[string]any{h.name.ID.String(): name, h.salary.ID.String(): salary}}})
	}
	add("Ada", 111222)
	waitFor(t, h.s, 0, "the first delivery", func() bool { return len(rc.all()) >= 1 })
	for _, g := range rc.all() {
		if body := string(g.body); strings.Contains(body, "111222") || strings.Contains(body, h.salary.ID.String()) {
			t.Fatalf("a webhook carries personal data without being asked to: %s", body)
		}
	}
	// Asking for it needs the permission: an admin whose token has no
	// capability does not have it.
	weak := createGrantToken(h.ada, "weak", api.TokenGrant{WorkspaceID: h.ws.ID, Capabilities: []string{"read", "manage"}})
	weakClient := &client{t: h.s.t, base: h.s.url, http: &http.Client{Transport: bearerTransport{weak.Secret}, Timeout: h.ada.http.Timeout}}
	yes := true
	weakClient.send(http.MethodPatch, url("webhooks", hook.Webhook.ID.String()), api.WebhookUpdate{IncludePersonalData: &yes}).
		refused(http.StatusForbidden, "personal data")
	template := `{"salary": "{{fields.` + h.salary.ID.String() + `}}"}`
	weakClient.send(http.MethodPatch, url("webhooks", hook.Webhook.ID.String()), api.WebhookUpdate{PayloadTemplate: &template}).
		refused(http.StatusForbidden, "personal data")
	h.ada.ok(http.MethodPatch, url("webhooks", hook.Webhook.ID.String()), api.WebhookUpdate{IncludePersonalData: &yes}, nil)
	add("Bea", 333444)
	waitFor(t, h.s, 0, "the second delivery", func() bool { return len(rc.all()) >= 2 })
	last := rc.all()[len(rc.all())-1]
	if !strings.Contains(string(last.body), "333444") {
		t.Errorf("a webhook that includes personal data does not carry it: %s", last.body)
	}

	// Automations: the same rule, and a run keeps no personal value unless asked.
	adaID := userID(h.s, adminEmail)
	salaryRef := "trigger.record.values." + h.salary.ID.String()
	notify := func(body string) []api.AutomationAction {
		return []api.AutomationAction{{
			Type: "user.notify", To: []api.AutomationValue{fixed(adaID.String())},
			Subject: &api.AutomationValue{Template: "New"}, Body: &api.AutomationValue{Template: body},
		}}
	}
	trigger := api.AutomationTrigger{Type: "record.created", TableID: &h.people.ID}
	plain := createAutomation(h.ada, h.base.ID, api.AutomationInput{Name: "Plain", Enabled: true, Trigger: trigger, Actions: notify("Welcome")})
	reading := api.AutomationInput{Name: "Pay slip", Enabled: true, Trigger: trigger, Actions: notify("Pay {{" + salaryRef + "}}")}
	// An automation that reads personal data must say so ...
	h.ada.send(http.MethodPost, url("bases", h.base.ID.String(), "automations"), reading).
		refused(http.StatusUnprocessableEntity, "include personal data")
	reading.IncludePersonalData = true
	// ... and the person who sets it up needs the permission.
	h.setPermission(true, "hr-editor@example.org", false)
	h.roles[authz.RoleEditor].send(http.MethodPost, url("bases", h.base.ID.String(), "automations"), reading).
		refused(http.StatusForbidden, "personal data")
	slip := createAutomation(h.ada, h.base.ID, reading)
	if !slip.IncludePersonalData {
		t.Error("the automation lost its setting")
	}
	add("Cleo", 555666)
	runsOf := func(a api.Automation) string { return string(toJSON(waitRuns(h.ada, a.ID, 1))) }
	if got := runsOf(plain); strings.Contains(got, "555666") || strings.Contains(got, h.salary.ID.String()) {
		t.Errorf("an automation without the setting keeps personal data in its runs: %s", got)
	}
	if got := runsOf(slip); !strings.Contains(got, "555666") {
		t.Errorf("an automation with the setting does not carry personal data: %s", got)
	}
	// Members without the permission read no personal value in the history.
	h.ada.ok(http.MethodPatch, url("workspaces", h.ws.ID.String(), "members", userID(h.s, "hr-editor@example.org").String()), map[string]string{"role": "editor"}, nil)
	for _, c := range []*client{h.roles[authz.RoleEditor]} {
		for _, a := range []api.Automation{plain, slip} {
			r := c.send(http.MethodGet, url("automations", a.ID.String(), "runs"), nil)
			if strings.Contains(string(r.body), "555666") {
				t.Errorf("a member without the permission reads personal data in the runs: %s", r.body)
			}
		}
		if r := c.send(http.MethodGet, url("automations", slip.ID.String()), nil); r.status == http.StatusOK {
			t.Errorf("a member without the permission sees an automation that reads personal data")
		}
	}
}

func TestRealtimeAndSearchHonourPersonalData(t *testing.T) {
	h := newPersonalBase(t)
	// An editor subscribed to the table gets no personal field, and gets the
	// field when the permission arrives.
	editor := h.roles[authz.RoleEditor]
	conn := openLive(t, h.s, ticket(t, editor).Ticket)
	conn.expect(api.MsgReady)
	conn.send(api.RealtimeRequest{Type: api.MsgSubscribe, Resource: api.ResourceTable, ID: h.people.ID.String()})
	sub := conn.expect(api.MsgSubscribed)
	for _, f := range sub.Fields {
		for _, p := range h.personalFieldIDs() {
			if f == p.ID.String() {
				t.Errorf("the subscription delivers the personal field %s", p.Name)
			}
		}
	}
	addRecordsWith(h.ada, h.people.ID, []api.RecordInput{{Values: map[string]any{h.name.ID.String(): "Dana", h.salary.ID.String(): 808080}}})
	event := conn.expect(api.MsgEvent)
	if strings.Contains(string(toJSON(event)), "808080") {
		t.Errorf("a realtime message carries personal data: %s", toJSON(event))
	}

	// Searching the base for a personal value finds nothing; for the owner it does.
	if body := searchBase(editor, h.base.ID, "808080", neturl.Values{}).body; strings.Contains(string(body), "Dana") {
		t.Errorf("the search finds a record by a personal value: %s", body)
	}
	if body := searchBase(h.ada, h.base.ID, "808080", neturl.Values{}).body; !strings.Contains(string(body), "Dana") {
		t.Errorf("the owner's search does not find the record: %s", body)
	}
}

// A base that holds personal data refuses every structural change to someone
// who does not see all of it, and the refusal says what is missing: for a
// token whose owner sees personal data the capability, for a member the
// permission (review AS6).
func TestStructureRefusalsNameWhatIsMissing(t *testing.T) {
	h := newPersonalBase(t)
	editor := h.roles[authz.RoleEditor]
	created := createGrantToken(h.ada, "schema only", api.TokenGrant{WorkspaceID: h.ws.ID, Capabilities: []string{"read", "records", "schema"}})
	token := &client{t: t, base: h.s.url, http: &http.Client{Transport: bearerTransport{created.Secret}, Timeout: h.ada.http.Timeout}}
	view := createView(h.ada, h.people.ID, "Everyone")
	changes := map[string]func(c *client) response{
		"rename a field": func(c *client) response {
			return c.send(http.MethodPatch, url("fields", h.note.ID.String()), map[string]any{"name": "Remark"})
		},
		"rename a table": func(c *client) response {
			return c.send(http.MethodPatch, url("tables", h.teams.ID.String()), map[string]any{"name": "Groups"})
		},
		"add a field": func(c *client) response {
			return c.send(http.MethodPost, url("tables", h.people.ID.String(), "fields"), map[string]any{"name": "Extra", "type": "text"})
		},
		"create a table": func(c *client) response {
			return c.send(http.MethodPost, url("bases", h.base.ID.String(), "tables"), map[string]any{"name": "More"})
		},
		"change a shared view": func(c *client) response {
			return c.send(http.MethodPatch, urlPathView(view.ID.String()), map[string]any{"name": "All"})
		},
		"share a view": func(c *client) response {
			return c.send(http.MethodPost, urlPathView(view.ID.String())+"/link", map[string]any{})
		},
		"create a page": func(c *client) response {
			return c.send(http.MethodPost, url("bases", h.base.ID.String(), "pages"), map[string]any{"name": "Overview"})
		},
	}
	// So the app offers none of it.
	for who, c := range map[string]*client{"a token without personal": token, "an editor without the permission": editor} {
		var base api.Base
		c.ok(http.MethodGet, url("bases", h.base.ID.String()), nil, &base)
		for _, capability := range base.Capabilities {
			if authz.Structural(authz.Action(capability)) {
				t.Errorf("%s is told it may %s", who, capability)
			}
		}
	}
	for what, change := range changes {
		r := change(token)
		if r.status != http.StatusForbidden || !strings.Contains(string(r.body), "capability") {
			t.Errorf("%s with a token without personal: %d %s", what, r.status, r.body)
		}
		r = change(editor)
		if r.status != http.StatusForbidden || !strings.Contains(string(r.body), "permission to see personal data") {
			t.Errorf("%s as an editor without the permission: %d %s", what, r.status, r.body)
		}
	}
	// The owner's own session may.
	h.ada.ok(http.MethodPatch, url("fields", h.note.ID.String()), map[string]any{"name": "Remark"}, nil)
}

// A notification's title and excerpt are judged when they are read, not only
// when the notification is made: a permission taken away, or a field marked
// as personal data later, also reaches entries already in the inbox and the
// next digest (review AS3).
func TestNotificationTextsFollowThePermissionWhenRead(t *testing.T) {
	h := newPersonalBase(t)
	editor := h.roles[authz.RoleEditor]
	editorID := userID(h.s, "hr-editor@example.org")
	h.setPermission(true, "hr-editor@example.org", true)
	h.s.app.Notifications.SetDigestDelay(8 * time.Second)

	// A mention titled with the record's name, and an automation's notice
	// that quotes a note.
	h.ada.ok(http.MethodPost, url("tables", h.people.ID.String(), "records", h.person.ID.String(), "comments"),
		api.CommentInput{Body: "<p>" + mention(editorID, "Editor") + " please look</p>"}, nil)
	noteRef := "trigger.record.values." + h.note.ID.String()
	createAutomation(h.ada, h.base.ID, api.AutomationInput{
		Name: "Welcome", Enabled: true,
		Trigger: api.AutomationTrigger{Type: "record.created", TableID: &h.people.ID},
		Actions: []api.AutomationAction{{
			Type: "user.notify", To: []api.AutomationValue{fixed(editorID.String())},
			Subject: &api.AutomationValue{Template: "About {{" + noteRef + "}}"},
			Body:    &api.AutomationValue{Template: "Note: {{" + noteRef + "}}"},
		}},
	})
	addRecordsWith(h.ada, h.people.ID, []api.RecordInput{{Values: map[string]any{
		h.name.ID.String(): "Hanna", h.note.ID.String(): "kept quiet",
	}}})
	waitFor(t, h.s, 0, "both notifications", func() bool { return len(inbox(editor, "").Items) == 2 })
	if body := string(toJSON(inbox(editor, ""))); !strings.Contains(body, "Grace") || !strings.Contains(body, "About kept quiet") {
		t.Fatalf("the editor, who may see them, is not told the name and the note: %s", body)
	}

	// The name and the note become personal data; the editor still sees them.
	for _, f := range []api.Field{h.name, h.note} {
		h.ada.ok(http.MethodPatch, url("fields", f.ID.String()), map[string]any{"personalData": true}, nil)
	}
	if body := string(toJSON(inbox(editor, ""))); !strings.Contains(body, "Grace") || !strings.Contains(body, "kept quiet") {
		t.Fatalf("the editor with the permission lost the texts: %s", body)
	}
	// The permission is taken away: the stored texts are no longer shown.
	h.setPermission(true, "hr-editor@example.org", false)
	page := inbox(editor, "")
	if body := string(toJSON(page)); strings.Contains(body, "Grace") || strings.Contains(body, "kept quiet") {
		t.Errorf("the inbox still shows personal texts: %s", body)
	}
	for _, item := range page.Items {
		if item.Title != "People" {
			t.Errorf("%s: title %q, want the table's name", item.Kind, item.Title)
		}
		switch item.Kind {
		case "mention":
			if !strings.Contains(item.Excerpt, "please look") {
				t.Errorf("the comment's own text was dropped: %+v", item)
			}
		case "automationNotify":
			if item.Excerpt != "" {
				t.Errorf("the automation's excerpt quotes a hidden field: %q", item.Excerpt)
			}
		}
	}
	// The digest, sent after the permission went, leaves them out too.
	mails := waitForMail(t, h.s, 1)
	for _, m := range mails {
		if strings.Contains(m.Text+m.HTML, "Grace") || strings.Contains(m.Text+m.HTML, "kept quiet") {
			t.Errorf("the digest shows personal texts:\n%s", m.Text)
		}
		if !strings.Contains(m.Text, "People") {
			t.Errorf("the digest does not name the table:\n%s", m.Text)
		}
	}
}
