package formulas

import "testing"

func TestCatalogueListsEveryFunction(t *testing.T) {
	cat := Catalogue()
	names := Functions()
	if len(cat) != len(names) {
		t.Fatalf("%d entries for %d functions", len(cat), len(names))
	}
	byName := map[string]FunctionInfo{}
	for i, info := range cat {
		if info.Name != names[i] {
			t.Errorf("entry %d is %s, want %s", i, info.Name, names[i])
		}
		if info.Signature == "" || info.Returns == "" {
			t.Errorf("%s: %+v", info.Name, info)
		}
		byName[info.Name] = info
	}
	for name, want := range map[string]FunctionInfo{
		"LEFT":        {Signature: "LEFT(text, number)", Returns: "text"},
		"MAX":         {Signature: "MAX(number, …)", Returns: "number"},
		"ROUND":       {Signature: "ROUND(…): 1 to 2 arguments", Returns: "depends on the arguments"},
		"CONCATENATE": {Signature: "CONCATENATE(…): 1 or more arguments", Returns: "depends on the arguments"},
		"NOW":         {Signature: "NOW()", Returns: "date and time"},
		"HOUR":        {Signature: "HOUR(date and time)", Returns: "number"},
		"YEAR":        {Signature: "YEAR(date or date and time)", Returns: "number"},
		"BLANK":       {Signature: "BLANK()", Returns: "blank"},
	} {
		got := byName[name]
		if got.Signature != want.Signature || got.Returns != want.Returns {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
}
