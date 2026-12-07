package transfer

import (
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

func TestValidatePlanCatchesColumnMistakes(t *testing.T) {
	src := ParsedSource{Headers: []string{"a", "b"}}
	f := uuid.New()
	for name, cols := range map[string][]api.ImportColumnMap{
		"outside":   {{Index: 2, Action: "skip"}},
		"twice":     {{Index: 0, Action: "skip"}, {Index: 0, Action: "skip"}},
		"no field":  {{Index: 0, Action: "map"}},
		"same":      {{Index: 0, Action: "map", FieldID: &f}, {Index: 1, Action: "map", FieldID: &f}},
		"bad":       {{Index: 0, Action: "drop"}},
		"nothing":   {{Index: 0, Action: "skip"}},
		"no column": nil,
	} {
		if _, err := validatePlan(api.ImportPlan{Columns: cols}, src); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	shape, err := validatePlan(api.ImportPlan{Columns: []api.ImportColumnMap{{Index: 0, Action: "create"}, {Index: 1, Action: "skip"}}}, src)
	if err != nil || !shape.needsSchemaChange || shape.activeCount != 1 {
		t.Fatalf("shape %+v, %v", shape, err)
	}
}

// prepareRows is pure: row numbers, the error cap and the skipped count come
// out of it without a database.
func TestPrepareRowsNumbersRowsAndCapsErrors(t *testing.T) {
	types := fieldtypes.NewRegistry()
	num := tables.Field{ID: uuid.New(), Name: "n", Type: fieldtypes.Number, Required: true}
	tbl := tables.Table{Fields: []tables.Field{num}}
	var rows [][]string
	rows = append(rows, []string{"1"}, []string{""}) // a valid row, an empty one
	for range maxRowErrors + 5 {
		rows = append(rows, []string{"x"})
	}
	valid, errs, skipped := prepareRows(rowPrep{
		t: tbl, src: ParsedSource{HasHeader: true, Headers: []string{"n"}, Rows: rows, Locale: LocaleSettings{Locale: "en", DecimalSeparator: "."}},
		plan:      api.ImportPlan{Mode: "append"},
		mappings:  []activeMapping{{colIndex: 0, header: "n", field: num}},
		fieldType: types.Get, writable: func(tables.Field) bool { return true },
	})
	if len(valid) != 1 || valid[0].lineNum != 2 {
		t.Fatalf("valid rows %+v", valid)
	}
	if len(errs) != maxRowErrors || errs[0].Row != 4 || errs[0].Column != "n" {
		t.Fatalf("%d errors, first %+v", len(errs), errs[0])
	}
	if skipped != len(rows)-1 {
		t.Fatalf("skipped %d, want %d", skipped, len(rows)-1)
	}
}

// Every field type with an export form is in the codec table, and a type
// without a codec still converts as trimmed text.
func TestCellCodecTableCoversTheExportedTypes(t *testing.T) {
	for _, id := range []fieldtypes.ID{
		fieldtypes.Number, fieldtypes.AutoNumber, fieldtypes.Rating, fieldtypes.Checkbox, fieldtypes.Date,
		fieldtypes.DateTime, fieldtypes.CreatedTime, fieldtypes.LastModifiedTime, fieldtypes.SingleSelect,
		fieldtypes.MultiSelect, fieldtypes.Collaborator, fieldtypes.CreatedBy, fieldtypes.LastModifiedBy,
		fieldtypes.Attachment, fieldtypes.Link,
	} {
		if c, ok := cellCodecs[id]; !ok || c.text == nil {
			t.Errorf("%s has no text export", id)
		}
	}
}
