package integration

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/secrets/secretstest"
)

// Reduced forms of personal data (M6-A20, docs/PERMISSIONS.md "Reduced
// forms"). A personal field may give people without the permission a mask or a
// pseudonym instead of nothing. These tests ask for the field through the
// paths of A19's matrix as people without the permission and look for the
// raw value, then check what a reduced form allows and refuses.

func init() {
	auditedElsewhere[audit.PersonalHandlingSet] = "TestReducedFormsOnEveryReadPath"
}

var codePattern = regexp.MustCompile(`^P-[0-9A-F]{10}$`)

type reducedBase struct {
	s       *server
	ada     *client
	ws      api.WorkspaceInfo
	base    api.Base
	people  api.Table
	name    api.Field
	email   api.Field // pseudonym
	backup  api.Field // pseudonym, same values as email
	phone   api.Field // masked
	salary  api.Field // hidden
	city    api.Field // pseudonym: few distinct values
	note    api.Field
	records []api.Record
	roles   map[authz.Role]*client
}

// Raw values that must never reach a requester without the permission.
var reducedSecrets = []string{"ada@example.org", "bob@example.org", "+49 30 1234567", "+49 30 7654321", "654321", "Springfield"}

func newReducedBase(t *testing.T) *reducedBase {
	s := startConfigured(t, nil)
	ada, ws := s.admin()
	h := &reducedBase{s: s, ada: ada, ws: ws}
	h.base = createBase(ada, ws.ID, "CRM")
	h.people = createTable(ada, h.base.ID, "People")
	h.name = primary(ada, h.people)
	h.email = addField(ada, h.people.ID, "E-mail", "email", nil)
	h.backup = addField(ada, h.people.ID, "Backup e-mail", "email", nil)
	h.phone = addField(ada, h.people.ID, "Phone", "phone", nil)
	h.salary = addField(ada, h.people.ID, "Salary", "number", map[string]any{"format": "integer"})
	h.city = addField(ada, h.people.ID, "City", "text", nil)
	h.note = addField(ada, h.people.ID, "Note", "text", nil)

	row := func(name, email, phone string, salary int, note string) api.RecordInput {
		return api.RecordInput{Values: map[string]any{
			h.name.ID.String(): name, h.email.ID.String(): email, h.backup.ID.String(): email,
			h.phone.ID.String(): phone, h.salary.ID.String(): salary, h.city.ID.String(): "Springfield", h.note.ID.String(): note,
		}}
	}
	inputs := []api.RecordInput{
		row("Ada", "ada@example.org", "+49 30 1234567", 654321, "first"),
		row("Ada again", "ada@example.org", "+49 30 1234567", 654321, "second"),
		row("Bob", "bob@example.org", "+49 30 7654321", 654321, "third"),
	}
	// A record without an e-mail address: empty stays empty in every form.
	inputs = append(inputs, api.RecordInput{Values: map[string]any{h.name.ID.String(): "Nobody", h.note.ID.String(): "none"}})
	h.records = addRecordsWith(ada, h.people.ID, inputs)

	for _, f := range []api.Field{h.email, h.backup, h.phone, h.salary, h.city} {
		ada.ok(http.MethodPatch, url("fields", f.ID.String()), map[string]any{"personalData": true}, nil)
	}
	for _, f := range []api.Field{h.email, h.backup, h.city} {
		ada.ok(http.MethodPatch, url("fields", f.ID.String()), map[string]any{"personalHandling": "pseudonym"}, nil)
	}
	ada.ok(http.MethodPatch, url("fields", h.phone.ID.String()), map[string]any{"personalHandling": "masked"}, nil)

	h.roles = map[authz.Role]*client{}
	for _, role := range authz.RestrictedRoles {
		h.roles[role] = s.member(ws.ID, "crm-"+string(role)+"@example.org", strings.ToUpper(string(role[:1]))+string(role[1:]), role)
	}
	return h
}

func (h *reducedBase) noRaw(t *testing.T, what string, body []byte) {
	t.Helper()
	for _, secret := range reducedSecrets {
		if strings.Contains(string(body), secret) {
			t.Errorf("%s leaks %q: %s", what, secret, body)
		}
	}
	if strings.Contains(string(body), h.salary.ID.String()) || strings.Contains(string(body), "Salary") {
		t.Errorf("%s names the hidden field: %s", what, body)
	}
}

// code is what the instance key makes of a value in a field of this base.
func (h *reducedBase) code(t *testing.T, f api.Field, value string) string {
	t.Helper()
	key, err := secretstest.Keyring(t, 7).PseudonymKey(h.base.ID.String(), f.ID.String())
	if err != nil {
		t.Fatal(err)
	}
	return key.Code(value)
}

func (h *reducedBase) values(c *client, q api.RecordsQuery) []api.Record {
	h.s.t.Helper()
	return query(c, h.people.ID, q).Records
}

func TestReducedFormsOnEveryReadPath(t *testing.T) {
	h := newReducedBase(t)
	people := h.people.ID.String()
	adaCode, bobCode := h.code(t, h.email, "ada@example.org"), h.code(t, h.email, "bob@example.org")
	if !codePattern.MatchString(adaCode) {
		t.Fatalf("a code looks like %q", adaCode)
	}
	view := createView(h.ada, h.people.ID, "By e-mail")
	h.ada.ok(http.MethodPatch, urlPathView(view.ID.String()), map[string]any{"config": map[string]any{
		"filter": api.Filter{Operator: "eq", FieldID: &h.email.ID, Value: "ada@example.org"},
	}}, nil)

	for role, c := range map[authz.Role]*client{authz.RoleEditor: h.roles[authz.RoleEditor], authz.RoleViewer: h.roles[authz.RoleViewer]} {
		t.Run(string(role), func(t *testing.T) {
			// The field list tells what each field is for this requester.
			table := getTable(c, h.people.ID)
			h.noRaw(t, "the table", toJSON(table))
			want := map[string]string{"E-mail": "pseudonym", "Backup e-mail": "pseudonym", "Phone": "masked", "City": "pseudonym"}
			for name, access := range want {
				if f := tableField(t, table, name); f.PersonalAccess != access || !f.Personal || f.ReadOnly != true {
					t.Errorf("%s: personalAccess %q, personal %v, readOnly %v; want %q, true, true", name, f.PersonalAccess, f.Personal, f.ReadOnly, access)
				}
			}
			for _, f := range table.Fields {
				if f.ID == h.salary.ID {
					t.Errorf("the hidden field is listed")
				}
			}
			if table.HiddenPersonalFields != 1 {
				t.Errorf("hidden personal fields = %d, want 1 (the salary)", table.HiddenPersonalFields)
			}

			// Records: a page and one record show codes and a mask, no value.
			page := c.send(http.MethodPost, url("tables", people, "records", "query"), api.RecordsQuery{})
			h.noRaw(t, "a page", page.body)
			got := h.values(c, api.RecordsQuery{})
			byName := map[string]api.Record{}
			for _, r := range got {
				byName[r.Values[h.name.ID.String()].(string)] = r
			}
			ada, again, bob, nobody := byName["Ada"], byName["Ada again"], byName["Bob"], byName["Nobody"]
			if v := ada.Values[h.email.ID.String()]; v != adaCode {
				t.Errorf("the e-mail of Ada = %v, want %s", v, adaCode)
			}
			if again.Values[h.email.ID.String()] != adaCode || bob.Values[h.email.ID.String()] != bobCode {
				t.Errorf("a stable code per value: %v %v", again.Values[h.email.ID.String()], bob.Values[h.email.ID.String()])
			}
			if ada.Values[h.backup.ID.String()] == adaCode || ada.Values[h.backup.ID.String()] != h.code(t, h.backup, "ada@example.org") {
				t.Errorf("the same value must have another code in another field: %v", ada.Values[h.backup.ID.String()])
			}
			mask, ok := ada.Values[h.phone.ID.String()].(map[string]any)
			if !ok || mask["masked"] != true || len(mask) != 1 {
				t.Errorf("a masked value = %v", ada.Values[h.phone.ID.String()])
			}
			if _, has := nobody.Values[h.email.ID.String()]; has {
				t.Errorf("an empty value is empty in every form: %v", nobody.Values)
			}
			if _, has := nobody.Values[h.phone.ID.String()]; has {
				t.Errorf("an empty masked value is empty: %v", nobody.Values)
			}
			h.noRaw(t, "a record", getRecord(c, h.people.ID, ada.ID).body)
			var one api.Record
			c.ok(http.MethodGet, url("tables", people, "records", ada.ID.String()), nil, &one)
			if one.Values[h.email.ID.String()] != adaCode {
				t.Errorf("one record: %v", one.Values)
			}

			// Searching finds nothing in a reduced field; naming it is refused.
			found := h.values(c, api.RecordsQuery{Search: "ada@example.org"})
			if len(found) != 0 {
				t.Errorf("searching for the raw e-mail finds %d records", len(found))
			}
			if found := h.values(c, api.RecordsQuery{Search: "1234567"}); len(found) != 0 {
				t.Errorf("searching for the raw phone finds %d records", len(found))
			}
			c.send(http.MethodPost, url("tables", people, "records", "query"),
				api.RecordsQuery{Search: "ada", SearchFieldIds: []uuid.UUID{h.email.ID}}).refused(http.StatusUnprocessableEntity, "cannot be searched")
			h.noRaw(t, "the base search", searchBase(c, h.base.ID, "ada@example.org", nil).body)
			h.noRaw(t, "the base search for the phone", searchBase(c, h.base.ID, "1234567", nil).body)

			// Sorting by a code is refused.
			c.send(http.MethodPost, url("tables", people, "records", "query"),
				api.RecordsQuery{Sorts: []api.Sort{{FieldID: h.email.ID}}}).refused(http.StatusUnprocessableEntity, "cannot be sorted")

			// Filters: equals a code, and empty tests. Nothing else.
			eq := func(f api.Filter) int { return len(h.values(c, api.RecordsQuery{Filter: &f})) }
			if n := eq(api.Filter{Operator: "eq", FieldID: &h.email.ID, Value: adaCode}); n != 2 {
				t.Errorf("equals Ada's code finds %d records, want 2", n)
			}
			if n := eq(api.Filter{Operator: "neq", FieldID: &h.email.ID, Value: adaCode}); n != 2 {
				t.Errorf("not Ada's code finds %d records, want 2 (Bob and the empty one)", n)
			}
			if n := eq(api.Filter{Operator: "isEmpty", FieldID: &h.email.ID}); n != 1 {
				t.Errorf("an empty e-mail finds %d, want 1", n)
			}
			if n := eq(api.Filter{Operator: "isNotEmpty", FieldID: &h.phone.ID}); n != 3 {
				t.Errorf("a phone that is not empty finds %d, want 3", n)
			}
			if n := eq(api.Filter{Operator: "isEmpty", FieldID: &h.phone.ID}); n != 1 {
				t.Errorf("an empty phone finds %d, want 1", n)
			}
			// A value the code was made from matches nothing; it is not a code.
			for what, f := range map[string]api.Filter{
				"the raw value":       {Operator: "eq", FieldID: &h.email.ID, Value: "ada@example.org"},
				"contains":            {Operator: "contains", FieldID: &h.email.ID, Value: "ada"},
				"masked equals":       {Operator: "eq", FieldID: &h.phone.ID, Value: "+49 30 1234567"},
				"masked contains":     {Operator: "contains", FieldID: &h.phone.ID, Value: "1234"},
				"the hidden salary":   {Operator: "gt", FieldID: &h.salary.ID, Value: 1},
				"in a group":          {Operator: "and", Args: []api.Filter{{Operator: "contains", FieldID: &h.email.ID, Value: "a"}}},
				"a code on the phone": {Operator: "eq", FieldID: &h.phone.ID, Value: adaCode},
			} {
				r := c.send(http.MethodPost, url("tables", people, "records", "query"), api.RecordsQuery{Filter: &f})
				if r.status == http.StatusOK {
					t.Errorf("%s: status 200: %s", what, r.body)
				}
				h.noRaw(t, what, r.body)
			}

			// Groups: by the code, counted; small groups lose their count.
			var grouped api.RecordGroupsResult
			c.ok(http.MethodPost, url("tables", people, "records", "groups"), api.RecordGroupsQuery{GroupFields: []uuid.UUID{h.email.ID}}, &grouped)
			groups := grouped.Groups
			sawAda := false
			for _, g := range groups {
				if len(g.Values) == 1 && g.Values[0] == adaCode {
					sawAda = true
				}
				if !g.CountHidden || g.Count != 0 {
					t.Errorf("a group of fewer than five keeps its count: %+v", g)
				}
			}
			if !sawAda {
				t.Errorf("no group for Ada's code: %+v", groups)
			}
			h.noRaw(t, "the groups", toJSON(groups))
			for what, body := range map[string]api.RecordGroupsQuery{
				"by the masked phone": {GroupFields: []uuid.UUID{h.phone.ID}},
				"by the salary":       {GroupFields: []uuid.UUID{h.salary.ID}},
				"summing the salary":  {GroupFields: []uuid.UUID{h.note.ID}, SummaryFields: []uuid.UUID{h.salary.ID}},
			} {
				r := c.send(http.MethodPost, url("tables", people, "records", "groups"), body)
				if what == "summing the salary" {
					if r.status == http.StatusOK && strings.Contains(string(r.body), "654321") {
						t.Errorf("%s leaks: %s", what, r.body)
					}
					continue
				}
				if r.status == http.StatusOK {
					t.Errorf("grouping %s: status 200: %s", what, r.body)
				}
			}
			// A group of a plain field filtered by a code is small as well.
			var filteredR api.RecordGroupsResult
			f := api.Filter{Operator: "eq", FieldID: &h.email.ID, Value: adaCode}
			c.ok(http.MethodPost, url("tables", people, "records", "groups"), api.RecordGroupsQuery{GroupFields: []uuid.UUID{h.note.ID}, Filter: &f}, &filteredR)
			filtered := filteredR.Groups
			for _, g := range filtered {
				if !g.CountHidden {
					t.Errorf("a group filtered by a code shows its count: %+v", g)
				}
			}
			// Without a personal field in play, counts stay.
			var plainR api.RecordGroupsResult
			c.ok(http.MethodPost, url("tables", people, "records", "groups"), api.RecordGroupsQuery{GroupFields: []uuid.UUID{h.note.ID}}, &plainR)
			plain := plainR.Groups
			for _, g := range plain {
				if g.CountHidden || g.Count != 1 {
					t.Errorf("a plain group lost its count: %+v", g)
				}
			}

			// Summaries: counting works, and distinct codes can be counted.
			var sums map[string]any
			c.ok(http.MethodPost, url("tables", people, "records", "summaries"), api.RecordSummariesQuery{Columns: []api.ColumnSummary{
				{FieldID: h.email.ID, Operator: "unique"}, {FieldID: h.phone.ID, Operator: "filled"},
			}}, &sums)
			if sums[h.email.ID.String()] != float64(2) || sums[h.phone.ID.String()] != float64(3) {
				t.Errorf("summaries = %v, want 2 distinct codes and 3 filled phones", sums)
			}
			for what, col := range map[string]api.ColumnSummary{
				"summing the hidden salary": {FieldID: h.salary.ID, Operator: "sum"},
				"unique on a mask":          {FieldID: h.phone.ID, Operator: "unique"},
				"minimum of a code":         {FieldID: h.email.ID, Operator: "min"},
			} {
				if r := c.send(http.MethodPost, url("tables", people, "records", "summaries"), api.RecordSummariesQuery{Columns: []api.ColumnSummary{col}}); r.status == http.StatusOK {
					t.Errorf("%s: status 200: %s", what, r.body)
				}
			}

			// History, exports, views, the trash and the template.
			history := c.send(http.MethodGet, url("tables", people, "records", ada.ID.String(), "history"), nil).body
			h.noRaw(t, "the history", history)
			if !strings.Contains(string(history), adaCode) || !strings.Contains(string(history), `"masked":true`) {
				t.Errorf("the history shows no reduced form: %s", history)
			}
			for _, format := range []string{"csv", "json"} {
				body := c.send(http.MethodPost, url("tables", people, "export"), api.ExportRequest{Format: format}).body
				h.noRaw(t, "a "+format+" export", body)
				if !strings.Contains(string(body), adaCode) {
					t.Errorf("a %s export carries no code: %s", format, body)
				}
			}
			var views []api.View
			c.ok(http.MethodGet, url("tables", people, "views"), nil, &views)
			h.noRaw(t, "the views", toJSON(views))
			c.send(http.MethodGet, url("bases", h.base.ID.String(), "template"), nil).wantStatus(http.StatusForbidden)
			c.send(http.MethodPatch, url("fields", h.email.ID.String()), map[string]any{"personalHandling": "hidden"}).
				wantStatus(http.StatusForbidden)
		})
	}

	// Those who may see everything see the values.
	if v := h.values(h.ada, api.RecordsQuery{})[0].Values[h.email.ID.String()]; v != "ada@example.org" {
		t.Errorf("an owner reads %v", v)
	}
	if f := tableField(t, getTable(h.ada, h.people.ID), "E-mail"); f.PersonalAccess != "clear" || f.PersonalHandling != "pseudonym" {
		t.Errorf("an owner's field: %+v", f)
	}
}

// The service layer reduces for every caller: the aggregation the MCP tools
// use and the values that history, realtime and webhooks pass through the
// access.
func TestReducedFormsInAggregatesAndValues(t *testing.T) {
	h := newReducedBase(t)
	editor := auth.Actor{UserID: userID(h.s, "crm-editor@example.org")}
	ctx := context.Background()
	// Seven more records of Bob's: his group reaches five.
	var more []api.RecordInput
	for i := 0; i < 4; i++ {
		more = append(more, api.RecordInput{Values: map[string]any{h.name.ID.String(): "Bob", h.email.ID.String(): "bob@example.org", h.salary.ID.String(): 1}})
	}
	addRecordsWith(h.ada, h.people.ID, more)

	res, err := h.s.app.Records.Aggregate(ctx, editor, h.people.ID, records.AggregateSpec{
		GroupFields: []uuid.UUID{h.email.ID},
		Metrics:     []records.AggregateMetric{{Operator: records.MetricDistinct, FieldID: h.backup.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	bobCode, adaCode := h.code(t, h.email, "bob@example.org"), h.code(t, h.email, "ada@example.org")
	for _, g := range res.Groups {
		switch g.Values[0] {
		case bobCode:
			if g.CountHidden || g.Count != 5 || fmt.Sprint(g.Metrics[0]) != "1" {
				t.Errorf("a group of five keeps its count: %+v", g)
			}
		case adaCode:
			if !g.CountHidden || g.Count != 0 {
				t.Errorf("a group of two loses its count: %+v", g)
			}
		}
	}
	if _, err := h.s.app.Records.Aggregate(ctx, editor, h.people.ID, records.AggregateSpec{
		Metrics: []records.AggregateMetric{{Operator: records.MetricSum, FieldID: h.salary.ID}},
	}); err == nil {
		t.Error("summing a personal number is allowed without the permission")
	}
	if _, err := h.s.app.Records.Aggregate(ctx, editor, h.people.ID, records.AggregateSpec{
		Metrics: []records.AggregateMetric{{Operator: records.MetricMax, FieldID: h.email.ID}},
	}); err == nil {
		t.Error("the maximum of a code is allowed")
	}
	if _, err := h.s.app.Records.Aggregate(ctx, editor, h.people.ID, records.AggregateSpec{
		GroupFields: []uuid.UUID{h.phone.ID},
	}); err == nil {
		t.Error("grouping by a mask is allowed")
	}
	// The owner may sum, and count in groups of any size.
	owner := auth.Actor{UserID: userID(h.s, adminEmail)}
	if _, err := h.s.app.Records.Aggregate(ctx, owner, h.people.ID, records.AggregateSpec{
		Metrics: []records.AggregateMetric{{Operator: records.MetricSum, FieldID: h.salary.ID}},
	}); err != nil {
		t.Errorf("an owner cannot sum: %v", err)
	}

	// Values that leave through history, realtime and webhooks pass through
	// the visibility of the member.
	vis, err := h.s.app.Tables.Visibility(ctx, h.s.pool, editor.UserID, h.people.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := vis.Values(map[string]any{
		h.email.ID.String(): "ada@example.org", h.phone.ID.String(): "+49 30 1234567",
		h.salary.ID.String(): 654321, h.note.ID.String(): "x", h.city.ID.String(): "",
	})
	if out[h.email.ID.String()] != adaCode {
		t.Errorf("the e-mail in a payload = %v", out[h.email.ID.String()])
	}
	if m, ok := out[h.phone.ID.String()].(map[string]any); !ok || m["masked"] != true {
		t.Errorf("the phone in a payload = %v", out[h.phone.ID.String()])
	}
	if _, has := out[h.salary.ID.String()]; has || out[h.note.ID.String()] != "x" {
		t.Errorf("a payload = %v", out)
	}
	if _, has := out[h.city.ID.String()]; has {
		t.Errorf("an empty value stays out: %v", out)
	}
}

func TestChoosingAReducedForm(t *testing.T) {
	h := newReducedBase(t)
	patch := func(c *client, id uuid.UUID, body map[string]any) response {
		return c.send(http.MethodPatch, url("fields", id.String()), body)
	}
	// Computed fields, numbers and unflagged fields cannot be reduced.
	bonus := addField(h.ada, h.people.ID, "Bonus", "formula", map[string]any{"formula": "{Salary} * 2"})
	patch(h.ada, h.salary.ID, map[string]any{"personalHandling": "masked"}).refused(http.StatusUnprocessableEntity, "Only text")
	patch(h.ada, h.note.ID, map[string]any{"personalHandling": "masked"}).refused(http.StatusUnprocessableEntity, "Mark the field as personal data")
	patch(h.ada, h.email.ID, map[string]any{"personalHandling": "initials"}).wantStatus(http.StatusUnprocessableEntity)

	// A formula over a reduced field stays hidden, and so does its name.
	over := addField(h.ada, h.people.ID, "Domain", "formula", map[string]any{"formula": "RIGHT({E-mail}, 11)"})
	editor := h.roles[authz.RoleEditor]
	table := getTable(editor, h.people.ID)
	for _, f := range table.Fields {
		if f.ID == over.ID || f.ID == bonus.ID {
			t.Errorf("the formula %q over personal data is listed for an editor", f.Name)
		}
	}
	if body := string(getRecord(editor, h.people.ID, h.records[0].ID).body); strings.Contains(body, over.ID.String()) {
		t.Errorf("a formula over a pseudonym shows in a record: %s", body)
	}

	// Revealing more needs an owner or admin; revealing less does not.
	h.s.t.Helper()
	h.ada.ok(http.MethodPut, url("workspaces", h.ws.ID.String(), "members", userID(h.s, "crm-editor@example.org").String(), "personal-data"),
		api.PersonalDataRequest{PersonalData: true}, nil)
	patch(editor, h.city.ID, map[string]any{"personalHandling": "hidden"}).wantStatus(http.StatusOK)
	patch(editor, h.city.ID, map[string]any{"personalHandling": "pseudonym"}).wantStatus(http.StatusForbidden)
	patch(h.ada, h.city.ID, map[string]any{"personalHandling": "masked"}).wantStatus(http.StatusOK)
	// ... and a hidden field is hidden again.
	patch(h.ada, h.city.ID, map[string]any{"personalHandling": "hidden"}).wantStatus(http.StatusOK)
	h.ada.ok(http.MethodPut, url("workspaces", h.ws.ID.String(), "members", userID(h.s, "crm-editor@example.org").String(), "personal-data"),
		api.PersonalDataRequest{PersonalData: false}, nil)
	for _, f := range getTable(h.roles[authz.RoleViewer], h.people.ID).Fields {
		if f.ID == h.city.ID {
			t.Errorf("a hidden field is listed")
		}
	}
	if n := h.s.count(`SELECT count(*) FROM deskdb.audit_events WHERE workspace_id = $1 AND action = $2`, h.ws.ID, string(audit.PersonalHandlingSet)); n != 7 {
		t.Errorf("%d handling events", n)
	}

	// Unmarking the field takes its form with it.
	h.ada.ok(http.MethodPatch, url("fields", h.phone.ID.String()), map[string]any{"personalData": false}, nil)
	var stored string
	if err := h.s.pool.QueryRow(context.Background(), `SELECT personal_handling FROM deskdb.fields WHERE id = $1`, h.phone.ID).Scan(&stored); err != nil || stored != "hidden" {
		t.Errorf("handling after unmarking = %q (%v)", stored, err)
	}

	// The dialog asks how many distinct values a field has.
	var impact api.PersonalImpact
	h.ada.ok(http.MethodGet, url("bases", h.base.ID.String(), "personal-data", "impact")+"?fieldId="+h.email.ID.String(), nil, &impact)
	if impact.DistinctValues != 2 || impact.DistinctLimit != 20 {
		t.Errorf("distinct values = %d (limit %d), want 2 (20)", impact.DistinctValues, impact.DistinctLimit)
	}
	h.ada.send(http.MethodGet, url("bases", h.base.ID.String(), "personal-data", "impact")+"?fieldId="+h.salary.ID.String(), nil).
		wantStatus(http.StatusUnprocessableEntity)
}

// Codes follow the instance key, the base and the field: a copy of the table
// has new field ids, so new codes; a server without the key gives none.
func TestPseudonymsFollowTheKeyAndTheCopy(t *testing.T) {
	h := newReducedBase(t)
	editor := h.roles[authz.RoleEditor]
	code := func(table api.Table, f api.Field) string {
		page := query(editor, table.ID, api.RecordsQuery{})
		for _, r := range page.Records {
			if v, ok := r.Values[f.ID.String()].(string); ok {
				return v
			}
		}
		return ""
	}
	original := code(h.people, h.email)
	if original != h.code(t, h.email, "ada@example.org") && original != h.code(t, h.email, "bob@example.org") {
		t.Errorf("the code %q is not derived from the instance key, base and field", original)
	}
	// A key of another instance would give other codes.
	other, _ := secrets.NewKeyring(1, make([]byte, secrets.KeySize))
	k, _ := other.PseudonymKey(h.base.ID.String(), h.email.ID.String())
	if k.Code("ada@example.org") == h.code(t, h.email, "ada@example.org") {
		t.Error("two instances give the same code")
	}
	// A copy of the table has other field ids and so other codes.
	var copied api.Table
	h.ada.ok(http.MethodPost, url("tables", h.people.ID.String(), "duplicate"), map[string]any{"name": "Copy", "includeRecords": true}, &copied)
	copy := getTable(h.ada, copied.ID)
	copiedEmail := tableField(t, getTable(editor, copied.ID), "E-mail")
	if copiedEmail.PersonalAccess != "pseudonym" {
		t.Fatalf("the copy lost the form: %+v", copiedEmail)
	}
	if got := code(copy, copiedEmail); got == "" || got == original {
		t.Errorf("a copy gives the code %q of the original %q", got, original)
	}
}

func TestPseudonymsNeedTheInstanceKey(t *testing.T) {
	s := startWithKeys(t, nil, nil)
	ada, ws := s.admin()
	base := createBase(ada, ws.ID, "Keyless")
	table := createTable(ada, base.ID, "People")
	email := addField(ada, table.ID, "E-mail", "email", nil)
	ada.ok(http.MethodPatch, url("fields", email.ID.String()), map[string]any{"personalData": true}, nil)
	ada.send(http.MethodPatch, url("fields", email.ID.String()), map[string]any{"personalHandling": "pseudonym"}).
		refused(http.StatusUnprocessableEntity, "instance key")
	// A mask needs no key.
	ada.ok(http.MethodPatch, url("fields", email.ID.String()), map[string]any{"personalHandling": "masked"}, nil)
}

// A pseudonym is the same for a value whoever wrote it, so a person who
// could write a guessed value into a record and read their own record's code
// back would learn whether anyone else has that value (review AS1). People
// and tokens that do not see the field in clear therefore cannot write it at
// all; a published form, whose visitor reads nothing back, still can.
func TestReducedFieldsAreNoOracleForTheirWriters(t *testing.T) {
	h := newReducedBase(t)
	editor := h.roles[authz.RoleEditor]
	records := url("tables", h.people.ID.String(), "records")
	probe := func(c *client, values map[string]any) response {
		return c.send(http.MethodPost, records, api.RecordsCreate{Records: []api.RecordInput{{Values: values}}})
	}
	// The editor of the finding: a guessed e-mail address for a new record.
	refusal := probe(editor, map[string]any{h.name.ID.String(): "probe", h.email.ID.String(): "ada@example.org"})
	refusal.refused(http.StatusForbidden, `"E-mail" holds personal data`)
	h.noRaw(t, "the refusal", refusal.body)
	probe(editor, map[string]any{h.name.ID.String(): "probe", h.phone.ID.String(): "+49 30 1234567"}).
		refused(http.StatusForbidden, "personal data")
	// Hidden fields stay unnamed in the refusal.
	hidden := probe(editor, map[string]any{h.name.ID.String(): "probe", h.salary.ID.String(): 654321})
	hidden.refused(http.StatusForbidden, "personal data")
	h.noRaw(t, "the refusal for a hidden field", hidden.body)
	// So no record of the editor's carries the code of a value they chose.
	for _, r := range h.values(editor, api.RecordsQuery{}) {
		if r.Values[h.name.ID.String()] == "probe" {
			t.Fatalf("the probe record was created: %v", r.Values)
		}
	}
	// An update of an existing record is refused the same way.
	editor.send(http.MethodPatch, records, api.RecordsUpdate{Records: []api.RecordPatch{{
		ID: h.records[3].ID, Values: map[string]any{h.email.ID.String(): "ada@example.org"},
	}}}).refused(http.StatusForbidden, "personal data")
	if body := string(getRecord(h.ada, h.people.ID, h.records[3].ID).body); strings.Contains(body, "ada@example.org") {
		t.Errorf("the editor set a pseudonym field of an existing record: %s", body)
	}
	// A token with records and without personal is refused too.
	created := createGrantToken(h.ada, "no personal", api.TokenGrant{WorkspaceID: h.ws.ID, Capabilities: []string{"read", "records"}})
	bot := &client{t: t, base: h.s.url, http: &http.Client{Transport: bearerTransport{created.Secret}, Timeout: editor.http.Timeout}}
	probe(bot, map[string]any{h.name.ID.String(): "probe", h.email.ID.String(): "ada@example.org"}).
		refused(http.StatusForbidden, "capability")
	// Over MCP the agent is told why.
	enableMCP(h.ada)
	m := mcpClient{t: t, s: h.s, token: created.Secret}
	r := m.rawPost("tools/call", map[string]any{"name": "deskdb_create_records", "arguments": map[string]any{
		"base": "CRM", "table": "People", "records": []map[string]any{{"Name": "probe", "E-mail": "ada@example.org"}},
	}}, nil)
	r.wantStatus(http.StatusOK)
	if !strings.Contains(string(r.body), "personal data this connection may not see in clear") {
		t.Errorf("the agent is not told why: %s", r.body)
	}
	if n := h.s.count(`SELECT count(*) FROM deskdb.record_history WHERE table_id = $1 AND changes::text LIKE '%probe%'`, h.people.ID); n != 0 {
		t.Errorf("a probe record was written %d times", n)
	}
}
