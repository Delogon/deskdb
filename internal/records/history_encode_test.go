package records

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
)

func TestAppendChangesMatchesJSONMarshal(t *testing.T) {
	target := uuid.New()
	cases := [][]historyChange{
		nil,
		{},
		{{Field: uuid.New(), Type: fieldtypes.ID("text"), New: json.RawMessage(`"Ada \"L\" <b>"`)}},
		{
			{Field: uuid.New(), Type: fieldtypes.ID("number"), Old: json.RawMessage(`1`), New: json.RawMessage(`2.5`)},
			{Field: uuid.New(), Type: fieldtypes.ID("singleSelect"), Old: json.RawMessage(`"a"`),
				Options: []fieldtypes.SelectOption{{ID: "a", Name: "A & B", Color: "red"}}},
			{Field: uuid.New(), Type: fieldtypes.ID("link"), New: json.RawMessage(`["x","y"]`), Target: &target},
		},
	}
	for i, c := range cases {
		list := c
		if list == nil {
			list = []historyChange{}
		}
		want, err := json.Marshal(list)
		if err != nil {
			t.Fatal(err)
		}
		got, err := appendChanges(nil, c)
		if err != nil {
			t.Fatal(err)
		}
		var a, b any
		if err := json.Unmarshal(want, &a); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(got, &b); err != nil {
			t.Fatalf("case %d: invalid JSON %s: %v", i, got, err)
		}
		wa, _ := json.Marshal(a)
		wb, _ := json.Marshal(b)
		if string(wa) != string(wb) {
			t.Fatalf("case %d:\n got %s\nwant %s", i, got, want)
		}
	}
}

func benchChanges() []historyChange {
	return []historyChange{
		{Field: uuid.New(), Type: fieldtypes.ID("text"), New: json.RawMessage(`"Row 1"`)},
		{Field: uuid.New(), Type: fieldtypes.ID("number"), New: json.RawMessage(`1`)},
		{Field: uuid.New(), Type: fieldtypes.ID("checkbox"), New: json.RawMessage(`true`)},
		{Field: uuid.New(), Type: fieldtypes.ID("longText"), New: json.RawMessage(`"Imported from a spreadsheet with a few words in it"`)},
	}
}

// BenchmarkHistoryEncodeMarshal is what writeHistory used to do per row.
func BenchmarkHistoryEncodeMarshal(b *testing.B) {
	changes := benchChanges()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := json.Marshal(changes); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkHistoryEncodeAppend is what it does now.
func BenchmarkHistoryEncodeAppend(b *testing.B) {
	changes := benchChanges()
	var buf []byte
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		var err error
		if buf, err = appendChanges(buf[:0], changes); err != nil {
			b.Fatal(err)
		}
	}
}
