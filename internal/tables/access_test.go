package tables

import (
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/fieldtypes"
)

// The resolution of rules is pure, so these tests build the graph by hand,
// as graph_test.go does. Every way a hidden value could reach a visible field
// is one case: a formula, a lookup and a rollup over a hidden field, a link
// to a hidden table or to one whose primary field is hidden, and a chain of
// them.

var (
	accessPeople = uuid.MustParse("00000000-0000-7000-8000-0000000000b1")
	accessTeams  = uuid.MustParse("00000000-0000-7000-8000-0000000000b2")
	accessSecret = uuid.MustParse("00000000-0000-7000-8000-0000000000b3")

	idName      = uuid.MustParse("00000000-0000-7000-8000-000000000101")
	idSalary    = uuid.MustParse("00000000-0000-7000-8000-000000000102")
	idBonus     = uuid.MustParse("00000000-0000-7000-8000-000000000103") // formula over salary
	idDouble    = uuid.MustParse("00000000-0000-7000-8000-000000000104") // formula over bonus
	idTeam      = uuid.MustParse("00000000-0000-7000-8000-000000000105") // link to teams
	idTeamName  = uuid.MustParse("00000000-0000-7000-8000-000000000106") // lookup of team name
	idEmail     = uuid.MustParse("00000000-0000-7000-8000-000000000107") // read-only
	idTeamLabel = uuid.MustParse("00000000-0000-7000-8000-000000000201")
	idBudget    = uuid.MustParse("00000000-0000-7000-8000-000000000202")
	idMembers   = uuid.MustParse("00000000-0000-7000-8000-000000000203") // link to people
	idPayroll   = uuid.MustParse("00000000-0000-7000-8000-000000000204") // rollup of salary
	idHeadcount = uuid.MustParse("00000000-0000-7000-8000-000000000205") // rollup of name
	idCode      = uuid.MustParse("00000000-0000-7000-8000-000000000301")
	idVault     = uuid.MustParse("00000000-0000-7000-8000-000000000108") // link to the secret table
	idVaultCode = uuid.MustParse("00000000-0000-7000-8000-000000000109") // lookup through it
)

func accessGraph() *Graph {
	g := newGraph()
	g.tables[accessPeople] = "People"
	g.tables[accessTeams] = "Teams"
	g.tables[accessSecret] = "Secret"
	primaryField := func(id, tableID uuid.UUID, name string) Field {
		f := graphField(id, tableID, name, fieldtypes.Text)
		f.IsPrimary = true
		return f
	}
	g.add(primaryField(idName, accessPeople, "Name"), "People", fieldtypes.Dependencies{})
	g.add(graphField(idSalary, accessPeople, "Salary", fieldtypes.Number), "People", fieldtypes.Dependencies{})
	g.add(graphField(idBonus, accessPeople, "Bonus", formula), "People", fieldtypes.Dependencies{Fields: []uuid.UUID{idSalary}})
	g.add(graphField(idDouble, accessPeople, "Double", formula), "People", fieldtypes.Dependencies{Fields: []uuid.UUID{idBonus}})
	g.add(graphField(idTeam, accessPeople, "Team", fieldtypes.Link), "People", fieldtypes.Dependencies{Tables: []uuid.UUID{accessTeams}})
	g.add(graphField(idTeamName, accessPeople, "Team name", fieldtypes.Lookup), "People", fieldtypes.Dependencies{Fields: []uuid.UUID{idTeam, idTeamLabel}})
	g.add(graphField(idEmail, accessPeople, "Email", fieldtypes.Text), "People", fieldtypes.Dependencies{})
	g.add(graphField(idVault, accessPeople, "Vault", fieldtypes.Link), "People", fieldtypes.Dependencies{Tables: []uuid.UUID{accessSecret}})
	g.add(graphField(idVaultCode, accessPeople, "Vault code", fieldtypes.Lookup), "People", fieldtypes.Dependencies{Fields: []uuid.UUID{idVault, idCode}})
	g.add(primaryField(idTeamLabel, accessTeams, "Label"), "Teams", fieldtypes.Dependencies{})
	g.add(graphField(idBudget, accessTeams, "Budget", fieldtypes.Number), "Teams", fieldtypes.Dependencies{})
	g.add(graphField(idMembers, accessTeams, "Members", fieldtypes.Link), "Teams", fieldtypes.Dependencies{Tables: []uuid.UUID{accessPeople}})
	g.add(graphField(idPayroll, accessTeams, "Payroll", fieldtypes.Rollup), "Teams", fieldtypes.Dependencies{Fields: []uuid.UUID{idMembers, idSalary}})
	g.add(graphField(idHeadcount, accessTeams, "Headcount", fieldtypes.Rollup), "Teams", fieldtypes.Dependencies{Fields: []uuid.UUID{idMembers, idName}})
	g.add(primaryField(idCode, accessSecret, "Code"), "Secret", fieldtypes.Dependencies{})
	return g
}

func TestHidingAFieldHidesEverythingComputedFromIt(t *testing.T) {
	rules := authz.Rules{
		Tables: map[uuid.UUID]authz.TableAccess{accessSecret: authz.TableHide},
		Fields: map[uuid.UUID]authz.FieldAccess{idSalary: authz.FieldHide, idEmail: authz.FieldReadOnly},
	}
	a := resolveAccess(accessGraph(), authz.RoleViewer, rules, false)

	hidden := []uuid.UUID{
		idSalary,    // the rule
		idBonus,     // a formula over it
		idDouble,    // a formula over that formula
		idPayroll,   // a rollup of it in another table
		idCode,      // a field of a hidden table
		idVault,     // a link to a hidden table
		idVaultCode, // a lookup through that link
	}
	visible := []uuid.UUID{idName, idTeam, idTeamName, idEmail, idTeamLabel, idBudget, idMembers, idHeadcount}
	for _, id := range hidden {
		if a.FieldVisible(id) || a.FieldWritable(id) {
			t.Errorf("field %s is visible, want hidden", id)
		}
	}
	for _, id := range visible {
		if !a.FieldVisible(id) {
			t.Errorf("field %s is hidden, want visible", id)
		}
	}
	if a.FieldWritable(idEmail) {
		t.Error("a read-only field is writable")
	}
	if !a.FieldWritable(idName) {
		t.Error("a field without a rule is not writable")
	}
	if a.TableVisible(accessSecret) || !a.TableVisible(accessPeople) {
		t.Error("table visibility does not follow the table rule")
	}
	if !a.Narrows() {
		t.Error("an access with rules says it narrows nothing")
	}
}

func TestALinkToAHiddenPrimaryFieldIsHidden(t *testing.T) {
	// The primary field of Teams became hidden, say after another field was
	// made primary. A link shows primary values, so it must go too, and the
	// lookup through it.
	rules := authz.Rules{Fields: map[uuid.UUID]authz.FieldAccess{idTeamLabel: authz.FieldHide}}
	a := resolveAccess(accessGraph(), authz.RoleEditor, rules, false)
	for _, id := range []uuid.UUID{idTeamLabel, idTeam, idTeamName} {
		if a.FieldVisible(id) {
			t.Errorf("field %s is visible, want hidden", id)
		}
	}
	if !a.FieldVisible(idMembers) || !a.FieldVisible(idHeadcount) {
		t.Error("the link the other way, to People, is hidden")
	}
}

func TestANilAccessNarrowsNothing(t *testing.T) {
	var a *Access
	id := uuid.New()
	if !a.TableVisible(id) || !a.FieldVisible(id) || !a.FieldWritable(id) || a.Narrows() {
		t.Error("a nil access narrows something")
	}
	values := map[string]any{id.String(): 1}
	if got := a.Values(values); len(got) != 1 {
		t.Errorf("a nil access dropped values: %v", got)
	}
}

func TestNarrowKeepsEveryFieldForWrites(t *testing.T) {
	rules := authz.Rules{Fields: map[uuid.UUID]authz.FieldAccess{idSalary: authz.FieldHide}}
	a := resolveAccess(accessGraph(), authz.RoleViewer, rules, false)
	g := accessGraph()
	var fields []Field
	for _, id := range g.fieldsOf(accessPeople) {
		f, _ := g.Field(id)
		fields = append(fields, f)
	}
	table := Table{ID: accessPeople, Fields: fields}
	narrowed := a.narrow(table)
	if _, ok := narrowed.Field(idSalary); ok {
		t.Fatal("the narrowed table has the hidden field")
	}
	if _, ok := narrowed.Field(idBonus); ok {
		t.Fatal("the narrowed table has a formula over the hidden field")
	}
	if len(narrowed.Unrestricted().Fields) != len(fields) {
		t.Fatalf("Unrestricted has %d fields, want %d", len(narrowed.Unrestricted().Fields), len(fields))
	}
	values := map[string]any{idSalary.String(): 1, idName.String(): "Ada", "not an id": true}
	got := a.Values(values)
	if _, ok := got[idSalary.String()]; ok {
		t.Error("Values kept a hidden value")
	}
	if len(got) != 2 {
		t.Errorf("Values = %v", got)
	}
	v := Visibility{Table: true, access: a}
	if v.Field(idSalary) || !v.Field(idName) || v.Writable(idBonus) {
		t.Error("Visibility does not follow the access")
	}
	if len((Visibility{}).Values(values)) != 0 {
		t.Error("a member who may not see the table got values")
	}
}
