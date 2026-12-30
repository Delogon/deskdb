package integration

// M8-P20: the suggestions of a base, their count, "Not now" and "Never", and
// what an agent is told about them.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/tablehealth"
)

func init() {
	personalField := func(f *roleFixture) api.Field {
		owner := f.members[authz.RoleOwner]
		for _, x := range getTable(owner, f.table.ID).Fields {
			if x.Name == "Contact" {
				return x
			}
		}
		return addField(owner, f.table.ID, "Contact", "email", nil)
	}
	roleCases = append(roleCases,
		roleCase{"countSuggestions", authz.ActionRead, send(http.MethodGet,
			func(f *roleFixture) string { return url("bases", f.base.ID.String(), "suggestions", "count") }, nil)},
		roleCase{"hideSuggestion", authz.ActionSchemaEdit, func(f *roleFixture, c *client) response {
			field := personalField(f)
			return c.send(http.MethodPost,
				url("bases", f.base.ID.String(), "tables", f.table.ID.String(), "suggestions", "dismissals"),
				tablehealth.HideRequest{Kind: "personal.candidate", FieldIDs: []uuid.UUID{field.ID}, How: "later"})
		}},
	)
	auditReadOnly = append(auditReadOnly, "countSuggestions")
	auditedBy["hideSuggestion"] = audit.TableHealthDismissed
}

type suggestionsSetup struct {
	s           *server
	admin       *client
	ws          api.WorkspaceInfo
	base        api.Base
	table       api.Table
	state, mail api.Field
	mobile      api.Field
}

func newSuggestionsSetup(t *testing.T) *suggestionsSetup {
	t.Helper()
	s := start(t)
	admin, ws := s.admin()
	u := &suggestionsSetup{s: s, admin: admin, ws: ws}
	u.base = createBase(admin, ws.ID, "Desk")
	u.table = createTable(admin, u.base.ID, "Tickets")
	u.state = addField(admin, u.table.ID, "State", "text", nil)
	u.mail = addField(admin, u.table.ID, "Reply to", "email", nil)
	u.mobile = addField(admin, u.table.ID, "Mobile", "phone", nil)
	main := primary(admin, u.table)
	var inputs []api.RecordInput
	for i := range 24 {
		inputs = append(inputs, api.RecordInput{Values: map[string]any{
			main.ID.String():    fmt.Sprintf("Ticket %d", i),
			u.state.ID.String(): []string{"Waiting", "Closed"}[i%2],
			u.mail.ID.String():  fmt.Sprintf("secret%d@example.org", i),
		}})
	}
	addRecordsWith(admin, u.table.ID, inputs)
	return u
}

func (u *suggestionsSetup) count(c *client) int {
	u.s.t.Helper()
	var n tablehealth.SuggestionCount
	c.ok(http.MethodGet, url("bases", u.base.ID.String(), "suggestions", "count"), nil, &n)
	return n.Count
}

// open lists "kind field" of the suggestions of the table that c is given and
// that are not hidden.
func (u *suggestionsSetup) open(c *client) []string {
	u.s.t.Helper()
	var out []string
	for _, f := range findingsOf(c, u.base.ID, u.table.ID) {
		if f.Suggestion && !f.Dismissed {
			out = append(out, f.Kind+" "+f.Fields[0].Name)
		}
	}
	slices.Sort(out)
	return out
}

func (u *suggestionsSetup) hide(c *client, kind string, field api.Field, how string) response {
	u.s.t.Helper()
	return c.send(http.MethodPost, url("bases", u.base.ID.String(), "tables", u.table.ID.String(), "suggestions", "dismissals"),
		tablehealth.HideRequest{Kind: kind, FieldIDs: []uuid.UUID{field.ID}, How: how})
}

// "Name" counts as personal data next to the other personal fields.
var allSuggestions = []string{"field.type_candidate State", "personal.candidate Mobile", "personal.candidate Name", "personal.candidate Reply to"}

func TestSuggestionsAreCountedAndHidden(t *testing.T) {
	u := newSuggestionsSetup(t)
	// The daily check stores what it finds: the count is there before anyone
	// opened table health.
	if _, err := u.s.app.TableHealth.RunSample(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := u.count(u.admin); got != 4 {
		t.Fatalf("count from the stored findings = %d, want 4; %v", got, u.open(u.admin))
	}
	if got := u.open(u.admin); !slices.Equal(got, allSuggestions) {
		t.Fatalf("open = %v", got)
	}

	// Nobody who cannot act is told anything.
	for _, role := range []authz.Role{authz.RoleViewer, authz.RoleCommenter} {
		c := u.s.member(u.ws.ID, string(role)+"@example.org", "Member", role)
		if got := u.open(c); got != nil || u.count(c) != 0 {
			t.Fatalf("%s: open %v, count %d", role, got, u.count(c))
		}
		u.hide(c, "personal.candidate", u.mail, "never").wantStatus(http.StatusForbidden)
	}
	editor := u.s.member(u.ws.ID, "editor@example.org", "Editor", authz.RoleEditor)
	if got := u.count(editor); got != 4 {
		t.Fatalf("editor's count = %d", got)
	}

	// "Never for this field" leaves the same kind of another field.
	u.hide(editor, "personal.candidate", u.mail, "never").wantStatus(http.StatusOK)
	if got := u.open(u.admin); !slices.Equal(got, []string{"field.type_candidate State", "personal.candidate Mobile", "personal.candidate Name"}) {
		t.Fatalf("after never: %v", got)
	}
	// "Not now" says when it comes back.
	u.hide(editor, "field.type_candidate", u.state, "later").wantStatus(http.StatusOK)
	f := findingOfKind(findingsOf(u.admin, u.base.ID, u.table.ID), "field.type_candidate")
	if f == nil || !f.Dismissed || f.SnoozedUntil == nil || f.DismissedAt == nil ||
		f.SnoozedUntil.Sub(*f.DismissedAt).Hours() != 30*24 {
		t.Fatalf("snoozed finding = %+v", f)
	}
	if got := u.count(u.admin); got != 2 {
		t.Fatalf("count with two hidden = %d", got)
	}
	// After 30 days it is back.
	if _, err := u.s.pool.Exec(context.Background(),
		`UPDATE deskdb.health_dismissals SET dismissed_at = dismissed_at - interval '31 days'`); err != nil {
		t.Fatal(err)
	}
	if got := u.count(u.admin); got != 3 {
		t.Fatalf("count after the snooze = %d", got)
	}
	u.hide(editor, "personal.candidate", u.mail, "restore").wantStatus(http.StatusOK)
	if got := u.open(u.admin); !slices.Equal(got, allSuggestions) {
		t.Fatalf("after restore: %v", got)
	}
	u.hide(u.admin, "table.bloat", u.mail, "never").wantStatus(http.StatusNotFound)

	// What no longer fits the table is not counted, though the sample of the
	// day still holds it.
	u.admin.ok(http.MethodPatch, url("fields", u.mail.ID.String()), map[string]any{"personalData": true}, nil)
	if got := u.count(u.admin); got != 3 {
		t.Fatalf("count after marking = %d", got)
	}
}

// Personal data the person may not see narrows them: they can change nothing
// structural in the base, so nothing is suggested and no value leaks.
func TestSuggestionsForSomeoneWhoMayNotSeePersonalData(t *testing.T) {
	u := newSuggestionsSetup(t)
	enableMCP(u.admin)
	u.admin.ok(http.MethodPatch, url("fields", u.mail.ID.String()), map[string]any{"personalData": true}, nil)
	editor := u.s.member(u.ws.ID, "editor@example.org", "Editor", authz.RoleEditor)
	if _, err := u.s.pool.Exec(context.Background(), `UPDATE deskdb.memberships SET personal_data = false
		WHERE user_id = (SELECT id FROM deskdb.users WHERE email = 'editor@example.org')`); err != nil {
		t.Fatal(err)
	}
	if got := u.open(editor); got != nil || u.count(editor) != 0 {
		t.Fatalf("open %v, count %d", got, u.count(editor))
	}
	agent := func(c *client, caps ...string) mcpClient {
		created := createGrantToken(c, "agent", api.TokenGrant{WorkspaceID: u.ws.ID, Capabilities: caps})
		return mcpClient{t: t, s: u.s, token: created.Secret}
	}
	describe := func(m mcpClient) (string, []any) {
		out := m.call("deskdb_describe_base", map[string]any{"base": "Desk"})
		raw, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := out["data"].(map[string]any)
		list, _ := data["suggestions"].([]any)
		return string(raw), list
	}
	if raw, list := describe(agent(editor, "read")); list != nil || strings.Contains(raw, "secret1@") {
		t.Fatalf("narrowed editor's agent: %s", raw)
	}

	// The owner's read-only agent is told, without a value, and without the
	// marked field.
	raw, list := describe(agent(u.admin, "read"))
	if len(list) != 3 {
		t.Fatalf("suggestions = %v", list)
	}
	text := fmt.Sprint(list)
	if strings.Contains(text, "Reply to") || strings.Contains(text, "Waiting") || strings.Contains(text, "secret") ||
		!strings.Contains(text, "State") || !strings.Contains(text, "fit the type singleSelect") {
		t.Fatalf("suggestions = %s", text)
	}
	if !strings.Contains(raw, "offer them to the user") {
		t.Fatalf("no note: %s", raw)
	}

	// A viewer's agent is told nothing, and neither is one whose owner hid it.
	viewer := u.s.member(u.ws.ID, "viewer@example.org", "Viewer", authz.RoleViewer)
	if _, list := describe(agent(viewer, "read")); list != nil {
		t.Fatalf("viewer's agent: %v", list)
	}
	u.hide(u.admin, "field.type_candidate", u.state, "never").wantStatus(http.StatusOK)
	u.hide(u.admin, "personal.candidate", u.mobile, "later").wantStatus(http.StatusOK)
	u.hide(u.admin, "personal.candidate", primary(u.admin, u.table), "never").wantStatus(http.StatusOK)
	if _, list := describe(agent(u.admin, "read")); list != nil {
		t.Fatalf("hidden suggestions are listed: %v", list)
	}
}

// A field hidden from a role narrows it: nothing structural is suggested, and
// an automation suggestion about the hidden field is neither counted nor named.
func TestSuggestionsAboutHiddenFields(t *testing.T) {
	u := newSuggestionsSetup(t)
	done := addField(u.admin, u.table.ID, "Done", "checkbox", nil)
	editor := u.s.member(u.ws.ID, "editor@example.org", "Editor", authz.RoleEditor)
	if _, err := u.s.pool.Exec(context.Background(), `INSERT INTO deskdb.automation_suggestions (table_id, key, pattern, data)
		VALUES ($1, 'abc', 'default', $2)`, u.table.ID,
		`{"pattern":"default","field":"`+done.ID.String()+`","set":"value","value":"true","cases":20,"total":20,"recent":0}`); err != nil {
		t.Fatal(err)
	}
	if _, err := u.s.app.TableHealth.RunSample(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := u.count(editor); got != 5 {
		t.Fatalf("count = %d, want 5; %v", got, u.open(editor))
	}
	h := &pgBase{server: u.s, ada: u.admin}
	h.hideField(done, authz.RoleEditor)
	if got := u.open(editor); got != nil || u.count(editor) != 0 {
		t.Fatalf("open %v, count %d", got, u.count(editor))
	}
	if got := u.count(u.admin); got != 5 {
		t.Fatalf("admin's count = %d", got)
	}
}

// Stored automation suggestions count for who may manage automations, and no
// longer once an automation covers them.
func TestAutomationSuggestionsAreCounted(t *testing.T) {
	u := newSuggestionsSetup(t)
	done := addField(u.admin, u.table.ID, "Done", "checkbox", nil)
	for _, f := range []api.Field{u.mail, u.mobile, primary(u.admin, u.table)} {
		u.hide(u.admin, "personal.candidate", f, "never").wantStatus(http.StatusOK)
	}
	u.hide(u.admin, "field.type_candidate", u.state, "never").wantStatus(http.StatusOK)
	if got := u.count(u.admin); got != 0 {
		t.Fatalf("count = %d", got)
	}
	if _, err := u.s.pool.Exec(context.Background(), `INSERT INTO deskdb.automation_suggestions (table_id, key, pattern, data)
		VALUES ($1, 'abc', 'default', $2)`, u.table.ID,
		`{"pattern":"default","field":"`+done.ID.String()+`","set":"value","value":"true","cases":20,"total":20,"recent":0}`); err != nil {
		t.Fatal(err)
	}
	if got := u.count(u.admin); got != 1 {
		t.Fatalf("count with an automation suggestion = %d", got)
	}
	u.admin.ok(http.MethodPatch, url("fields", done.ID.String()), map[string]any{"defaultValue": true}, nil)
	if got := u.count(u.admin); got != 0 {
		t.Fatalf("count after the default is set = %d", got)
	}
}
