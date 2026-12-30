package blocks

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/tables"
)

// An agent writes the default of a select field by the option's name, as it
// does for a button.
func TestAFormsDefaultTakesTheNameOfAnOption(t *testing.T) {
	table := tables.Table{ID: uuid.New(), Name: "Tasks", Fields: []tables.Field{{ID: uuid.New(), Name: "Stage",
		Type: fieldtypes.SingleSelect, Options: json.RawMessage(`{"options":[{"id":"optDone","name":"Done"}]}`)}}}
	dir := &pages.Directory{
		Tables: []pages.Named{{ID: table.ID, Name: table.Name}},
		Table:  func(id uuid.UUID) (tables.Table, bool) { return table, id == table.ID },
	}
	got, problems := dir.ResolveBlocks([]pages.Block{{Type: "form",
		Props: json.RawMessage(`{"table":"Tasks","fields":[{"field":"Stage","default":"Done"}]}`)}})
	if len(problems) != 0 || !strings.Contains(string(got[0].Props), `"optDone"`) {
		t.Fatalf("%s %+v", got[0].Props, problems)
	}
}
