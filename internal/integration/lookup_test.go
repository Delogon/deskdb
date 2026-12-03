package integration

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

func TestLookupNullsAndTypedValues(t *testing.T) {
	_, admin, _, _, tasks, people := oneToManyBase(t)
	link := addField(admin, tasks.ID, "People", "link", linkBody(people.ID, "", ""))
	flag := addField(admin, people.ID, "Flag", "checkbox", nil)
	note := addField(admin, people.ID, "Note", "text", nil)
	lookup := func(name string, target api.Field, mode string) api.Field {
		return addField(admin, tasks.ID, name, "lookup", map[string]any{"linkFieldId": link.ID, "targetFieldId": target.ID, "mode": mode})
	}
	first := lookup("First flag", flag, "first")
	last := lookup("Last flag", flag, "last")
	join := lookup("Joined notes", note, "join")
	firstNote := lookup("First note", note, "first")
	count := lookup("Count", note, "count")
	rows := addRecords(admin, people, "A", "B")
	updateRecords(admin, people.ID, api.RecordPatch{ID: rows[1].ID, Values: map[string]any{flag.ID.String(): true, note.ID.String(): "hello"}})
	task := addRecords(admin, tasks, "Task")[0]
	updated := updateRecords(admin, tasks.ID, api.RecordPatch{ID: task.ID, Values: map[string]any{link.ID.String(): []string{rows[0].ID.String(), rows[1].ID.String()}}})[0]
	if got := updated.Values[first.ID.String()]; got != false {
		t.Fatalf("first flag: %#v", got)
	}
	if got := updated.Values[last.ID.String()]; got != true {
		t.Fatalf("last flag: %#v", got)
	}
	if got := updated.Values[join.ID.String()]; got != "hello" {
		t.Fatalf("join skips nulls: %#v", got)
	}
	if _, ok := updated.Values[firstNote.ID.String()]; ok {
		t.Fatal("first returns null when the first target is null")
	}
	if got := fmt.Sprint(updated.Values[count.ID.String()]); got != "2" {
		t.Fatalf("count includes nulls: %s", got)
	}
	admin.send(http.MethodPatch, url("tables", tasks.ID.String(), "records"), api.RecordsUpdate{Records: []api.RecordPatch{{ID: task.ID, Values: map[string]any{first.ID.String(): true}}}}).refused(http.StatusUnprocessableEntity, "cannot be set")
}

func TestLookupCanReadAnotherLookup(t *testing.T) {
	_, admin, _, base, tasks, people := oneToManyBase(t)
	cities := createTable(admin, base.ID, "Cities")
	cityLink := addField(admin, people.ID, "City", "link", linkBody(cities.ID, "", ""))
	cityName := addField(admin, people.ID, "City name", "lookup", map[string]any{"linkFieldId": cityLink.ID, "targetFieldId": primary(admin, cities).ID, "mode": "first"})
	peopleLink := addField(admin, tasks.ID, "People", "link", linkBody(people.ID, "", ""))
	derived := addField(admin, tasks.ID, "Person city", "lookup", map[string]any{"linkFieldId": peopleLink.ID, "targetFieldId": cityName.ID, "mode": "first"})
	city := addRecords(admin, cities, "Berlin")[0]
	person := addRecords(admin, people, "Ada")[0]
	updateRecords(admin, people.ID, api.RecordPatch{ID: person.ID, Values: map[string]any{cityLink.ID.String(): []string{city.ID.String()}}})
	task := addRecords(admin, tasks, "Task")[0]
	result := updateRecords(admin, tasks.ID, api.RecordPatch{ID: task.ID, Values: map[string]any{peopleLink.ID.String(): []string{person.ID.String()}}})
	if got := result[0].Values[derived.ID.String()]; got != "Berlin" {
		t.Fatalf("chained lookup: %#v", got)
	}
}

func TestLookupReadsOrderedLinks(t *testing.T) {
	s, admin, _, _, tasks, people := oneToManyBase(t)
	link := addField(admin, tasks.ID, "People", "link", linkBody(people.ID, "", ""))
	target := primary(admin, people)
	options := func(mode string) map[string]any {
		return map[string]any{"linkFieldId": link.ID, "targetFieldId": target.ID, "mode": mode}
	}
	first := addField(admin, tasks.ID, "First", "lookup", options("first"))
	last := addField(admin, tasks.ID, "Last", "lookup", options("last"))
	count := addField(admin, tasks.ID, "Count", "lookup", options("count"))
	join := addField(admin, tasks.ID, "Join", "lookup", options("join"))
	if !first.ReadOnly || !first.Virtual || first.Lookup == nil {
		t.Fatalf("lookup metadata: %+v", first)
	}
	peopleRows := addRecords(admin, people, "Ada", "Grace")
	task := addRecords(admin, tasks, "Task")[0]
	rows := updateRecords(admin, tasks.ID, api.RecordPatch{ID: task.ID, Values: map[string]any{link.ID.String(): []string{peopleRows[1].ID.String(), peopleRows[0].ID.String()}}})
	for key, want := range map[string]any{first.ID.String(): "Grace", last.ID.String(): "Ada", join.ID.String(): "Grace, Ada"} {
		if got := rows[0].Values[key]; got != want {
			t.Fatalf("%s: got %v, want %v", key, got, want)
		}
	}
	if got := rows[0].Values[count.ID.String()]; got == nil {
		t.Fatal("count missing")
	}
	updateRecords(admin, people.ID, api.RecordPatch{ID: peopleRows[1].ID, Values: map[string]any{target.ID.String(): "Updated"}})
	var read api.Record
	getRecord(admin, tasks.ID, task.ID).into(&read)
	if got := read.Values[first.ID.String()]; got != "Updated" {
		t.Fatalf("updated target: %v", got)
	}
	page := query(admin, tasks.ID, api.RecordsQuery{FieldIds: []uuid.UUID{join.ID}})
	if got := page.Records[0].Values[join.ID.String()]; got != "Updated, Ada" {
		t.Fatalf("page lookup: %v", got)
	}
	admin.send(http.MethodDelete, url("fields", link.ID.String()), nil).refused(http.StatusConflict, "")
	admin.send(http.MethodDelete, url("fields", target.ID.String()), nil).refused(http.StatusConflict, "")
	outsider := s.stranger("lookup-outsider@example.org", "Outsider")
	outsider.send(http.MethodGet, url("tables", tasks.ID.String(), "records", task.ID.String()), nil).refused(http.StatusNotFound, "not found")
	deleteRecords(admin, people.ID, peopleRows[1].ID)
	read = api.Record{}
	getRecord(admin, tasks.ID, task.ID).into(&read)
	if got := read.Values[first.ID.String()]; got != "Ada" {
		t.Fatalf("after target deletion: %v", got)
	}
	updateRecords(admin, tasks.ID, api.RecordPatch{ID: task.ID, Values: map[string]any{link.ID.String(): []string{}}})
	read = api.Record{}
	getRecord(admin, tasks.ID, task.ID).into(&read)
	if _, ok := read.Values[first.ID.String()]; ok {
		t.Fatal("first should be absent for no links")
	}
	if got := read.Values[count.ID.String()]; got == nil {
		t.Fatal("empty count missing")
	}
	updateRecords(admin, tasks.ID, api.RecordPatch{ID: task.ID, Values: map[string]any{link.ID.String(): []string{peopleRows[0].ID.String()}}})
	deleteRecords(admin, tasks.ID, task.ID)
	if got := s.count(`SELECT count(*) FROM deskdb.links WHERE source_record_id = $1`, task.ID); got != 0 {
		t.Fatalf("source deletion left %d links", got)
	}
}

func TestFormulaAndLookupShareRecordReads(t *testing.T) {
	_, admin, _, _, tasks, people := oneToManyBase(t)
	link := addField(admin, tasks.ID, "People", "link", linkBody(people.ID, "", ""))
	number := addField(admin, people.ID, "Amount", "number", map[string]any{"format": "integer"})
	target := addField(admin, people.ID, "Ratio", "formula", map[string]any{"formula": "32 / {Amount}"})
	lookup := addField(admin, tasks.ID, "Linked ratio", "lookup", map[string]any{"linkFieldId": link.ID, "targetFieldId": target.ID, "mode": "first"})
	formula := addField(admin, tasks.ID, "Own formula", "formula", map[string]any{"formula": "1 + 2"})
	person := addRecordsWith(admin, people.ID, []api.RecordInput{{Values: map[string]any{number.ID.String(): 4}}})[0]
	task := addRecords(admin, tasks, "Task")[0]
	updateRecords(admin, tasks.ID, api.RecordPatch{ID: task.ID, Values: map[string]any{link.ID.String(): []string{person.ID.String()}}})
	page := query(admin, tasks.ID, api.RecordsQuery{FieldIds: []uuid.UUID{formula.ID, lookup.ID}})
	if len(page.Records) != 1 || fmt.Sprint(page.Records[0].Values[formula.ID.String()]) != "3" || fmt.Sprint(page.Records[0].Values[lookup.ID.String()]) != "8" {
		t.Fatalf("formula and lookup projection: %+v", page.Records)
	}

	updateRecords(admin, people.ID, api.RecordPatch{ID: person.ID, Values: map[string]any{number.ID.String(): 0}})
	page = query(admin, tasks.ID, api.RecordsQuery{FieldIds: []uuid.UUID{formula.ID, lookup.ID}})
	if row := page.Records[0]; row.Errors[lookup.ID.String()].Code != "divisionByZero" ||
		row.Values[lookup.ID.String()] != nil || len(row.Errors) != 1 {
		t.Fatalf("linked error projection: %+v", row)
	}
}
