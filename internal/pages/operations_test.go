package pages

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

type innerProps struct {
	Title   string      `json:"title,omitempty"`
	TableID uuid.UUID   `json:"tableId" ref:"table"`
	Fields  []uuid.UUID `json:"fieldIds,omitempty" ref:"field" of:"tableId"`
	Filter  *api.Filter `json:"filter,omitempty" of:"tableId"`
	Sort    []api.Sort  `json:"sort,omitempty" of:"tableId"`
}

func init() { Define(Def[innerProps]{Name: "zz_inner"}) }

func raw(v any) json.RawMessage {
	out, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return out
}

func ids(doc Document) string {
	var out []string
	for _, b := range doc.Blocks {
		out = append(out, b.ID)
	}
	return strings.Join(out, " ")
}

func TestApplyLeavesOutWhatCannotRun(t *testing.T) {
	at := func(n int) *int { return &n }
	before := Document{Version: 1, Blocks: []Block{
		{ID: "b1", Type: "text", W: 12, H: 1, Props: raw(map[string]any{"markdown": "a", "x": 1})},
		{ID: "b7", Type: "text", Y: 1, W: 12, H: 1},
	}}
	doc, problems := Apply(before, []Operation{
		{Op: OpAdd, Block: &Block{Type: "divider", Y: 5}},
		{Op: OpAdd},
		{Op: OpSet, BlockID: "b1", Props: raw(map[string]any{"markdown": "b", "x": nil})},
		{Op: OpSet, BlockID: "b1", Props: raw([]int{1})},
		{Op: OpMove, BlockID: "b7"},
		{Op: OpMove, BlockID: "b7", Y: at(9)},
		{Op: OpRemove, BlockID: "gone"},
		{Op: "swap"},
	})
	if got := ids(doc); got != "b1 b7 b8" {
		t.Fatalf("blocks %s", got)
	}
	if string(doc.Blocks[0].Props) != `{"markdown":"b"}` || doc.Blocks[1].Y != 9 {
		t.Fatalf("after the operations: %s, y %d", doc.Blocks[0].Props, doc.Blocks[1].Y)
	}
	paths := []string{}
	for _, p := range problems {
		paths = append(paths, p.Path)
		if p.Code != CodeOperation || !strings.HasSuffix(p.Message, ".") {
			t.Errorf("problem %+v", p)
		}
	}
	if want := []string{"operations[1]", "operations[3]", "operations[4]", "operations[6]", "operations[7]"}; !reflect.DeepEqual(paths, want) {
		t.Fatalf("problems at %v, want %v", paths, want)
	}
	if string(before.Blocks[0].Props) != `{"markdown":"a","x":1}` || before.Blocks[1].Y != 1 {
		t.Fatal("the operations changed the document they were given")
	}
}

func TestNormalizeWritesADocumentOneWay(t *testing.T) {
	id := uuid.New()
	doc := normalize(Document{Version: 1, Blocks: []Block{
		{Type: "zz_inner", Y: 2, Props: json.RawMessage(`{ "tableId": "` + strings.ToUpper(id.String()) + `", "filter": {"operator":"gt","value":12345678901234567890} }`)},
		{ID: "b1", Type: "nope", Y: 1, X: 6},
		{ID: "b2", Type: "zz_inner", Y: 1, Props: json.RawMessage(`{"other":1}`)},
	}})
	if got := ids(doc); got != "b2 b1 b3" {
		t.Fatalf("blocks %s", got)
	}
	if got := string(doc.Blocks[2].Props); !strings.Contains(got, id.String()) || !strings.Contains(got, "12345678901234567890") {
		t.Fatalf("props %s", got)
	}
	// What cannot be read stays, for the check to name.
	if string(doc.Blocks[0].Props) != `{"other":1}` || string(doc.Blocks[1].Props) != `{}` {
		t.Fatalf("props %s and %s", doc.Blocks[0].Props, doc.Blocks[1].Props)
	}
	if again := normalize(doc); !sameDocument(doc, again) {
		t.Fatal("normalizing twice changes the document")
	}
}

func TestNarrowDocumentNamesNothingHidden(t *testing.T) {
	open, shut, seen, hidden, view := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	doc := Document{Version: 1,
		Variables: []Variable{
			{Name: "a", Type: VarSelect, TableID: &open, FieldID: &hidden, Default: raw("x")},
			{Name: "b", Type: VarRecord, TableID: &open, Default: raw("y")},
		},
		Blocks: []Block{
			{ID: "b1", Type: "zz_inner", Props: raw(innerProps{TableID: open, Fields: []uuid.UUID{seen, hidden},
				Filter: &api.Filter{Operator: "eq", FieldID: &hidden, Value: "secret"}, Sort: []api.Sort{{FieldID: hidden}}})},
			{ID: "b2", Type: "zz_inner", Props: raw(innerProps{Title: "secret", TableID: shut})},
			{ID: "b3", Type: "zz_inner", Props: raw(map[string]any{"title": "secret", "viewId": view})},
		}}
	got := narrowDocument(doc, hiddenIDs{fields: map[uuid.UUID]bool{hidden: true}, sources: map[uuid.UUID]bool{shut: true, view: true}})
	text := string(raw(got))
	for what, s := range map[string]string{"the hidden field": hidden.String(), "the hidden table": shut.String(), "the hidden view": view.String(), "a value": "secret"} {
		if strings.Contains(text, s) {
			t.Errorf("the document names %s: %s", what, text)
		}
	}
	if !strings.Contains(text, seen.String()) || ids(got) != "b1 b2 b3" || string(got.Variables[1].Default) != `"y"` || got.Variables[0].Default != nil {
		t.Errorf("the document lost something: %s", text)
	}
	if !strings.Contains(string(raw(doc)), hidden.String()) {
		t.Error("the document given was changed")
	}
}

func TestValidateChecksQueriesAndRequiredProperties(t *testing.T) {
	table, field := uuid.New(), uuid.New()
	s := &Schema{
		Tables: map[uuid.UUID]tables.Table{table: {ID: table, Name: "Tasks", Fields: []tables.Field{{ID: field, Name: "Count", Type: fieldtypes.Number}}}},
		CheckQuery: func(_ tables.Table, _ []api.Sort, f *api.Filter) error {
			if f != nil && f.Value == "many" {
				return kernel.Invalid("Count is a number.")
			}
			return nil
		},
	}
	leaf := func(v any) api.Filter { return api.Filter{Operator: "eq", FieldID: &field, Value: v} }
	check := func(props any) []string {
		var out []string
		for _, p := range Validate(Document{Version: 1, Blocks: []Block{{ID: "b1", Type: "zz_inner", W: 1, H: 1, Props: raw(props)}}}, s) {
			out = append(out, p.Code)
		}
		return out
	}
	for name, c := range map[string]struct {
		props any
		want  []string
	}{
		"good":               {innerProps{TableID: table, Filter: &api.Filter{Operator: "and", Args: []api.Filter{leaf(1), leaf(map[string]any{"var": "today"})}}}, nil},
		"a wrong value":      {innerProps{TableID: table, Filter: &api.Filter{Operator: "eq", FieldID: &field, Value: "many"}}, []string{CodeFilter}},
		"a table left out":   {map[string]any{"title": "x"}, []string{CodeProps}},
		"a table of nothing": {map[string]any{"tableId": nil}, []string{CodeProps}},
		"the character NUL":  {innerProps{TableID: table, Title: "a\x00b"}, []string{CodeInvalid}},
		"its name":           {innerProps{TableID: table, Title: `a\u0000b`}, nil},
	} {
		if got := check(c.props); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestATemplateNamesNobody(t *testing.T) {
	table, owner, other := uuid.New(), uuid.New(), uuid.New()
	s := &Schema{Tables: map[uuid.UUID]tables.Table{table: {ID: table, Fields: []tables.Field{{ID: owner, Type: fieldtypes.CreatedBy}, {ID: other, Type: fieldtypes.Text}}}}}
	doc := withoutPeople(Document{Version: 1,
		Variables: []Variable{{Name: "who", Type: VarPerson, Default: raw("someone")}},
		Blocks: []Block{{ID: "b1", Type: "zz_inner", Props: raw(innerProps{TableID: table, Filter: &api.Filter{Operator: "or", Args: []api.Filter{
			{Operator: "eq", FieldID: &owner, Value: "someone"}, {Operator: "isEmpty", FieldID: &owner}, {Operator: "eq", FieldID: &other, Value: "kept"}}}})}}}, s)
	text := string(raw(doc))
	if strings.Contains(text, "someone") || !strings.Contains(text, "kept") || !strings.Contains(text, "isEmpty") {
		t.Fatalf("exported %s", text)
	}
}

// The label of a button or a number may name what it is about, so it goes when
// a part of the block is hidden, and stays when nothing is.
func TestNarrowingTakesTellingLabels(t *testing.T) {
	seen, hidden := uuid.New(), uuid.New()
	ids := hiddenIDs{fields: map[uuid.UUID]bool{hidden: true}}
	button := func(field uuid.UUID) json.RawMessage {
		return raw(map[string]any{"label": "Raise the salary", "confirm": "Raise the salary?",
			"action": map[string]any{"type": "update_record", "values": []any{map[string]any{"fieldId": field, "value": 1}}}})
	}
	metric := func(field uuid.UUID) json.RawMessage {
		return raw(map[string]any{"label": "The salary", "aggregate": map[string]any{"fn": "sum", "fieldId": field},
			"compare": map[string]any{"filter": map[string]any{"operator": "gt", "fieldId": seen, "value": 1}, "label": "A salary"}})
	}
	chart := func(field uuid.UUID) json.RawMessage {
		return raw(map[string]any{"title": "By salary", "groupBy": field})
	}
	for kind, props := range map[string]func(uuid.UUID) json.RawMessage{"button": button, "metric": metric, "chart": chart} {
		if got := string(narrowProps(kind, props(hidden), ids)); strings.Contains(strings.ToLower(got), "salary") {
			t.Errorf("%s: %s", kind, got)
		}
		if got := string(narrowProps(kind, props(seen), ids)); !strings.Contains(got, "salary") {
			t.Errorf("%s lost its text: %s", kind, got)
		}
	}
	if got := string(narrowProps("list", raw(map[string]any{"title": "People", "fieldIds": []uuid.UUID{hidden}}), ids)); !strings.Contains(got, "People") {
		t.Errorf("a list lost its title: %s", got)
	}
}

// Too many blocks are refused before anything is done with them.
func TestNormalizeLeavesTooManyBlocksAlone(t *testing.T) {
	doc := Document{Version: DocumentVersion, Blocks: make([]Block, 200_000)}
	started := time.Now()
	got := normalize(doc)
	if got.Blocks[0].ID != "" || time.Since(started) > time.Second {
		t.Fatalf("worked on %d blocks for %s", len(doc.Blocks), time.Since(started))
	}
	if problems := Validate(got, &Schema{}); !slices.ContainsFunc(problems, func(p Problem) bool { return p.Code == CodeTooManyBlocks }) {
		t.Fatalf("problems %+v", problems)
	}
	doc.Blocks = append(make([]Block, 2), Block{ID: "b999999999"})
	if got := ids(normalize(doc)); got != "b1000000000 b1000000001 b999999999" {
		t.Fatalf("ids %s", got)
	}
}
