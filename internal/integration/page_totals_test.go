package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/pages/blocks"
)

// The totals block (M8-N02), on a bill of materials: products have lines, a
// line has a quantity and a part, and parts have a mass and a price.

type bom struct {
	s                      *server
	ada                    *client
	ws                     api.WorkspaceInfo
	base                   api.Base
	products, lines, parts api.Table
	pieces, linesOf        api.Field // of the products
	quantity, product      api.Field // of the lines
	part, gross            api.Field
	mass, price, stock     api.Field // of the parts
	screw, board, motor    uuid.UUID
	table                  uuid.UUID // the product
	bomLines               []api.Record
}

func newBOM(t *testing.T, configure func(*kernel.Config)) *bom {
	s := startConfigured(t, configure)
	ada, ws := s.admin()
	f := &bom{s: s, ada: ada, ws: ws, base: createBase(ada, ws.ID, "Workshop")}
	f.products = createTable(ada, f.base.ID, "Products")
	f.lines = createTable(ada, f.base.ID, "Bill of materials")
	f.parts = createTable(ada, f.base.ID, "Parts")
	f.pieces = addField(ada, f.products.ID, "Pieces", "number", nil)
	f.mass = addField(ada, f.parts.ID, "Mass", "number", map[string]any{"format": "decimal", "precision": 3})
	f.price = addField(ada, f.parts.ID, "Price", "number", map[string]any{"format": "currency", "precision": 2, "currency": "EUR"})
	f.stock = addField(ada, f.parts.ID, "Stock", "number", nil)
	f.quantity = addField(ada, f.lines.ID, "Quantity", "number", map[string]any{"format": "decimal", "precision": 2})
	f.gross = addField(ada, f.lines.ID, "Gross", "formula", map[string]any{"formula": "{Quantity} * 1.1"})
	f.part = addField(ada, f.lines.ID, "Part", "link", linkBody(f.parts.ID, "", ""))
	f.product = addField(ada, f.lines.ID, "Product", "link", linkBody(f.products.ID, "", ""))
	f.linesOf = addField(ada, f.products.ID, "Lines", "link", linkBody(f.lines.ID, "", ""))

	parts := addRecordsWith(ada, f.parts.ID, []api.RecordInput{
		{Values: map[string]any{f.mass.ID.String(): json.Number("0.005"), f.price.ID.String(): json.Number("0.10")}},
		{Values: map[string]any{f.mass.ID.String(): json.Number("2.35"), f.price.ID.String(): json.Number("12.5"), f.stock.ID.String(): 0}},
		{Values: map[string]any{f.price.ID.String(): json.Number("45.99")}},
	})
	f.screw, f.board, f.motor = parts[0].ID, parts[1].ID, parts[2].ID
	products := addRecordsWith(ada, f.products.ID, []api.RecordInput{
		{Values: map[string]any{primary(ada, f.products).ID.String(): "Table", f.pieces.ID.String(): 4}}, {Values: map[string]any{}}})
	f.table = products[0].ID
	line := func(product uuid.UUID, quantity any, parts ...uuid.UUID) api.RecordInput {
		values := map[string]any{f.product.ID.String(): []uuid.UUID{product}, f.part.ID.String(): parts}
		if quantity != nil {
			values[f.quantity.ID.String()] = quantity
		}
		return api.RecordInput{Values: values}
	}
	f.bomLines = addRecordsWith(ada, f.lines.ID, []api.RecordInput{
		line(f.table, 16, f.screw), line(f.table, 3, f.board), line(f.table, 1, f.board), line(f.table, 1, f.motor),
		line(f.table, nil, f.screw), line(f.table, 5),
		line(products[1].ID, 1000, f.motor), // another product's
	})
	return f
}

func (f *bom) props() blocks.TotalsProps {
	return blocks.TotalsProps{
		TableID: f.products.ID, Record: "product", LinesTableID: f.lines.ID, RecordLink: &f.product.ID,
		WeightField: f.quantity.ID, ItemsLink: f.part.ID, ItemsTableID: f.parts.ID,
	}
}

func (f *bom) variables() []pages.Variable {
	return []pages.Variable{{Name: "product", Type: pages.VarRecord, TableID: &f.products.ID}}
}

// totals asks for one block with the product chosen.
func (f *bom) totals(t *testing.T, c *client, p blocks.TotalsProps) blocks.TotalsData {
	t.Helper()
	page := createPageWith(f.ada, f.base.ID, f.variables(), pageBlock("b1", "totals", 0, p))
	return totalsOf(t, pageData(c, page.ID, map[string]any{"product": f.table}), "b1")
}

func totalsOf(t *testing.T, got pageAnswer, id string) (out blocks.TotalsData) {
	t.Helper()
	got.good(t, id)
	if err := json.Unmarshal(got.Blocks[id], &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// totalRows writes the answer as "group/field total per-unit percent missing".
func totalRows(d blocks.TotalsData) []string {
	number := func(n *json.Number) string {
		if n == nil {
			return "-"
		}
		return n.String()
	}
	out := []string{}
	for _, g := range d.Groups {
		for _, f := range g.Fields {
			out = append(out, fmt.Sprintf("%s/%s %s %s %s %d", g.Name, f.Name, number(f.Total), number(f.PerUnit), number(f.Percent), f.Missing))
		}
	}
	return out
}

func wantRows(t *testing.T, what string, d blocks.TotalsData, want ...string) {
	t.Helper()
	if got := totalRows(d); !slices.Equal(got, want) {
		t.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

func TestTotalsOfABillOfMaterials(t *testing.T) {
	f := newBOM(t, nil)
	// Mass 16 x 0.005 + 3 x 2.35 + 1 x 2.35, the motor unknown. Price
	// 16 x 0.10 + 4 x 12.50 + 45.99. The stock of the board is a real 0.
	all := f.totals(t, f.ada, f.props())
	wantRows(t, "all fields", all, "/Mass 9.48 - - 1", "/Price 97.59 - - 0", "/Stock 0 - - 2")
	if all.Lines != 6 || all.Skipped != 2 || all.DivideBy != nil || all.RecordID == nil || *all.RecordID != f.table {
		t.Errorf("the lines: %+v", all)
	}
	if o := string(all.Groups[0].Fields[1].Options); !strings.Contains(o, "EUR") {
		t.Errorf("the options of the price: %s", o)
	}

	p := f.props()
	p.DivideByField, p.Per = &f.pieces.ID, 10
	p.FieldIDs = []uuid.UUID{f.price.ID, f.mass.ID}
	p.Groups = []blocks.TotalsGroup{{Name: "Shipping", FieldIDs: []uuid.UUID{f.mass.ID}}}
	p.Fields = []blocks.TotalsSetting{{FieldID: f.mass.ID, Unit: "kg", Reference: 0.25}}
	d := f.totals(t, f.ada, p)
	wantRows(t, "per piece", d, "Shipping/Mass 0.948 0.237 94.8 1", "/Price 9.759 2.43975 - 0")
	if d.Groups[0].Fields[0].Unit != "kg" || d.DivideBy == nil || d.DivideBy.Name != "Pieces" || d.DivideBy.Value.String() != "4" {
		t.Errorf("unit and divisor: %+v", d)
	}
	p.Per = 3
	wantRows(t, "a third", f.totals(t, f.ada, p), "Shipping/Mass 3.16 0.79 316.0 1", "/Price 32.53 8.1325 - 0")
	p.Per = 7
	wantRows(t, "a seventh has no end", f.totals(t, f.ada, p),
		"Shipping/Mass 1.3542857143 0.3385714286 135.4 1", "/Price 13.9414285714 3.4853571429 - 0")

	// The lines as a list of the product, and only some of them.
	f.ada.ok(http.MethodPatch, url("tables", f.products.ID.String(), "records"), api.RecordsUpdate{Records: []api.RecordPatch{{ID: f.table, Values: map[string]any{
		f.linesOf.ID.String(): []uuid.UUID{f.bomLines[0].ID, f.bomLines[3].ID}}}}}, nil)
	p = f.props()
	p.RecordLink, p.LinesLink = nil, &f.linesOf.ID
	wantRows(t, "the product's own list", f.totals(t, f.ada, p), "/Mass 0.08 - - 1", "/Price 47.59 - - 0", "/Stock - - - 2")

	// Weights from formulas, also from one that reads the part.
	p = f.props()
	p.WeightField = f.gross.ID
	wantRows(t, "a formula", f.totals(t, f.ada, p), "/Mass 10.428 - - 1", "/Price 107.349 - - 0", "/Stock 0 - - 2")
	pack := addField(f.ada, f.lines.ID, "Part price", "lookup", map[string]any{"linkFieldId": f.part.ID, "targetFieldId": f.price.ID, "mode": "first"})
	p.WeightField = addField(f.ada, f.lines.ID, "Cost", "formula", map[string]any{"formula": "{Quantity} * {" + pack.Name + "}"}).ID
	p.FieldIDs = []uuid.UUID{f.mass.ID}
	// 1.6 x 0.005 + 37.5 x 2.35 + 12.5 x 2.35
	if d = f.totals(t, f.ada, p); d.Lines != 6 || d.Skipped != 2 {
		t.Errorf("the lines of a computed weight: %+v", d)
	}
	wantRows(t, "a formula over a lookup", d, "/Mass 117.508 - - 1")
}

func TestTotalsWithoutTheTrash(t *testing.T) {
	f := newBOM(t, nil)
	deleteRecords(f.ada, f.lines.ID, f.bomLines[1].ID)
	d := f.totals(t, f.ada, f.props())
	wantRows(t, "a line in the trash", d, "/Mass 2.43 - - 1", "/Price 60.09 - - 0", "/Stock 0 - - 2")
	if d.Lines != 5 || d.Skipped != 2 {
		t.Errorf("the lines: %+v", d)
	}
	deleteRecords(f.ada, f.parts.ID, f.motor)
	d = f.totals(t, f.ada, f.props())
	wantRows(t, "a part in the trash", d, "/Mass 2.43 - - 0", "/Price 14.1 - - 0", "/Stock 0 - - 1")
	if d.Lines != 5 || d.Skipped != 3 {
		t.Errorf("the lines without the part: %+v", d)
	}

	// No line that counts, no divisor: nothing is zero.
	f.ada.ok(http.MethodPatch, url("tables", f.products.ID.String(), "records"), api.RecordsUpdate{Records: []api.RecordPatch{{ID: f.table, Values: map[string]any{f.pieces.ID.String(): nil}}}}, nil)
	deleteRecords(f.ada, f.parts.ID, f.screw, f.board)
	p := f.props()
	p.DivideByField = &f.pieces.ID
	p.Fields = []blocks.TotalsSetting{{FieldID: f.mass.ID, Reference: 2}}
	d = f.totals(t, f.ada, p)
	wantRows(t, "nothing", d, "/Mass - - - 0", "/Price - - - 0", "/Stock - - - 0")
	if d.DivideBy == nil || d.DivideBy.Value != nil {
		t.Errorf("the divisor: %+v", d.DivideBy)
	}

	page := createPageWith(f.ada, f.base.ID, f.variables(), pageBlock("b1", "totals", 0, p))
	if d := totalsOf(t, pageData(f.ada, page.ID, nil), "b1"); d.RecordID != nil || len(d.Groups) != 0 {
		t.Errorf("without a record: %+v", d)
	}
	deleteRecords(f.ada, f.products.ID, f.table)
	if d := totalsOf(t, pageData(f.ada, page.ID, map[string]any{"product": f.table}), "b1"); d.RecordID != nil {
		t.Errorf("a record in the trash: %+v", d)
	}
}

// Each of the three tables, both links, the weight and the divisor can be
// hidden, and the block never says more than its viewer sees.
func TestTotalsOnEveryHop(t *testing.T) {
	f := newBOM(t, nil)
	viewer := f.s.member(f.ws.ID, "bo@example.org", "Bo", authz.RoleViewer)
	p := f.props()
	p.DivideByField = &f.pieces.ID
	p.Groups = []blocks.TotalsGroup{{Name: "Money", FieldIDs: []uuid.UUID{f.price.ID}}}
	p.Fields = []blocks.TotalsSetting{{FieldID: f.price.ID, Reference: 50}, {FieldID: f.mass.ID, Reference: 4}}
	page := createPageWith(f.ada, f.base.ID, f.variables(), pageBlock("b1", "totals", 0, p))
	see := api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"}
	hidden := api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "hide"}
	rule := func(table api.Table, access api.RoleTableAccess, fields ...api.Field) {
		body := api.TableAccessRequest{Access: access, Fields: []api.FieldAccessRule{}}
		for _, field := range fields {
			body.Fields = append(body.Fields, api.FieldAccessRule{FieldID: field.ID, Access: api.RoleFieldAccess{Editor: "edit", Commenter: "edit", Viewer: "hide"}})
		}
		f.ada.ok(http.MethodPut, url("tables", table.ID.String(), "permissions"), body, nil)
	}
	ask := func() pageAnswer { return pageData(viewer, page.ID, map[string]any{"product": f.table}) }
	full := []string{"Money/Price 97.59 24.3975 48.8 0", "/Mass 9.48 2.37 59.3 1", "/Stock 0 0 - 2"}
	wantRows(t, "without rules", totalsOf(t, ask(), "b1"), full...)

	for _, table := range []api.Table{f.products, f.lines, f.parts} {
		rule(table, hidden)
		if got := ask(); string(got.Blocks["b1"]) != `{"code":"not_available","ok":false}` {
			t.Errorf("with the table %s hidden: %s", table.Name, got.body)
		}
		rule(table, see)
	}
	for _, field := range []api.Field{f.product, f.part, f.quantity} {
		rule(f.lines, see, field)
		if got := ask(); string(got.Blocks["b1"]) != `{"code":"not_available","ok":false}` {
			t.Errorf("with the field %s hidden: %s", field.Name, got.body)
		}
	}
	rule(f.lines, see)
	rule(f.parts, see, f.price)
	got := ask()
	wantRows(t, "without the price", totalsOf(t, got, "b1"), full[1:]...)
	if body := string(got.body); strings.Contains(body, f.price.ID.String()) || strings.Contains(body, "Money") || strings.Contains(body, "97.59") {
		t.Errorf("the answer names the price: %s", body)
	}
	rule(f.parts, see)
	rule(f.products, see, f.pieces)
	got = ask()
	// A percentage would compare the whole with an amount for one piece.
	wantRows(t, "without the pieces", totalsOf(t, got, "b1"), "Money/Price 97.59 - - 0", "/Mass 9.48 - - 1", "/Stock 0 - - 2")
	if strings.Contains(string(got.body), "Pieces") || strings.Contains(string(got.body), f.pieces.ID.String()) {
		t.Errorf("the answer names the divisor: %s", got.body)
	}
	rule(f.products, see)

	// Naming only hidden fields does not fall back to all of them.
	only := p
	only.FieldIDs, only.Groups = []uuid.UUID{f.price.ID}, nil
	page = createPageWith(f.ada, f.base.ID, f.variables(), pageBlock("b1", "totals", 0, only))
	rule(f.parts, see, f.price)
	wantRows(t, "only a hidden field", totalsOf(t, ask(), "b1"))
	rule(f.parts, see)

	// Personal data is not summed, as a weight it gives nothing, and a link
	// that would show it is as good as hidden.
	page = createPageWith(f.ada, f.base.ID, f.variables(), pageBlock("b1", "totals", 0, p))
	personal := func(field api.Field, changes map[string]any) {
		f.ada.ok(http.MethodPatch, url("fields", field.ID.String()), changes, nil)
	}
	personal(f.price, map[string]any{"personalData": true})
	wantRows(t, "a personal price", totalsOf(t, ask(), "b1"), full[1:]...)
	wantRows(t, "for the owner", totalsOf(t, pageData(f.ada, page.ID, map[string]any{"product": f.table}), "b1"), full...)
	name := primary(f.ada, f.parts)
	for _, field := range []api.Field{f.quantity, name} {
		personal(field, map[string]any{"personalData": true})
		if got := ask(); got.block(t, "b1").Code != "not_available" {
			t.Errorf("with the personal field %s: %s", field.Name, got.body)
		}
		if field.ID == f.quantity.ID {
			personal(field, map[string]any{"personalData": false})
		}
	}
	personal(name, map[string]any{"personalHandling": "masked"})
	if got := ask(); got.block(t, "b1").Code != "not_available" {
		t.Errorf("with a masked name of the parts: %s", got.body)
	}
}

// 60 lines and 138 numbers, on a small computer.
func TestTotalsOfManyFieldsOnThePi(t *testing.T) {
	f := newBOM(t, func(cfg *kernel.Config) {
		cfg.Profile = kernel.ProfilePi
		cfg.Limits.UserRequestsPerMinute = 1_000_000
		cfg.Limits.RequestsPerMinute = 1_000_000
	})
	const parts, fields = 60, 135
	ids := make([]string, fields)
	for i := range ids {
		ids[i] = addField(f.ada, f.parts.ID, fmt.Sprintf("Property %d", i), "number", map[string]any{"format": "decimal", "precision": 4}).ID.String()
	}
	inputs := make([]api.RecordInput, parts)
	for i := range inputs {
		inputs[i].Values = map[string]any{}
		for j, id := range ids {
			if (i+j)%10 != 0 {
				inputs[i].Values[id] = json.Number(fmt.Sprintf("%d.%04d", i, j))
			}
		}
	}
	made := addRecordsWith(f.ada, f.parts.ID, inputs)
	lines := make([]api.RecordInput, parts)
	for i := range lines {
		lines[i].Values = map[string]any{f.product.ID.String(): []uuid.UUID{f.table}, f.part.ID.String(): []uuid.UUID{made[i].ID}, f.quantity.ID.String(): 2}
	}
	addRecordsWith(f.ada, f.lines.ID, lines)
	page := createPageWith(f.ada, f.base.ID, f.variables(), pageBlock("b1", "totals", 0, f.props()))
	var best time.Duration
	var d blocks.TotalsData
	for range 5 {
		started := time.Now()
		d = totalsOf(t, pageData(f.ada, page.ID, map[string]any{"product": f.table}), "b1")
		if took := time.Since(started); best == 0 || took < best {
			best = took
		}
	}
	t.Logf("%d lines and %d fields took %s", d.Lines, len(d.Groups[0].Fields), best)
	if d.Lines != 66 || len(d.Groups[0].Fields) != fields+3 {
		t.Fatalf("%d lines, %d fields", d.Lines, len(d.Groups[0].Fields))
	}
	// Property 0 is 2 x (0 to 59 without the tens); the first four lines have none.
	if first := d.Groups[0].Fields[3]; first.Total.String() != "3240" || first.Missing != 10 {
		t.Errorf("the first property: %+v", first)
	}
	if best > time.Second {
		t.Errorf("it took %s", best)
	}
}
