package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSchemaShapeKeysRoundTripWithUnknownKeys(t *testing.T) {
	in := `{"version":1,"base":{"id":"b","name":"B"},"tables":[{"id":"t","name":"R","fields":[
		{"id":"f","name":"At","type":"dateTime","primary":true,"embedding":true,"hierarchy":true,"later":1}],"views":[],
		"storage":{"kind":"time_series","timeField":"At","seriesFields":["Dev"],"partitionWidth":"day","dedupe":true,"retentionDays":30,"summaryOf":"X","next":{"a":1}}}]}`
	file, err := ParseSchema([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	st := file.Tables[0].Storage
	if st == nil || st.Kind != "time_series" || st.TimeField != "At" || st.RetentionDays == nil || *st.RetentionDays != 30 || !st.Dedupe || st.SummaryOf != "X" {
		t.Fatalf("storage %+v", st)
	}
	out, _ := json.Marshal(file)
	for _, want := range []string{`"next":{"a":1}`, `"later":1`, `"embedding":true`, `"hierarchy":true`, `"retentionDays":30`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("written file lacks %s: %s", want, out)
		}
	}
}

func TestDiffShowsStorageHierarchyAndEmbedding(t *testing.T) {
	days := 7
	file := SchemaFile{Tables: []SchemaTable{{ID: "t", Name: "R", Fields: []SchemaField{{ID: "f", Name: "P", Type: "link"}, {ID: "g", Name: "N", Type: "text"}}}}}
	live := SchemaFile{Tables: []SchemaTable{{ID: "t", Name: "R", Storage: &SchemaStorage{Kind: "time_series", TimeField: "At", RetentionDays: &days},
		Fields: []SchemaField{{ID: "f", Name: "P", Type: "link", Hierarchy: true}, {ID: "g", Name: "N", Type: "text", Embedding: true}}}}}
	var got []string
	for _, c := range DiffSchema(file, live) {
		got = append(got, c.String())
	}
	all := strings.Join(got, "\n")
	for _, want := range []string{"storage standard -> time_series", "time field  -> At", "retention days none -> 7", "hierarchy false -> true", "embedding false -> true"} {
		if !strings.Contains(all, want) {
			t.Errorf("diff lacks %q:\n%s", want, all)
		}
	}
}

func TestPlanApplyOnlyAddsAndNamesWhatAPersonConfirms(t *testing.T) {
	days := 90
	file := SchemaFile{Tables: []SchemaTable{
		{Name: "New", Fields: []SchemaField{{Name: "Name", Type: "text", Primary: true}, {Name: "Parent", Type: "link", Hierarchy: true}, {Name: "Notes2", Type: "text", Embedding: true}}},
		{ID: "t1", Name: "Old", Storage: &SchemaStorage{Kind: "time_series", RetentionDays: &days}, Fields: []SchemaField{{ID: "f1", Name: "Name", Type: "text"}, {Name: "Added", Type: "number"}}},
		{Name: "Sum", Storage: &SchemaStorage{Kind: "summary", SummaryOf: "Old"}},
	}}
	live := SchemaFile{Tables: []SchemaTable{{ID: "t1", Name: "Old", Fields: []SchemaField{{ID: "f1", Name: "Name", Type: "text"}, {ID: "f2", Name: "Gone", Type: "text"}}}}}
	p := PlanApply(file, live)
	var steps []string
	for _, s := range p.Steps {
		steps = append(steps, s.String())
	}
	if got := strings.Join(steps, "|"); got != "+ table New|+ field New.Parent (link)|+ field New.Notes2 (text)|+ field Old.Added (number)" {
		t.Errorf("steps %s", got)
	}
	person := strings.Join(p.NeedsPerson, "\n")
	for _, want := range []string{"Notes2: searchable by meaning", "table Old: storage standard -> time_series is a conversion", "Sum is a summary of Old"} {
		if !strings.Contains(person, want) {
			t.Errorf("needs a person lacks %q:\n%s", want, person)
		}
	}
	if len(p.Differs) != 0 && strings.Contains(strings.Join(p.Differs, "\n"), "Sum") {
		t.Errorf("a summary table was planned: %v", p.Differs)
	}
}
