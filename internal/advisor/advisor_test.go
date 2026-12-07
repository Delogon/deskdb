package advisor

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/tables"
)

func idf(n byte) *uuid.UUID {
	id := uuid.UUID{15: n}
	return &id
}

func TestShapeKeyIsCanonicalAndHoldsNoValue(t *testing.T) {
	a, b := *idf(1), *idf(2)
	f1 := &api.Filter{Operator: "and", Args: []api.Filter{
		{Operator: "eq", FieldID: &a, Value: "secret-value"},
		{Operator: "gte", FieldID: &b, Value: 42},
		{Operator: "contains", FieldID: &a, Value: "x"}, // a B-tree cannot serve it
		{Operator: "or", Args: []api.Filter{{Operator: "eq", FieldID: &b, Value: "no"}}},
	}}
	f2 := &api.Filter{Operator: "and", Args: []api.Filter{
		{Operator: "gt", FieldID: &b, Value: 7},
		{Operator: "eq", FieldID: &a, Value: "another"},
	}}
	sorts := []api.Sort{{FieldID: b, Direction: api.Descending}}
	s1, k1, ok1 := ShapeOf(sorts, f1)
	_, k2, ok2 := ShapeOf(sorts, f2)
	if !ok1 || !ok2 || k1 != k2 {
		t.Fatalf("the same shape must give the same key: %v %v", ok1, ok2)
	}
	if len(s1.Sorts) != 1 || s1.Sorts[0].Dir != "desc" || len(s1.Filters) != 2 {
		t.Fatalf("shape = %+v", s1)
	}
	for _, f := range s1.Filters {
		if f.Op != OpEq && f.Op != OpRange {
			t.Fatalf("operator class %q", f.Op)
		}
	}
	if _, _, ok := ShapeOf(nil, &api.Filter{Operator: "contains", FieldID: &a, Value: "x"}); ok {
		t.Fatal("a shape no B-tree serves must not be recorded")
	}
	if _, _, ok := ShapeOf(nil, nil); ok {
		t.Fatal("an empty shape must not be recorded")
	}
}

func TestRecorderBoundsShapesPerTable(t *testing.T) {
	r := NewRecorder()
	table := *idf(9)
	for i := range 3 * MaxShapesPerTable {
		id := uuid.UUID{0: byte(i), 1: byte(i >> 8), 15: 1}
		r.RecordShape(table, []api.Sort{{FieldID: id}}, nil, time.Millisecond)
	}
	if n := r.Pending(); n > MaxShapesPerTable {
		t.Fatalf("%d shapes in memory, want at most %d", n, MaxShapesPerTable)
	}
}

func TestIndexTailAcceptsOnlyTheTable(t *testing.T) {
	tbl := tables.Table{SchemaName: "b_x", PhysicalName: "t_y"}
	for _, ok := range []string{
		`CREATE INDEX ON "b_x"."t_y" USING gin (to_tsvector('simple', "f_1"))`,
		`create index concurrently if not exists foo on b_x.t_y using hnsw ("f_2" vector_cosine_ops);`,
		`CREATE INDEX "my" ON ONLY "b_x"."t_y" ("f_1")`,
	} {
		if _, err := indexTail(ok, tbl); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{
		``,
		`CREATE INDEX ON "b_x"."other" USING gin (x)`,
		`CREATE INDEX ON "b_y"."t_y" USING gin (x)`,
		`CREATE INDEX ON "b_x"."t_y_2" (x)`,
		`CREATE INDEX ON "b_x"."t_y" (x); DROP TABLE deskdb.users`,
		`CREATE INDEX ON "b_x"."t_y" (x) -- more`,
		`DROP INDEX x`,
		`CREATE UNIQUE INDEX ON "b_x"."t_y" (x)`,
		`CREATE INDEX ON "b_x"."t_y" WHERE true`,
	} {
		if _, err := indexTail(bad, tbl); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestIndexNamesHoldNoLabel(t *testing.T) {
	name := indexName("table", "btree", "field")
	if len(name) != 15 || name[:3] != "di_" {
		t.Fatalf("name = %q", name)
	}
}

// The stored definition keeps its text, and the other forms are rendered from
// the same parts.
func TestIndexFormsFromOnePlan(t *testing.T) {
	f1, f2 := *idf(2), *idf(3)
	table := tables.Table{ID: *idf(1), SchemaName: "b_s", PhysicalName: "t_p", Fields: []tables.Field{
		{ID: f1, PhysicalName: "c_one"}, {ID: f2, PhysicalName: "c_two"},
	}}
	p, err := (&Service{}).plan(IndexSpec{Table: table, Kind: KindBTree, FieldIDs: []uuid.UUID{f1, f2},
		Directions: []string{"asc", "desc"}, WithID: true})
	if err != nil {
		t.Fatal(err)
	}
	body := `("c_one" ASC NULLS LAST, "c_two" DESC NULLS LAST, "id" ASC)`
	if want := "CREATE INDEX CONCURRENTLY IF NOT EXISTS " + p.name + ` ON "b_s"."t_p" ` + body; p.definition() != want {
		t.Fatalf("definition = %q, want %q", p.definition(), want)
	}
	if want := "CREATE INDEX IF NOT EXISTS " + p.name + ` ON "b_s"."t_p" ` + body; p.plain() != want {
		t.Fatalf("plain = %q", p.plain())
	}
	x := Index{Name: p.name, definition: p.definition()}
	if got, ok := x.bodyOn(`"b_s"."t_p"`); !ok || got != body {
		t.Fatalf("body = %q, %v", got, ok)
	}
	if _, ok := x.bodyOn(`"b_s"."t_other"`); ok {
		t.Fatal("a body on another table")
	}
}

// BenchmarkRecordShape is the cost the list path pays per query: a sort, three
// filter conditions.
func BenchmarkRecordShape(b *testing.B) {
	r := NewRecorder()
	table := *idf(1)
	f1, f2, f3 := *idf(2), *idf(3), *idf(4)
	sorts := []api.Sort{{FieldID: f1, Direction: api.Descending}, {FieldID: f2}}
	filter := &api.Filter{Operator: "and", Args: []api.Filter{
		{Operator: "eq", FieldID: &f1, Value: "a"},
		{Operator: "gte", FieldID: &f2, Value: 1},
		{Operator: "eq", FieldID: &f3, Value: "b"},
	}}
	b.ReportAllocs()
	for b.Loop() {
		r.RecordShape(table, sorts, filter, time.Millisecond)
	}
}

func BenchmarkRecordShapeParallel(b *testing.B) {
	r := NewRecorder()
	table := *idf(1)
	f1 := *idf(2)
	sorts := []api.Sort{{FieldID: f1, Direction: api.Descending}}
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			r.RecordShape(table, sorts, nil, time.Millisecond)
		}
	})
}
