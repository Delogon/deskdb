package tables

import (
	"testing"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/google/uuid"
)

func TestPersonalSuggestionByTypeAndName(t *testing.T) {
	cases := []struct {
		name string
		typ  fieldtypes.ID
		want string
	}{
		{"Contact", fieldtypes.Email, SuggestByType},
		{"Anything", fieldtypes.Phone, SuggestByType},
		{"First name", fieldtypes.Text, SuggestByName},
		{"firstName", fieldtypes.Text, SuggestByName},
		{"home_address", fieldtypes.Text, SuggestByName},
		{"IBAN", fieldtypes.Text, SuggestByName},
		{"Date of birth", fieldtypes.Date, SuggestByName},
		{"Geburtsdatum", fieldtypes.Date, SuggestByName},
		{"Vorname", fieldtypes.Text, SuggestByName},
		{"Straße", fieldtypes.Text, SuggestByName},
		{"Name", fieldtypes.Text, SuggestByName},
		{"Product name", fieldtypes.Text, ""},
		{"Status", fieldtypes.Text, ""},
		{"", fieldtypes.Text, ""},
	}
	for _, c := range cases {
		if got := PersonalSuggestion(c.name, c.typ); got != c.want {
			t.Errorf("PersonalSuggestion(%q, %s) = %q, want %q", c.name, c.typ, got, c.want)
		}
	}
}

func TestPersonalDataSpreadsToWhatReadsIt(t *testing.T) {
	people, teams, vault := uuid.New(), uuid.New(), uuid.New()
	name, salary, bonus, band, note := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	team, teamLabel, link, code, payroll := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	vaultName := uuid.New()

	g := newGraph()
	primary := func(id, table uuid.UUID, name string) Field {
		f := graphField(id, table, name, fieldtypes.Text)
		f.IsPrimary = true
		return f
	}
	flagged := graphField(salary, people, "Salary", fieldtypes.Number)
	flagged.PersonalData = true
	exempt := graphField(band, people, "Band", formula)
	exempt.NotPersonal = true
	g.add(primary(name, people, "Name"), "People", fieldtypes.Dependencies{})
	g.add(flagged, "People", fieldtypes.Dependencies{})
	g.add(graphField(bonus, people, "Bonus", formula), "People", reads(salary))
	g.add(exempt, "People", reads(salary))
	g.add(graphField(note, people, "Note", fieldtypes.Text), "People", fieldtypes.Dependencies{})
	g.add(graphField(team, people, "Team", fieldtypes.Link), "People", fieldtypes.Dependencies{Tables: []uuid.UUID{teams}})
	g.add(primary(teamLabel, teams, "Label"), "Teams", fieldtypes.Dependencies{})
	g.add(graphField(payroll, teams, "Payroll", fieldtypes.Rollup), "Teams", reads(salary))
	g.add(graphField(link, people, "Vault", fieldtypes.Link), "People", fieldtypes.Dependencies{Tables: []uuid.UUID{vault}})
	g.add(primary(vaultName, vault, "Code"), "Vault", fieldtypes.Dependencies{})
	g.add(graphField(code, people, "Vault code", fieldtypes.Lookup), "People", fieldtypes.Dependencies{Fields: []uuid.UUID{link, vaultName}})

	got := effectivePersonal(g, map[uuid.UUID]bool{vault: true})
	want := map[uuid.UUID]bool{
		salary: true, bonus: true, payroll: true, // the flag and what reads it
		vaultName: true, link: true, code: true, // a flagged table, and what shows its labels
	}
	for _, id := range []uuid.UUID{name, band, note, team, teamLabel, salary, bonus, payroll, vaultName, link, code} {
		if got[id] != want[id] {
			t.Errorf("field %s: personal = %v, want %v", g.nodes[id].field.Name, got[id], want[id])
		}
	}
}
