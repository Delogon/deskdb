package tables

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
)

// The graph is pure, so these tests build one by hand. The policy on top of
// it is covered against PostgreSQL by the integration tests. "formula" is a
// stand-in for any computed type: the graph only reads a type's id.

var (
	graphTableA = uuid.MustParse("00000000-0000-7000-8000-0000000000a1")
	graphTableB = uuid.MustParse("00000000-0000-7000-8000-0000000000a2")

	idPrice = uuid.MustParse("00000000-0000-7000-8000-000000000011")
	idQty   = uuid.MustParse("00000000-0000-7000-8000-000000000012")
	idTotal = uuid.MustParse("00000000-0000-7000-8000-000000000013")
	idEcho  = uuid.MustParse("00000000-0000-7000-8000-000000000014")
	idLoop  = uuid.MustParse("00000000-0000-7000-8000-000000000015")
	idRead  = uuid.MustParse("00000000-0000-7000-8000-000000000022")
	idSelf  = uuid.MustParse("00000000-0000-7000-8000-000000000023")

	formula = fieldtypes.ID("formula")
)

func graphField(id, tableID uuid.UUID, name string, typ fieldtypes.ID) Field {
	f := Field{ID: id, TableID: tableID, Name: name, Type: typ}
	if typ != formula && typ != fieldtypes.Link {
		f.PhysicalName = strings.ToLower(name)
	}
	return f
}

func reads(fields ...uuid.UUID) fieldtypes.Dependencies {
	return fieldtypes.Dependencies{Fields: fields}
}

func twoTableGraph() *Graph {
	g := newGraph()
	g.tables[graphTableA] = "Orders"
	g.tables[graphTableB] = "Items"
	// Orders: Price and Qty are plain, Total reads both, Echo reads Total.
	g.add(graphField(idPrice, graphTableA, "Price", fieldtypes.Number), "Orders", fieldtypes.Dependencies{})
	g.add(graphField(idQty, graphTableA, "Qty", fieldtypes.Number), "Orders", fieldtypes.Dependencies{})
	g.add(graphField(idTotal, graphTableA, "Total", formula), "Orders", reads(idPrice, idQty))
	g.add(graphField(idEcho, graphTableA, "Echo", formula), "Orders", reads(idTotal))
	// Items: Read reads Orders.Total across the tables; Self links to Items.
	g.add(graphField(idRead, graphTableB, "Read", formula), "Items", reads(idTotal))
	g.add(graphField(idSelf, graphTableB, "Self", fieldtypes.Link), "Items",
		fieldtypes.Dependencies{Tables: []uuid.UUID{graphTableB}})
	return g
}

func impactIDs(items []api.DependencyImpact) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(items))
	for _, it := range items {
		out = append(out, it.FieldID)
	}
	return out
}

func findImpact(items []api.DependencyImpact, id uuid.UUID) (api.DependencyImpact, bool) {
	for _, it := range items {
		if it.FieldID == id {
			return it, true
		}
	}
	return api.DependencyImpact{}, false
}

// edgesOf reads a node's stored edges back as dependencies.
func edgesOf(g *Graph, id uuid.UUID) fieldtypes.Dependencies {
	var out fieldtypes.Dependencies
	for _, e := range g.reads[id] {
		if e.Table {
			out.Tables = append(out.Tables, e.DependsOn)
		} else {
			out.Fields = append(out.Fields, e.DependsOn)
		}
	}
	return out
}

func TestImpactListsDirectAndTransitiveReadersWithPaths(t *testing.T) {
	g := twoTableGraph()
	got := g.impactOf(idPrice)

	if got.Total != 3 {
		t.Fatalf("total = %d, want 3: %+v", got.Total, got)
	}
	if direct := impactIDs(got.Direct); !slices.Equal(direct, []uuid.UUID{idTotal}) {
		t.Errorf("direct = %v, want Total", direct)
	}
	// Breadth first: Echo and Read both read Total, Echo first because it
	// comes before Read in table and field order.
	if transitive := impactIDs(got.Transitive); !slices.Equal(transitive, []uuid.UUID{idEcho, idRead}) {
		t.Errorf("transitive = %v, want Echo then Read", transitive)
	}
	// A path runs from the direct reader to the field, across tables too,
	// and via names what each field reads directly.
	for _, want := range []struct {
		field uuid.UUID
		via   uuid.UUID
		path  []uuid.UUID
	}{{idEcho, idTotal, []uuid.UUID{idTotal, idEcho}}, {idRead, idTotal, []uuid.UUID{idTotal, idRead}}} {
		n := g.nodes[want.field]
		item, ok := findImpact(got.Transitive, want.field)
		if !ok {
			t.Fatalf("%s is not listed", n.field.Name)
		}
		if !slices.Equal(item.Path, want.path) || item.Via != want.via || item.TableName != n.tableName || item.Type != string(n.field.Type) {
			t.Errorf("%s is %+v, want path %v via %s", n.field.Name, item, want.path, want.via)
		}
	}
	if item, _ := findImpact(got.Direct, idTotal); item.Via != idPrice {
		t.Errorf("Total reads %s, want Price", item.Via)
	}
	// A field nobody reads has no impact, and the lists are never null.
	if none := g.impactOf(idEcho); none.Total != 0 || none.Direct == nil || none.Transitive == nil {
		t.Errorf("the impact of Echo is %+v, want empty lists", none)
	}
}

func TestTableImpactCountsLinksAndReadersOfItsFields(t *testing.T) {
	g := twoTableGraph()

	// Moving Items away breaks Self only through itself, so nothing counts:
	// a self-link goes with its table.
	if got := g.impactOfTable(graphTableB); got.Total != 0 {
		t.Fatalf("the impact of Items is %+v, want none", got)
	}
	// Moving Orders away breaks Read on Items, which reads Orders.Total. The
	// readers on Orders itself go with it and are not listed.
	got := g.impactOfTable(graphTableA)
	if got.Total != 1 || !slices.Equal(impactIDs(got.Direct), []uuid.UUID{idRead}) {
		t.Fatalf("the impact of Orders is %+v, want Read alone", got)
	}
	// Via names the field of Orders that Read reads, which is how a client
	// explains a table trash.
	if item, _ := findImpact(got.Direct, idRead); !slices.Equal(item.Path, []uuid.UUID{idRead}) || item.Via != idTotal {
		t.Errorf("Read is %+v, want path [Read] via Total", item)
	}
}

func TestACycleFollowsFieldEdgesOnly(t *testing.T) {
	g := twoTableGraph()

	// Nothing closes a cycle as stored.
	for _, id := range g.fields {
		f, _ := g.Field(id)
		if chain := g.cycle(id, edgesOf(g, id)); chain != nil {
			t.Errorf("%s closes a cycle %v", f.Name, chain)
		}
	}
	// A self-link is a table edge, so it never closes a cycle, even when the
	// link also read a field of its own table.
	selfWithField := fieldtypes.Dependencies{Fields: []uuid.UUID{idRead}, Tables: []uuid.UUID{graphTableB}}
	if chain := g.cycle(idSelf, selfWithField); chain != nil {
		t.Errorf("a self-link closed a cycle %v", chain)
	}
	// Referencing itself directly.
	if chain := g.cycle(idTotal, reads(idTotal)); !slices.Equal(chain, []uuid.UUID{idTotal, idTotal}) {
		t.Errorf("a self-reference is %v, want Total → Total", chain)
	}
	// Replacing Total's reads by Echo, which reads Total, closes a cycle.
	if chain := g.cycle(idTotal, reads(idEcho)); !slices.Equal(chain, []uuid.UUID{idTotal, idEcho, idTotal}) {
		t.Errorf("the cycle is %v, want Total → Echo → Total", chain)
	}
	// Loop on Orders reads Read on Items; Read reading Loop would close a
	// cycle across tables. With Loop absent the same reads are fine.
	if chain := g.cycle(idRead, reads(idLoop)); chain != nil {
		t.Errorf("a field nobody reads closed a cycle %v", chain)
	}
	g.add(graphField(idLoop, graphTableA, "Loop", formula), "Orders", reads(idRead))
	if chain := g.cycle(idRead, reads(idLoop)); !slices.Equal(chain, []uuid.UUID{idRead, idLoop, idRead}) {
		t.Errorf("the cycle is %v, want Read → Loop → Read", chain)
	}
	// The walk uses the new reads of the field it checks, not its stored
	// ones: Read reading only Price is fine although Loop reads Read.
	if chain := g.cycle(idRead, reads(idPrice)); chain != nil {
		t.Errorf("new reads still followed the stored ones: %v", chain)
	}
	// A cycle elsewhere does not involve the field being checked.
	if chain := g.cycle(idPrice, reads(idQty)); chain != nil {
		t.Errorf("Price closes a cycle %v", chain)
	}
}

func TestCycleMessageNamesTheChain(t *testing.T) {
	g := twoTableGraph()
	if got := cycleMessage("Total", g, []uuid.UUID{idTotal, idTotal}); got != `"Total" cannot depend on itself.` {
		t.Errorf("self-reference: %q", got)
	}
	want := `"Total" would depend on itself: "Total" → "Echo" → "Total".`
	if got := cycleMessage("Total", g, []uuid.UUID{idTotal, idEcho, idTotal}); got != want {
		t.Errorf("chain: %q, want %q", got, want)
	}
	// A field not in the graph, because it is new or in the trash, is named
	// by the caller.
	newcomer := uuid.MustParse("00000000-0000-7000-8000-0000000000ff")
	want = `"New" would depend on itself: "New" → "Echo" → "Total" → "New".`
	if got := cycleMessage("New", g, []uuid.UUID{newcomer, idEcho, idTotal, newcomer}); got != want {
		t.Errorf("a new field's chain: %q, want %q", got, want)
	}
}

func TestReaderConflictNamesTheReadersAndCountsTheRest(t *testing.T) {
	impact := func(direct, transitive int) api.Impact {
		out := api.Impact{Total: direct + transitive}
		for i := range direct {
			out.Direct = append(out.Direct, api.DependencyImpact{Name: strings.Repeat("a", i+1), TableName: "Orders"})
		}
		out.Transitive = make([]api.DependencyImpact, transitive)
		return out
	}
	one := impact(1, 0)
	if got := readerConflict(one, "field", "moving it to the trash").Error(); got !=
		`The field "a" in "Orders" depends on this field. Remove or change it before moving it to the trash.` {
		t.Errorf("one reader: %q", got)
	}
	chain := impact(1, 2)
	if got := readerConflict(chain, "field", "changing the type of this field").Error(); got !=
		`The field "a" in "Orders" depends on this field, and 2 more fields depend on it in turn. Remove or change them before changing the type of this field.` {
		t.Errorf("a chain: %q", got)
	}
	links := impact(5, 0)
	for i := range links.Direct {
		links.Direct[i].Type = string(fieldtypes.Link)
	}
	if got := readerConflict(links, "table", "moving it to the trash").Error(); got !=
		`5 fields link to this table: "a" in "Orders", "aa" in "Orders", "aaa" in "Orders" and 2 more. Remove or change them before moving it to the trash.` {
		t.Errorf("links: %q", got)
	}
	oneLink := impact(1, 0)
	oneLink.Direct[0].Type = string(fieldtypes.Link)
	if got := readerConflict(oneLink, "table", "moving it to the trash").Error(); got !=
		`The field "a" in "Orders" links to this table. Remove or change it before moving it to the trash.` {
		t.Errorf("one link: %q", got)
	}
	// A table read by something that is not a link is depended on.
	oneLink.Direct[0].Type = string(formula)
	if got := readerConflict(oneLink, "table", "moving it to the trash").Error(); !strings.Contains(got, "depends on this table") {
		t.Errorf("a reader that is not a link: %q", got)
	}
}

func TestNormalizeDropsDuplicatesAndZeroIDs(t *testing.T) {
	got := normalizeDeps(fieldtypes.Dependencies{
		Fields: []uuid.UUID{idPrice, uuid.Nil, idPrice, idQty},
		Tables: []uuid.UUID{graphTableA, graphTableA, uuid.Nil},
	})
	if !slices.Equal(got.Fields, []uuid.UUID{idPrice, idQty}) || !slices.Equal(got.Tables, []uuid.UUID{graphTableA}) {
		t.Errorf("normalized to %+v", got)
	}
}

func TestRefsReplaceTheChangedFieldAndSkipThePreparedOne(t *testing.T) {
	g := twoTableGraph()

	// A prepared field is not offered to itself.
	refs := g.refs(Field{ID: idTotal})
	if len(refs) != g.FieldCount()-1 {
		t.Fatalf("%d refs, want the %d fields other than Total", len(refs), g.FieldCount()-1)
	}
	for _, r := range refs {
		if r.ID == idTotal {
			t.Fatal("Total was offered to itself")
		}
	}
	// A changed field stands in with its proposed definition and keeps its
	// table and column, so a reader can compute against it.
	refs = g.refs(Field{ID: idPrice, Type: fieldtypes.Text, Options: []byte(`{}`)})
	if len(refs) != g.FieldCount() {
		t.Fatalf("%d refs, want all %d fields", len(refs), g.FieldCount())
	}
	var price fieldtypes.FieldRef
	for _, r := range refs {
		if r.ID == idPrice {
			price = r
		}
	}
	if price.ID == uuid.Nil {
		t.Fatal("Price is missing")
	}
	if price.Type != fieldtypes.Text || price.TableID != graphTableA || price.Name != "Price" || price.PhysicalName != "price" || string(price.Options) != "{}" {
		t.Errorf("Price stands in as %+v", price)
	}
}
