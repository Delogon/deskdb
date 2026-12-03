package integration

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
)

func TestRollupsThroughRecordAPI(t *testing.T) {
	s, admin, _, _, tasks, people := oneToManyBase(t)
	link := addField(admin, tasks.ID, "People", "link", linkBody(people.ID, "", ""))
	number := addField(admin, people.ID, "Amount", "number", map[string]any{"format": "decimal", "precision": 2})
	flag := addField(admin, people.ID, "Flag", "checkbox", nil)
	name := primary(admin, people)
	makeRollup := func(mode string, target api.Field) api.Field {
		return addField(admin, tasks.ID, mode, "rollup", map[string]any{"linkFieldId": link.ID, "targetFieldId": target.ID, "mode": mode})
	}
	fields := map[string]api.Field{}
	for _, mode := range []string{"count", "sum", "average", "min", "max", "uniqueCount"} {
		fields[mode] = makeRollup(mode, number)
	}
	for _, mode := range []string{"all", "any"} {
		fields[mode] = makeRollup(mode, flag)
	}
	fields["concat"] = makeRollup("concat", name)
	if !fields["sum"].Virtual || !fields["sum"].ReadOnly || fields["sum"].Sortable {
		t.Fatal("incorrect rollup metadata")
	}
	rows := addRecords(admin, people, "A", "B", "C")
	updateRecords(admin, people.ID,
		api.RecordPatch{ID: rows[0].ID, Values: map[string]any{number.ID.String(): json.Number("12345678901234567890.12"), flag.ID.String(): true}},
		api.RecordPatch{ID: rows[1].ID, Values: map[string]any{number.ID.String(): json.Number("0.10")}},
	)
	task := addRecords(admin, tasks, "Task")[0]
	updateRecords(admin, tasks.ID, api.RecordPatch{ID: task.ID, Values: map[string]any{link.ID.String(): []string{rows[1].ID.String(), rows[0].ID.String(), rows[2].ID.String()}}})
	response := getRecord(admin, tasks.ID, task.ID)
	for _, want := range []string{`"` + fields["sum"].ID.String() + `":12345678901234567890.22`, `"` + fields["average"].ID.String() + `":6172839450617283945.1100000000`, `"` + fields["min"].ID.String() + `":0.10`, `"` + fields["max"].ID.String() + `":12345678901234567890.12`, `"` + fields["concat"].ID.String() + `":"B, A, C"`, `"` + fields["count"].ID.String() + `":3`, `"` + fields["uniqueCount"].ID.String() + `":2`, `"` + fields["all"].ID.String() + `":false`, `"` + fields["any"].ID.String() + `":true`} {
		if !strings.Contains(string(response.body), want) {
			t.Fatalf("missing %s in %s", want, response.body)
		}
	}
	updateRecords(admin, people.ID, api.RecordPatch{ID: rows[1].ID, Values: map[string]any{number.ID.String(): json.Number("0.20")}})
	response = getRecord(admin, tasks.ID, task.ID)
	if !strings.Contains(string(response.body), `12345678901234567890.32`) {
		t.Fatalf("source update: %s", response.body)
	}
	admin.send(http.MethodPatch, url("tables", tasks.ID.String(), "records"), api.RecordsUpdate{Records: []api.RecordPatch{{ID: task.ID, Values: map[string]any{fields["sum"].ID.String(): 1}}}}).refused(http.StatusUnprocessableEntity, "cannot be set")
	outsider := s.stranger("rollup-outsider@example.org", "Outsider")
	outsider.send(http.MethodGet, url("tables", tasks.ID.String(), "records", task.ID.String()), nil).refused(http.StatusNotFound, "not found")
	admin.send(http.MethodDelete, url("fields", link.ID.String()), nil).refused(http.StatusConflict, "")
	updateRecords(admin, tasks.ID, api.RecordPatch{ID: task.ID, Values: map[string]any{link.ID.String(): []string{}}})
	var empty api.Record
	getRecord(admin, tasks.ID, task.ID).into(&empty)
	if empty.Values[fields["count"].ID.String()] != float64(0) || empty.Values[fields["uniqueCount"].ID.String()] != float64(0) {
		t.Fatalf("empty counts: %v", empty.Values)
	}
	if _, ok := empty.Values[fields["sum"].ID.String()]; ok {
		t.Fatal("empty sum should be absent")
	}
}

func TestRollupSelfLink(t *testing.T) {
	_, admin, _, _, tasks, _ := oneToManyBase(t)
	link := addField(admin, tasks.ID, "Related", "link", linkBody(tasks.ID, "", ""))
	rollup := addField(admin, tasks.ID, "Names", "rollup", map[string]any{"linkFieldId": link.ID, "targetFieldId": primary(admin, tasks).ID, "mode": "concat"})
	rows := addRecords(admin, tasks, "One", "Two")
	updated := updateRecords(admin, tasks.ID, api.RecordPatch{ID: rows[0].ID, Values: map[string]any{link.ID.String(): []string{rows[0].ID.String(), rows[1].ID.String()}}})
	if got := updated[0].Values[rollup.ID.String()]; got != "One, Two" {
		t.Fatalf("self link: %v", got)
	}
}
