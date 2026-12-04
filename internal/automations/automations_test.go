package automations

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
)

func TestTemplatesAndReferencesReadTheRunData(t *testing.T) {
	data := map[string]any{
		"trigger": map[string]any{
			"record": map[string]any{
				"id":     "r1",
				"values": map[string]any{"f1": "Ada", "f2": 3.5, "f3": []any{"a", "b"}},
			},
		},
		"steps": []any{map[string]any{"record": map[string]any{"id": "r2"}}},
	}
	cases := []struct {
		value api.AutomationValue
		want  any
	}{
		{api.AutomationValue{Value: 7.0}, 7.0},
		{api.AutomationValue{Ref: "trigger.record.id"}, "r1"},
		{api.AutomationValue{Ref: "trigger.record.values.f2"}, 3.5},
		{api.AutomationValue{Ref: "steps.0.record.id"}, "r2"},
		{api.AutomationValue{Ref: "steps.3.record.id"}, nil},
		{api.AutomationValue{Ref: "trigger.record.values.missing"}, nil},
		{api.AutomationValue{Template: "Hi {{ trigger.record.values.f1 }}, {{trigger.record.values.f2}} [{{trigger.record.values.f3}}]{{nothing}}"},
			"Hi Ada, 3.5 [a, b]"},
	}
	for _, c := range cases {
		if got := resolve(data, c.value); !jsonEqual(got, c.want) {
			t.Errorf("%+v: got %v, want %v", c.value, got, c.want)
		}
	}
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func TestTemplateRefs(t *testing.T) {
	refs, err := templateRefs("{{a.b}} and {{ c }} but not { d }")
	if err != nil || !slices.Equal(refs, []string{"a.b", "c"}) {
		t.Fatalf("got %v, %v", refs, err)
	}
	if _, err := templateRefs("open {{a.b"); err == nil {
		t.Fatal("an unclosed reference was accepted")
	}
	if _, err := templateRefs("empty {{ }}"); err == nil {
		t.Fatal("an empty reference was accepted")
	}
}

func TestLoopProtectionCountsTheAutomationsOwnRuns(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	cases := []struct {
		chain     []uuid.UUID
		loopLimit int
		want      bool
	}{
		{nil, 0, true},                                      // a write by a person
		{[]uuid.UUID{b}, 0, true},                           // another automation's write
		{[]uuid.UUID{a}, 0, false},                          // its own write
		{[]uuid.UUID{a}, 1, true},                           // allowed once more
		{[]uuid.UUID{a, b, a}, 1, false},                    // through another automation
		{[]uuid.UUID{a, a, b, a}, 3, true},                  // within its limit
		{slices.Repeat([]uuid.UUID{b}, MaxChain), 5, false}, // the chain is at its longest
	}
	for i, c := range cases {
		if got := allowed(c.chain, a, c.loopLimit); got != c.want {
			t.Errorf("case %d: allowed = %v, want %v", i, got, c.want)
		}
	}
}

func TestRecordTriggersFireForTheirWrites(t *testing.T) {
	table, status, notes := uuid.New(), uuid.New(), uuid.New()
	record := uuid.New()
	w := records.Writes{TableID: table}
	update := records.Write{RecordID: record, Action: records.WriteUpdate, Changes: []records.Change{
		{FieldID: notes, Old: json.RawMessage(`"old"`), New: json.RawMessage(`"new"`)},
	}}
	create := records.Write{RecordID: record, Action: records.WriteCreate}
	restore := records.Write{RecordID: record, Action: records.WriteRestore}
	link := records.Write{RecordID: record, Action: records.WriteLink}
	remove := records.Write{RecordID: record, Action: records.WriteDelete, Changes: []records.Change{
		{FieldID: notes, Old: json.RawMessage(`"gone"`)},
	}}

	created := recordTrigger{kind: TriggerRecordCreated}
	updated := recordTrigger{kind: TriggerRecordUpdated}
	deleted := recordTrigger{kind: TriggerRecordDeleted}
	def := api.AutomationTrigger{TableID: &table}
	onStatus := api.AutomationTrigger{TableID: &table, FieldIDs: []uuid.UUID{status}}

	check := func(name string, tr recordTrigger, def api.AutomationTrigger, r records.Write, want bool) map[string]any {
		t.Helper()
		data, ok := tr.Fires(def, w, r)
		if ok != want {
			t.Fatalf("%s: fires = %v, want %v", name, ok, want)
		}
		return data
	}
	check("create", created, def, create, true)
	check("restore", created, def, restore, true)
	check("update as create", created, def, update, false)
	data := check("update", updated, def, update, true)
	if got := lookup(data, "previous.values."+notes.String()); got != "old" {
		t.Fatalf("previous value %v, want old", got)
	}
	check("link", updated, def, link, true)
	check("update of another field", updated, onStatus, update, false)
	check("create as update", updated, def, create, false)
	data = check("delete", deleted, def, remove, true)
	if got := lookup(data, "record.values."+notes.String()); got != "gone" {
		t.Fatalf("deleted value %v, want gone", got)
	}
	if got := lookup(data, "record.id"); got != record.String() {
		t.Fatalf("deleted record id %v", got)
	}

	form, other := uuid.New(), uuid.New()
	ft := formTrigger{}
	if _, ok := ft.Fires(api.AutomationTrigger{ViewID: &form}, records.Writes{TableID: table, FormID: &form}, create); !ok {
		t.Fatal("a submission of the form did not fire")
	}
	if _, ok := ft.Fires(api.AutomationTrigger{ViewID: &form}, records.Writes{TableID: table, FormID: &other}, create); ok {
		t.Fatal("a submission of another form fired")
	}
	if _, ok := ft.Fires(api.AutomationTrigger{ViewID: &form}, w, create); ok {
		t.Fatal("a record created without a form fired")
	}
}

func TestSchedulesValidateAndFireInTheirZone(t *testing.T) {
	tr := scheduleTrigger{}
	bad := []api.AutomationSchedule{
		{},
		{Cron: "0 9 * * *", IntervalMinutes: 10},
		{IntervalMinutes: 1},
		{Cron: "61 * * * *"},
		{Cron: "0 9 * * *", TimeZone: "Mars/Olympus"},
		{Cron: "0 9 * * *", TimeZone: "Local"},
		{Cron: "@every 1m"},
	}
	for _, sc := range bad {
		def := api.AutomationTrigger{Type: TriggerSchedule, Schedule: &sc}
		if err := tr.Validate(t.Context(), nil, &def); err == nil {
			t.Errorf("%+v was accepted", sc)
		}
	}
	table := uuid.New()
	def := api.AutomationTrigger{Type: TriggerSchedule, TableID: &table, Schedule: &api.AutomationSchedule{Cron: "0 9 * * *", TimeZone: "Europe/Berlin"}}
	if err := tr.Validate(t.Context(), nil, &def); err != nil {
		if _, zerr := time.LoadLocation("Europe/Berlin"); zerr != nil {
			t.Skip("no time zone database")
		}
		t.Fatal(err)
	}
	if def.TableID != nil {
		t.Fatal("a schedule kept a table")
	}
	from := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	next, err := tr.Next(def, from)
	if err != nil || !next.Equal(time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC)) {
		t.Fatalf("next %s, %v", next, err)
	}

	every := api.AutomationTrigger{Type: TriggerSchedule, Schedule: &api.AutomationSchedule{IntervalMinutes: 15}}
	if err := tr.Validate(t.Context(), nil, &every); err != nil {
		t.Fatal(err)
	}
	if next, _ := tr.Next(every, from); !next.Equal(from.Add(15 * time.Minute)) {
		t.Fatalf("interval next %s", next)
	}
}

func TestStepErrorsSayWhatWentWrong(t *testing.T) {
	cases := map[error]string{
		kernel.Invalid("The value is too long."):           "The value is too long.",
		kernel.NotFound("record"):                          "The record does not exist.",
		kernel.Forbidden("Your role does not allow this."): "The automation's owner may not do this: Your role does not allow this.",
		errors.New("connection reset"):                     "An unexpected error occurred.",
	}
	for err, want := range cases {
		if got := stepError(err); got != want {
			t.Errorf("%v: got %q, want %q", err, got, want)
		}
	}
}
