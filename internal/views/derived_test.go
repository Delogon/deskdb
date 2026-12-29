package views

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

func TestDropDerivedUses(t *testing.T) {
	amount, quantity := uuid.New(), uuid.New()
	table := tables.Table{Fields: []tables.Field{
		{ID: amount, Type: fieldtypes.Formula, Options: json.RawMessage(`{"resultType":"number","derived":true}`)},
		{ID: quantity, Type: fieldtypes.Number},
	}}
	config := func(id uuid.UUID) string {
		f := `"fieldId":"` + id.String() + `"`
		gt := `{"operator":"gt",` + f + `,"value":1}`
		return `"sorts":[{` + f + `,"direction":"asc"}],"groups":[{` + f + `,"direction":"asc"}],"summaries":[{` + f + `,"operator":"sum"}],
			"filter":{"operator":"and","args":[` + gt + `]},"colorRules":[{"color":"#ff0000","filter":` + gt + `}]`
	}
	dropped, err := dropDerivedUses(table, json.RawMessage(`{`+config(amount)+`}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(dropped), amount.String()) {
		t.Errorf("the configuration still uses the derived formula: %s", dropped)
	}
	kept, err := dropDerivedUses(table, json.RawMessage(`{`+config(quantity)+`}`))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(kept), quantity.String()); n != 5 {
		t.Errorf("%d of 5 uses of a plain field are left: %s", n, kept)
	}
}
