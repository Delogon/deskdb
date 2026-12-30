package pages

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

// namesProps has an id of every kind and in every place.
type namesProps struct {
	TableID  uuid.UUID    `json:"tableId" ref:"table"`
	FieldIDs []uuid.UUID  `json:"fieldIds,omitempty" ref:"field" of:"tableId"`
	GroupBy  *uuid.UUID   `json:"groupBy,omitempty" ref:"field" of:"tableId"`
	ViewID   *uuid.UUID   `json:"viewId,omitempty" ref:"view"`
	Page     string       `json:"page,omitempty"` // so pageId needs another name
	PageID   *uuid.UUID   `json:"pageId,omitempty" ref:"page"`
	AutoID   *uuid.UUID   `json:"automationId,omitempty" ref:"automation"`
	Filter   *api.Filter  `json:"filter,omitempty" of:"tableId"`
	Sort     []api.Sort   `json:"sort,omitempty" of:"tableId"`
	Values   []namesValue `json:"values,omitempty"`
}

type namesValue struct {
	FieldID uuid.UUID `json:"fieldId" ref:"field" of:"tableId"`
	Value   any       `json:"value,omitempty" of:"fieldId"`
}

func init() {
	Define(Def[namesProps]{Name: "zz_names", Summary: "A block of the tests.", Example: namesProps{
		TableID: uuid.UUID{15: 1}, FieldIDs: []uuid.UUID{{15: 2}}, AutoID: &uuid.UUID{15: 3}}})
}

type namesFixture struct {
	dir                                              *Directory
	tasks, notes, title, status, openTasks, home, on uuid.UUID
}

func newNamesFixture() *namesFixture {
	f := &namesFixture{tasks: uuid.New(), notes: uuid.New(), title: uuid.New(), status: uuid.New(), openTasks: uuid.New(), home: uuid.New(), on: uuid.New()}
	list := map[uuid.UUID]tables.Table{
		f.tasks: {ID: f.tasks, Name: "Tasks", Fields: []tables.Field{
			{ID: f.title, Name: "Title", Type: fieldtypes.Text},
			{ID: f.status, Name: "Status", Type: fieldtypes.SingleSelect, Options: json.RawMessage(`{"options":[{"id":"o1","name":"Open"},{"id":"o2","name":"Done"}]}`)},
		}},
		f.notes: {ID: f.notes, Name: "Notes"},
	}
	f.dir = &Directory{
		Tables: []Named{{f.tasks, "Tasks"}, {f.notes, "Notes"}},
		Views:  []NamedView{{Named{f.openTasks, "Open"}, f.tasks}, {Named{f.on, "Open"}, f.notes}},
		Pages:  []Named{{f.home, "Home"}, {uuid.New(), "Twice"}, {uuid.New(), "Twice"}},
		Table:  func(id uuid.UUID) (tables.Table, bool) { t, ok := list[id]; return t, ok },
	}
	return f
}

func (f *namesFixture) resolve(t *testing.T, props string) (namesProps, []Problem) {
	t.Helper()
	blocks, problems := f.dir.ResolveBlocks([]Block{{Type: "zz_names", Props: json.RawMessage(props)}})
	if blocks[0].ID != "b1" {
		t.Fatalf("the block has the id %q", blocks[0].ID)
	}
	typ, _ := TypeOf("zz_names")
	p, err := typ.Decode(blocks[0].Props)
	if err != nil {
		t.Fatalf("%s: %v", blocks[0].Props, err)
	}
	return *p.(*namesProps), problems
}

func TestNamesBecomeIDsAndComeBack(t *testing.T) {
	f := newNamesFixture()
	p, problems := f.resolve(t, `{"table":"tasks","fields":["Title","Status"],"groupByName":"Status","view":"Open","pageIdName":"Home","page":"text",
		"filter":{"operator":"and","args":[{"operator":"eq","field":"Status","value":"open"},{"operator":"eq","field":"Status","value":{"var":"s"}},{"operator":"contains","fieldId":"Title","value":"Open"}]},
		"sort":[{"field":"Title","direction":"asc"}],
		"values":[{"field":"Status","value":"Done"},{"field":"Title","value":"Done"}]}`)
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	args := p.Filter.Args
	if p.TableID != f.tasks || p.FieldIDs[1] != f.status || *p.GroupBy != f.status || *p.ViewID != f.openTasks || *p.PageID != f.home || p.Page != "text" ||
		*args[0].FieldID != f.status || args[0].Value != "o1" || args[2].Value != "Open" || *args[2].FieldID != f.title ||
		p.Sort[0].FieldID != f.title || p.Values[0].Value != "o2" || p.Values[1].Value != "Done" {
		t.Fatalf("%+v", p)
	}
	if name, ok := VarName(args[1].Value); !ok || name != "s" {
		t.Fatalf("the variable: %v", args[1].Value)
	}

	// What an agent reads has both, and may be written back as it is.
	raw, _ := json.Marshal(p)
	named := f.dir.NameBlock(Block{Type: "zz_names", Props: raw})
	for _, want := range []string{`"table":"Tasks"`, `"fields":["Title","Status"]`, `"view":"Open"`, `"pageIdName":"Home"`, `"value":"Open"`, `"field":"Status"`, f.tasks.String()} {
		if !strings.Contains(string(named.Props), want) {
			t.Errorf("%s is not in %s", want, named.Props)
		}
	}
	again, problems := f.resolve(t, string(named.Props))
	back, _ := json.Marshal(again)
	if len(problems) != 0 || string(back) != string(raw) {
		t.Fatalf("%v\n%s\n%s", problems, back, raw)
	}
}

func TestNamesThatDoNotResolveAreProblems(t *testing.T) {
	f := newNamesFixture()
	for props, want := range map[string]string{
		`{"table":"Taskz"}`:                                                            `unknown_table props.tableId Block b1 (zz_names): tableId names the table "Taskz", which this base does not have. It has: Tasks, Notes.`,
		`{"table":"Taskz","fields":["Title"]}`:                                         `unknown_table props.tableId `,
		`{"table":"Tasks","fields":["Title","Due"]}`:                                   `unknown_field props.fieldIds[1] `,
		`{"fields":["Title"]}`:                                                         `unknown_field props.fieldIds[0] `,
		`{"table":"Tasks","pageIdName":"Twice"}`:                                       `name props.pageId `,
		`{"view":"Open"}`:                                                              `name props.viewId Block b1 (zz_names): viewId names the view "Open", and there are several. Give the id: Open of Tasks (` + f.openTasks.String() + `), Open of Notes (`,
		`{"table":"Tasks","view":"Closed"}`:                                            `unknown_view props.viewId `,
		`{"table":"Tasks","automation":"Mail"}`:                                        `unknown_automation props.automationId `,
		`{"tableId":"` + f.tasks.String() + `","table":"Notes"}`:                       `name props.tableId Block b1 (zz_names): tableId is the table "Tasks", but table says "Notes". Give only one of them.`,
		`{"table":"Tasks","fieldIds":[],"fields":["Title"]}`:                           `name props.fieldIds `,
		`{"table":"Tasks","filter":{"operator":"eq","field":"Status","value":"Late"}}`: `filter props.filter.value Block b1 (zz_names): "Late" is not an option of the field "Status". Its options: Open, Done.`,
	} {
		_, problems := f.resolve(t, props)
		if len(problems) != 1 {
			t.Errorf("%s: %+v", props, problems)
			continue
		}
		p := problems[0]
		if got := p.Code + " " + p.Path + " " + p.Message; p.BlockID != "b1" || !strings.HasPrefix(got, want) {
			t.Errorf("%s: %s", props, got)
		}
	}
	// Odd shapes are left for the checks, and nothing panics.
	for _, props := range []string{`null`, `[]`, `{"tableId":7}`, `{"fields":"Title"}`, `{"filter":[1]}`, `{"filter":{"args":[1,{"field":7}]}}`, `{"sort":{}}`, `{"values":[null]}`, `x`} {
		f.dir.ResolveBlocks([]Block{{Type: "zz_names", Props: json.RawMessage(props)}, {Type: "nope", Props: json.RawMessage(props)}})
		f.dir.NameBlock(Block{Type: "zz_names", Props: json.RawMessage(props)})
	}
}

func TestVariablesTakeNames(t *testing.T) {
	f := newNamesFixture()
	vars, problems := f.dir.ResolveVariables([]DraftVariable{
		{Name: "status", Type: VarSelect, Table: "Tasks", Field: "Status", Default: json.RawMessage(`["Open","o2"]`)},
		{Name: "day", Type: VarDate, Default: json.RawMessage(`"2026-01-31"`)},
		{Name: "bad", Type: VarRecord, Table: "Nope"},
	})
	if len(problems) != 1 || problems[0].Path != "variables[2].tableId" || !strings.HasPrefix(problems[0].Message, "Variable bad: ") {
		t.Fatalf("%+v", problems)
	}
	if *vars[0].FieldID != f.status || string(vars[0].Default) != `["o1","o2"]` || string(vars[1].Default) != `"2026-01-31"` {
		t.Fatalf("%+v", vars)
	}
	named := f.dir.NameVariables(vars)
	if named[0].Table != "Tasks" || named[0].Field != "Status" || string(named[0].Default) != `["Open","Done"]` || named[0].TableID != f.tasks.String() {
		t.Fatalf("%+v", named[0])
	}
}

func TestOperationsTakeNames(t *testing.T) {
	f := newNamesFixture()
	stale := json.RawMessage(`{"tableId":"` + f.tasks.String() + `","filter":{"operator":"eq","fieldId":"` + f.status.String() + `","value":"gone"}}`)
	doc := Document{Version: 1, Blocks: []Block{
		{ID: "b1", Type: "zz_names", Props: json.RawMessage(`{"tableId":"` + f.tasks.String() + `"}`)},
		{ID: "b2", Type: "zz_names", Props: stale},
	}}
	next, touched, problems := f.dir.ApplyNamed(doc, []Operation{
		// The name takes the place of the id that the block has.
		{Op: OpSet, BlockID: "b1", Props: json.RawMessage(`{"table":"Notes"}`)},
		{Op: OpAdd, Block: &Block{Type: "zz_names", Props: json.RawMessage(`{"table":"Notes"}`)}},
		{Op: OpSet, BlockID: "b3", Props: json.RawMessage(`{"table":"Tasks","fields":["Title"]}`)},
	})
	if len(problems) != 0 || !touched["b1"] || !touched["b3"] || touched["b2"] {
		t.Fatalf("%+v %v", problems, touched)
	}
	if !strings.Contains(string(next.Blocks[0].Props), f.notes.String()) || string(next.Blocks[1].Props) != string(stale) ||
		!strings.Contains(string(next.Blocks[2].Props), f.title.String()) {
		t.Fatalf("%+v", next.Blocks)
	}
	if string(doc.Blocks[0].Props) != `{"tableId":"`+f.tasks.String()+`"}` {
		t.Fatal("the document given was changed")
	}
}

func TestExamplesHaveNames(t *testing.T) {
	typ, _ := TypeOf("zz_names")
	if got, want := string(typ.NamedExample()), `{"automationId":"00000000-0000-0000-0000-000000000003","fields":["Field 2"],"table":"Table 1"}`; got != want {
		t.Fatalf("%s", got)
	}
}
