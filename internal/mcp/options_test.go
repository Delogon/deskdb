package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

// Filters and writes resolve an option with one rule: the exact name, then the
// name in any letter case, then the id.
func TestSelectOptionsResolveTheSameInFiltersAndWrites(t *testing.T) {
	f := tables.Field{
		Name: "Status", Type: fieldtypes.SingleSelect,
		Options: json.RawMessage(`{"options":[{"id":"abc12345","name":"Done"},{"id":"def67890","name":"Open"}]}`),
	}
	for _, label := range []string{"Done", "done", " DONE ", "abc12345"} {
		id, msg := optionByLabel(f, label)
		if id != "abc12345" || msg != "" {
			t.Errorf("write %q = %q, %q", label, id, msg)
		}
		got, err := selectValueIn(f, label)
		if err != nil || got != "abc12345" {
			t.Errorf("filter %q = %v, %v", label, got, err)
		}
	}
	if _, msg := optionByLabel(f, "Later"); !strings.Contains(msg, "'Later' is not an option of this field. Options: Done, Open.") {
		t.Errorf("write error: %q", msg)
	}
	if _, err := selectValueIn(f, "Later"); err == nil || !strings.Contains(err.Error(), "'Later' is not an option of field 'Status'. Options: Done, Open.") {
		t.Errorf("filter error: %v", err)
	}
}
