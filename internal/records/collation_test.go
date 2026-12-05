package records

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
)

// The collation applies to the ORDER BY of text and to the comparison that
// pages continue with, and to nothing else (M5-S10).
func TestCompileCollation(t *testing.T) {
	s, table := testService(t)
	const collate = ` COLLATE "de-x-icu"`

	t.Run("a text sort and its cursor use the collation", func(t *testing.T) {
		q := Query{Sorts: []api.Sort{{FieldID: nameID}}, collation: "de-x-icu"}
		first, err := s.compile(table, q, 200, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := ` ORDER BY ((` + col("name") + `)` + collate + `) ASC NULLS LAST, ` + col("id") + ` ASC LIMIT $1`
		if !strings.HasSuffix(first.sql, want) {
			t.Errorf("ORDER BY\n got  %s\n want %s", first.sql[len(selectList):], want)
		}
		next, err := s.compile(table, q, 200, &pageCursor{K: []json.RawMessage{json.RawMessage(`"Äpfel"`)}, ID: tableID})
		if err != nil {
			t.Fatal(err)
		}
		// The cursor compares in the same order the rows are sorted in, or a
		// page would repeat or skip rows.
		if n := strings.Count(next.sql, collate); n != 4 { // the cursor compares three ways, the ORDER BY once
			t.Errorf("%d uses of the collation in\n%s", n, next.sql)
		}
	})

	t.Run("other fields are not collated", func(t *testing.T) {
		q := Query{Sorts: []api.Sort{{FieldID: priceID}, {FieldID: statusID}, {FieldID: notesID}}, collation: "de-x-icu"}
		got, err := s.compile(table, q, 200, nil)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(got.sql, "COLLATE") {
			t.Errorf("a number, a select and a time were collated:\n%s", got.sql)
		}
	})

	t.Run("without a collation the statement is what it was", func(t *testing.T) {
		got, err := s.compile(table, Query{Sorts: []api.Sort{{FieldID: nameID}}}, 200, nil)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(got.sql, "COLLATE") {
			t.Errorf("unexpected COLLATE:\n%s", got.sql)
		}
	})

	t.Run("equality and contains in a filter are not collated", func(t *testing.T) {
		for _, op := range []string{"eq", "neq", "contains"} {
			got, err := s.compile(table, Query{collation: "de-x-icu", Filter: &api.Filter{
				Operator: op, FieldID: &nameID, Value: "Äpfel",
			}}, 200, nil)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(got.sql, "COLLATE") {
				t.Errorf("%s was collated:\n%s", op, got.sql)
			}
		}
	})
}
