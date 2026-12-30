package pages_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/pages"
	_ "github.com/Delogon/deskdb/internal/pages/blocks"
	"github.com/Delogon/deskdb/internal/tables"
)

type testProps struct {
	TableID uuid.UUID   `json:"tableId" ref:"table"`
	Fields  []uuid.UUID `json:"fieldIds,omitempty" ref:"field" of:"tableId"`
	Record  string      `json:"record,omitempty" ref:"variable"`
	Filter  *api.Filter `json:"filter,omitempty" of:"tableId"`
	Sort    []api.Sort  `json:"sort,omitempty" of:"tableId"`
	Nested  []struct {
		Field uuid.UUID `json:"fieldId" ref:"field" of:"tableId"`
	} `json:"nested,omitempty"`
}

func init() { pages.Define(pages.Def[testProps]{Name: "zz_test"}) }

func schema() (*pages.Schema, uuid.UUID, uuid.UUID) {
	table, field := uuid.New(), uuid.New()
	return &pages.Schema{
		Tables: map[uuid.UUID]tables.Table{table: {ID: table, Name: "Tasks", Fields: []tables.Field{
			{ID: field, Name: "Status", Type: fieldtypes.SingleSelect},
		}}},
	}, table, field
}

func block(id, typ string, y int, props any) pages.Block {
	raw, _ := json.Marshal(props)
	return pages.Block{ID: id, Type: typ, Y: y, W: 12, H: 1, Props: raw}
}

func codes(ps []pages.Problem) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Code
	}
	return out
}

func TestValidateReportsEachProblem(t *testing.T) {
	s, table, field := schema()
	good := testProps{TableID: table, Fields: []uuid.UUID{field}}
	for name, c := range map[string]struct {
		doc  pages.Document
		want []string
	}{
		"good": {pages.Document{Version: 1, Blocks: []pages.Block{block("b1", "heading", 0, map[string]any{"text": "Hi"}), block("b2", "zz_test", 1, good)}}, []string{}},
		"version, id, type": {pages.Document{Blocks: []pages.Block{block("1", "nope", 0, nil)}},
			[]string{pages.CodeVersion, pages.CodeBlockID, pages.CodeUnknownBlock}},
		"overlap and twice the same id": {pages.Document{Version: 1, Blocks: []pages.Block{block("b1", "divider", 0, nil), block("b1", "divider", 0, nil)}},
			[]string{pages.CodeBlockID, pages.CodeOverlap}},
		"a property that does not exist": {pages.Document{Version: 1, Blocks: []pages.Block{block("b1", "heading", 0, map[string]any{"title": "Hi"})}}, []string{pages.CodeProps}},
		"unknown table":                  {pages.Document{Version: 1, Blocks: []pages.Block{block("b1", "zz_test", 0, testProps{TableID: uuid.New(), Fields: []uuid.UUID{field}})}}, []string{pages.CodeUnknownTable}},
		"unknown field, undeclared variable": {pages.Document{Version: 1, Blocks: []pages.Block{block("b1", "zz_test", 0, testProps{TableID: table, Fields: []uuid.UUID{uuid.New()},
			Record: "task", Filter: &api.Filter{Operator: "eq", FieldID: &field, Value: map[string]any{"var": "status"}}})}},
			[]string{pages.CodeUnknownField, pages.CodeVarUndefined, pages.CodeVarUndefined}},
		"a script address": {pages.Document{Version: 1, Blocks: []pages.Block{block("b1", "links", 0, map[string]any{"items": []any{map[string]any{"label": "x", "url": "javascript:alert(1)"}}})}}, []string{pages.CodeInvalid}},
		"variables": {pages.Document{Version: 1, Variables: []pages.Variable{{Name: "me", Type: "text"}, {Name: "r", Type: "record"}, {Name: "x", Type: "thing"}}},
			[]string{pages.CodeVarName, pages.CodeVarType, pages.CodeVarType}},
		"defaults": {pages.Document{Version: 1, Variables: []pages.Variable{
			{Name: "n", Type: "number", Default: json.RawMessage(`"1"`)}, {Name: "d", Type: "date", Default: json.RawMessage(`"2026-02-30"`)},
			{Name: "s", Type: "select", TableID: &table, FieldID: &field, Default: json.RawMessage(`"gone"`)},
			{Name: "ok", Type: "dateRange", Default: json.RawMessage(`{"from":"2026-01-01"}`)}, {Name: "none", Type: "text", Default: json.RawMessage(`null`)}}},
			[]string{pages.CodeVarType, pages.CodeVarType, pages.CodeVarDefault}},
		"grid": {pages.Document{Version: 1, Blocks: []pages.Block{{ID: "b1", Type: "divider", X: 6, W: 7, H: 1}}}, []string{pages.CodeGrid}},
	} {
		got := pages.Validate(c.doc, s)
		if !reflect.DeepEqual(codes(got), c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
		for _, p := range got {
			if !strings.HasSuffix(p.Message, ".") {
				t.Errorf("%s: %q is not a sentence", name, p.Message)
			}
		}
	}
}

func TestWalkRefsFindsAndChangesEveryReference(t *testing.T) {
	_, table, field := schema()
	filtered := field
	p := testProps{TableID: table, Fields: []uuid.UUID{field}, Sort: []api.Sort{{FieldID: field}},
		Filter: &api.Filter{Operator: "and", Args: []api.Filter{{Operator: "eq", FieldID: &filtered}}}}
	p.Nested = append(p.Nested, struct {
		Field uuid.UUID `json:"fieldId" ref:"field" of:"tableId"`
	}{field})
	next := map[uuid.UUID]uuid.UUID{table: uuid.New(), field: uuid.New()}
	var paths []string
	pages.WalkRefs(&p, func(r pages.Ref) {
		paths = append(paths, r.Path)
		if r.Kind == pages.RefField && r.TableID != table {
			t.Errorf("%s: table %s", r.Path, r.TableID)
		}
		if n, ok := next[*r.ID]; ok {
			*r.ID = n
		}
	})
	want := []string{"tableId", "fieldIds[0]", "filter.args[0].fieldId", "sort[0].fieldId", "nested[0].fieldId"}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths %v, want %v", paths, want)
	}
	if p.TableID != next[table] || p.Fields[0] != next[field] || p.Sort[0].FieldID != next[field] || p.Nested[0].Field != next[field] || filtered != next[field] {
		t.Fatalf("not changed: %+v", p)
	}
}

// Every kind of block has what the catalogue shows, and an example that its
// own type can read.
func TestEveryBlockIsDescribed(t *testing.T) {
	for _, typ := range pages.Types() {
		if strings.HasPrefix(typ.Name, "zz_") {
			continue
		}
		raw, err := json.Marshal(typ.Example)
		if err != nil || typ.Summary == "" {
			t.Errorf("%s: %v %q", typ.Name, err, typ.Summary)
		}
		if _, err := typ.Decode(raw); err != nil {
			t.Errorf("%s: its example: %v", typ.Name, err)
		}
	}
}
