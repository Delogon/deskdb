package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/records"
)

// M8-N01: formulas that read lookups and rollups of their own record.

// orderBase is a small shop: products with a price, order lines with a
// quantity, and orders that add up their lines.
type orderBase struct {
	s     *server
	admin *client
	ws    api.WorkspaceInfo
	base  api.Base

	products, lines, orders api.Table

	price, launched                      api.Field // of products
	quantity, product, unitPrice, amount api.Field // of lines
	orderLines, total, parts, perPart    api.Field // of orders

	lineRecords []api.Record
	order       api.Record
}

func newOrderBase(t *testing.T, s *server, admin *client, ws api.WorkspaceInfo) *orderBase {
	t.Helper()
	o := &orderBase{s: s, admin: admin, ws: ws}
	o.base = createBase(admin, ws.ID, "Shop")
	o.products = createTable(admin, o.base.ID, "Products")
	o.lines = createTable(admin, o.base.ID, "Order lines")
	o.orders = createTable(admin, o.base.ID, "Orders")

	o.price = addField(admin, o.products.ID, "Price", "number", map[string]any{"format": "decimal", "precision": 2})
	o.launched = addField(admin, o.products.ID, "Launched", "date", nil)
	o.quantity = addField(admin, o.lines.ID, "Quantity", "number", nil)
	o.product = addField(admin, o.lines.ID, "Product", "link", linkBody(o.products.ID, "", ""))
	o.unitPrice = o.lookup(o.lines, "Unit price", o.product, o.price, "first")
	o.amount = o.formula(o.lines, "Amount", "{Quantity} * {Unit price}")
	o.orderLines = addField(admin, o.orders.ID, "Lines", "link", linkBody(o.lines.ID, "", ""))
	o.total = o.rollup(o.orders, "Total", o.orderLines, o.amount, "sum")
	o.parts = addField(admin, o.orders.ID, "Parcels", "number", nil)
	o.perPart = o.formula(o.orders, "Per parcel", "{Total} / {Parcels}")

	pname, lname, oname := primary(admin, o.products).ID.String(), primary(admin, o.lines).ID.String(), primary(admin, o.orders).ID.String()
	price, launched := o.price.ID.String(), o.launched.ID.String()
	products := addRecordsWith(admin, o.products.ID, []api.RecordInput{
		{Values: map[string]any{pname: "Lamp", price: json.Number("0.1"), launched: "2026-01-05"}},
		{Values: map[string]any{pname: "Desk", price: json.Number("12345678901234567.89"), launched: "2026-03-01"}},
		{Values: map[string]any{pname: "Unpriced"}},
	})
	qty, link := o.quantity.ID.String(), o.product.ID.String()
	o.lineRecords = addRecordsWith(admin, o.lines.ID, []api.RecordInput{
		{Values: map[string]any{lname: "Three lamps", qty: 3, link: []string{products[0].ID.String()}}},
		{Values: map[string]any{lname: "One desk", qty: 1, link: []string{products[1].ID.String()}}},
		{Values: map[string]any{lname: "No price", qty: 5, link: []string{products[2].ID.String()}}},
		{Values: map[string]any{lname: "No product", qty: 7}},
	})
	o.order = addRecordsWith(admin, o.orders.ID, []api.RecordInput{{Values: map[string]any{
		oname: "Order 1", o.parts.ID.String(): 2, o.orderLines.ID.String(): recordIDs(o.lineRecords),
	}}})[0]
	return o
}

func startOrders(t *testing.T) *orderBase {
	t.Helper()
	s := start(t)
	admin, ws := s.admin()
	return newOrderBase(t, s, admin, ws)
}

func recordIDs(list []api.Record) []string {
	out := make([]string, len(list))
	for i, r := range list {
		out[i] = r.ID.String()
	}
	return out
}

func (o *orderBase) formula(table api.Table, name, source string) api.Field {
	o.admin.t.Helper()
	return addField(o.admin, table.ID, name, "formula", map[string]any{"formula": source})
}

func (o *orderBase) lookup(table api.Table, name string, link, target api.Field, mode string) api.Field {
	o.admin.t.Helper()
	return addField(o.admin, table.ID, name, "lookup", linkedBody(link, target, mode))
}

func (o *orderBase) rollup(table api.Table, name string, link, target api.Field, mode string) api.Field {
	o.admin.t.Helper()
	return addField(o.admin, table.ID, name, "rollup", linkedBody(link, target, mode))
}

func linkedBody(link, target api.Field, mode string) map[string]any {
	return map[string]any{"linkFieldId": link.ID, "targetFieldId": target.ID, "mode": mode}
}

// becomesDerived makes a plain formula read the lookup of the lines.
func (o *orderBase) becomesDerived(f api.Field) {
	o.admin.t.Helper()
	updateField(o.admin, f.ID, map[string]any{"options": map[string]any{"formula": "{Quantity} * {Unit price}"}}).wantStatus(http.StatusOK)
}

// exact reads a record with its numbers as they were sent.
func exact(c *client, tableID, recordID uuid.UUID) (map[string]any, map[string]api.EvaluationError) {
	c.t.Helper()
	r := getRecord(c, tableID, recordID)
	r.wantStatus(http.StatusOK)
	var rec api.Record
	d := json.NewDecoder(bytes.NewReader(r.body))
	d.UseNumber()
	if err := d.Decode(&rec); err != nil {
		c.t.Fatal(err)
	}
	return rec.Values, rec.Errors
}

// wantValue compares one value of a record; nil stands for a blank.
func wantValue(c *client, tableID, recordID uuid.UUID, f api.Field, want any) {
	c.t.Helper()
	values, failures := exact(c, tableID, recordID)
	got := values[f.ID.String()]
	if (want == nil) != (got == nil) || want != nil && fmt.Sprint(got) != fmt.Sprint(want) {
		c.t.Errorf("%s = %v, want %v", f.Name, got, want)
	}
	if e, failed := failures[f.ID.String()]; failed {
		c.t.Errorf("%s failed: %+v", f.Name, e)
	}
}

func wantFailure(c *client, tableID, recordID uuid.UUID, f api.Field, code string) {
	c.t.Helper()
	values, failures := exact(c, tableID, recordID)
	if failures[f.ID.String()].Code != code || values[f.ID.String()] != nil {
		c.t.Errorf("%s = %v with failure %+v, want the failure %s", f.Name, values[f.ID.String()], failures[f.ID.String()], code)
	}
}

func TestAFormulaMultipliesALookupAndRollsUpAgain(t *testing.T) {
	o := startOrders(t)
	// Exact decimals: 3 x 0.1 is 0.3, and no digit of a long price is lost.
	wantValue(o.admin, o.lines.ID, o.lineRecords[0].ID, o.amount, "0.30")
	wantValue(o.admin, o.lines.ID, o.lineRecords[1].ID, o.amount, "12345678901234567.89")
	// Three tables: price, line amount, order total, total per parcel.
	wantValue(o.admin, o.orders.ID, o.order.ID, o.total, "12345678901234568.19")
	wantValue(o.admin, o.orders.ID, o.order.ID, o.perPart, "6172839450617284.0950")

	// A page shows the same as one record.
	page := string(o.admin.send(http.MethodPost, url("tables", o.orders.ID.String(), "records", "query"), api.RecordsQuery{}).body)
	if !strings.Contains(page, "6172839450617284.095") {
		t.Errorf("the page lacks the result: %s", page)
	}
	// Asked for alone, the formula needs none of its inputs in the answer.
	only := query(o.admin, o.lines.ID, api.RecordsQuery{FieldIds: []uuid.UUID{o.amount.ID}})
	if v := only.Records[0].Values; len(v) != 1 || v[o.amount.ID.String()] != 0.3 {
		t.Errorf("only the formula: %v", v)
	}

	// A new price is there on the next read, in every table.
	lamp := recordNamed(o.admin, o.products, "Lamp")
	updateRecords(o.admin, o.products.ID, api.RecordPatch{ID: lamp.ID, Values: map[string]any{o.price.ID.String(): 1}})
	wantValue(o.admin, o.orders.ID, o.order.ID, o.total, "12345678901234570.89")

	// The answer to a write holds the calculated values as well.
	stored := updateRecords(o.admin, o.lines.ID, api.RecordPatch{ID: o.lineRecords[0].ID, Values: map[string]any{o.quantity.ID.String(): 4}})
	if got := stored[0].Values[o.amount.ID.String()]; got != 4.0 {
		t.Errorf("after the write the amount is %v, want 4", got)
	}
}

func TestADerivedFormulaCarriesBlanksAndFailures(t *testing.T) {
	o := startOrders(t)
	// No price and no product are both blank, as in any formula.
	plain := o.formula(o.lines, "Plain blank", "{Quantity} * BLANK()")
	for _, r := range o.lineRecords[2:] {
		got, _ := exact(o.admin, o.lines.ID, r.ID)
		if got[o.amount.ID.String()] != got[plain.ID.String()] {
			t.Errorf("a blank lookup gives %v, a blank field %v", got[o.amount.ID.String()], got[plain.ID.String()])
		}
	}
	filled := o.formula(o.lines, "Or zero", "IF(ISBLANK({Unit price}), 0, {Amount})")
	wantValue(o.admin, o.lines.ID, o.lineRecords[3].ID, filled, "0")

	// Its own failure, and one that comes in through a lookup and a rollup.
	updateRecords(o.admin, o.orders.ID, api.RecordPatch{ID: o.order.ID, Values: map[string]any{o.parts.ID.String(): 0}})
	wantFailure(o.admin, o.orders.ID, o.order.ID, o.perPart, "divisionByZero")
	doubled := o.formula(o.orders, "Doubled", "{Per parcel} * 2")
	wantFailure(o.admin, o.orders.ID, o.order.ID, doubled, "divisionByZero")

	// A rollup leaves a failed value out, as it leaves out a blank one, and
	// reports the failure when nothing else is left.
	inverse := o.formula(o.products, "Inverse", "1 / ({Price} - 0.1)")
	seen := o.lookup(o.lines, "Inverse price", o.product, inverse, "first")
	reads := o.formula(o.lines, "Reads inverse", "{Inverse price} + 1")
	sum := o.rollup(o.orders, "Inverse sum", o.orderLines, reads, "sum")
	again := o.formula(o.orders, "Again", "{Inverse sum} + 1")
	wantFailure(o.admin, o.lines.ID, o.lineRecords[0].ID, seen, "divisionByZero")
	wantFailure(o.admin, o.lines.ID, o.lineRecords[0].ID, reads, "divisionByZero")
	updateRecords(o.admin, o.orders.ID, api.RecordPatch{ID: o.order.ID, Values: map[string]any{o.orderLines.ID.String(): recordIDs(o.lineRecords[:1])}})
	wantFailure(o.admin, o.orders.ID, o.order.ID, sum, "divisionByZero")
	wantFailure(o.admin, o.orders.ID, o.order.ID, again, "divisionByZero")
}

func TestTheKindOfALinkedInputFollowsItsResult(t *testing.T) {
	o := startOrders(t)
	c := o.admin
	lname := primary(c, o.lines)
	o.lookup(o.lines, "Launched on", o.product, o.launched, "first")
	o.rollup(o.orders, "Labels", o.orderLines, lname, "concat")
	o.rollup(o.orders, "Line count", o.orderLines, lname, "count")
	lines, orders := o.lineRecords[0].ID, o.order.ID

	wantValue(c, o.lines.ID, lines, o.formula(o.lines, "Next day", "DATEADD({Launched on}, 1, \"days\")"), "2026-01-06")
	wantValue(c, o.orders.ID, orders, o.formula(o.orders, "Label length", "LEN({Labels}) > 10"), true)
	wantValue(c, o.orders.ID, orders, o.formula(o.orders, "One more", "{Line count} + 1"), "5")

	big := o.formula(o.products, "Dear", "{Price} > 100")
	o.rollup(o.lines, "Any dear", o.product, big, "any")
	wantValue(c, o.lines.ID, lines, o.formula(o.lines, "Word", "IF({Any dear}, \"dear\", \"cheap\")"), "cheap")

	created := fieldNamed(c, o.products, "Created")
	o.lookup(o.lines, "Product created", o.product, created, "first")
	wantValue(c, o.lines.ID, lines, o.formula(o.lines, "Has stamp", "ISBLANK({Product created})"), false)

	for name, want := range map[string]string{"Next day": "date", "Label length": "boolean", "One more": "number", "Word": "text"} {
		table := getTable(c, o.lines.ID)
		if name == "Label length" || name == "One more" {
			table = getTable(c, o.orders.ID)
		}
		opts := tableField(t, table, name).Options.(map[string]any)
		if opts["resultType"] != want || opts["derived"] != true {
			t.Errorf("%s: %v, want the result %s and derived", name, opts, want)
		}
	}

	// Links are not a value a formula can calculate with.
	refuse := map[string]any{"name": "Bad", "type": "formula", "options": map[string]any{"formula": "{Product}"}}
	c.send(http.MethodPost, url("tables", o.lines.ID.String(), "fields"), refuse).refused(http.StatusUnprocessableEntity, "cannot be used in a formula")
}

func TestADerivedFormulaIsNotAQuery(t *testing.T) {
	o := startOrders(t)
	c, id := o.admin, o.amount.ID
	field := tableField(t, getTable(c, o.lines.ID), "Amount")
	if field.Sortable || len(field.FilterOperators) != 0 {
		t.Errorf("the API offers sorting (%v) or filtering (%v)", field.Sortable, field.FilterOperators)
	}
	gt := api.Filter{Operator: "gt", FieldID: &id, Value: 1}
	path := func(last string) string { return url("tables", o.lines.ID.String(), "records", last) }
	const why = "calculated from linked records"
	for what, r := range map[string]response{
		"sort":    c.send(http.MethodPost, path("query"), api.RecordsQuery{Sorts: []api.Sort{{FieldID: id, Direction: "asc"}}}),
		"filter":  c.send(http.MethodPost, path("query"), api.RecordsQuery{Filter: &gt}),
		"colour":  c.send(http.MethodPost, path("query"), api.RecordsQuery{ColorRules: []api.GridColorRule{{Color: "#ff0000", Filter: &gt}}}),
		"group":   c.send(http.MethodPost, path("groups"), api.RecordGroupsQuery{GroupFields: []uuid.UUID{id}}),
		"summary": c.send(http.MethodPost, path("summaries"), api.RecordSummariesQuery{Columns: []api.ColumnSummary{{FieldID: id, Operator: "sum"}}}),
	} {
		if r.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: status %d: %s", what, r.status, r.body)
		} else if what != "group" && what != "summary" && !strings.Contains(string(r.body), why) {
			t.Errorf("%s does not say why: %s", what, r.body)
		}
	}
	// Searching passes over it, and a client cannot claim it is a plain one.
	query(c, o.lines.ID, api.RecordsQuery{Search: "0.3"})
	updateField(c, id, map[string]any{"options": map[string]any{"formula": "{Unit price}", "derived": false}}).wantStatus(http.StatusOK)
	if opts := tableField(t, getTable(c, o.lines.ID), "Amount").Options.(map[string]any); opts["derived"] != true {
		t.Errorf("a client took the mark off: %v", opts)
	}
}

func TestADerivedFormulaCannotCloseACycle(t *testing.T) {
	o := startOrders(t)
	// Total reads Amount; Amount may not read something that reads Total.
	order := addField(o.admin, o.lines.ID, "Order", "link", linkBody(o.orders.ID, "", ""))
	o.lookup(o.lines, "Order total", order, o.total, "first")
	updateField(o.admin, o.amount.ID, map[string]any{"options": map[string]any{"formula": "{Order total} * 2"}}).
		wantStatus(http.StatusUnprocessableEntity)
	updateField(o.admin, o.amount.ID, map[string]any{"options": map[string]any{"formula": "{Amount} * 2"}}).
		wantStatus(http.StatusUnprocessableEntity)
	wantValue(o.admin, o.lines.ID, o.lineRecords[0].ID, o.amount, "0.30")
}

func TestALookupThatAFormulaReadsCannotBeTrashed(t *testing.T) {
	o := startOrders(t)
	trashField(o.admin, o.unitPrice.ID).refused(http.StatusConflict, "Amount")
	trashField(o.admin, o.amount.ID).refused(http.StatusConflict, "Total")
	found := fieldImpact(o.admin, o.price.ID)
	impact := impactIDs(append(found.Direct, found.Transitive...))
	for _, f := range []api.Field{o.unitPrice, o.amount, o.total, o.perPart} {
		if !slices.Contains(impact, f.ID) {
			t.Errorf("the impact of the price does not list %s", f.Name)
		}
	}

	// A plain formula in the trash whose input became a derived one meanwhile
	// does not come back as something it is not.
	base := o.formula(o.lines, "Double", "{Quantity} * 2")
	reader := o.formula(o.lines, "Reader", "{Double} + 1")
	updateField(o.admin, base.ID, map[string]any{"options": map[string]any{"formula": "{Unit price} * 2"}}).
		refused(http.StatusConflict, "Take the field out")
	trashField(o.admin, reader.ID).wantStatus(http.StatusNoContent)
	updateField(o.admin, base.ID, map[string]any{"options": map[string]any{"formula": "{Unit price} * 2"}}).wantStatus(http.StatusOK)
	restore(o.admin, trashItem(o.admin, o.ws.ID, "field", reader.ID)).refused(http.StatusUnprocessableEntity, "cannot come back")
}

func TestAViewOutlivesAFormulaThatBecomesDerived(t *testing.T) {
	o := startOrders(t)
	c := o.admin
	enableMCP(c)
	f := o.formula(o.lines, "Score", "{Quantity} * 2")
	view := createView(c, o.lines.ID, "By score")
	config := map[string]any{
		"filter":     api.Filter{Operator: "gt", FieldID: &f.ID, Value: 100},
		"sorts":      []map[string]any{{"fieldId": f.ID, "direction": "desc"}},
		"groups":     []map[string]any{{"fieldId": f.ID, "direction": "asc"}},
		"summaries":  []map[string]any{{"fieldId": f.ID, "operator": "sum"}},
		"colorRules": []map[string]any{{"color": "#ff0000", "filter": api.Filter{Operator: "gt", FieldID: &f.ID, Value: 3}}},
	}
	c.ok(http.MethodPatch, urlPathView(view.ID.String()), map[string]any{"config": config}, nil)
	var link struct {
		Path string `json:"path"`
	}
	c.ok(http.MethodPost, urlPathView(view.ID.String())+"/link", map[string]any{}, &link)
	s := o.s
	s.browser().send(http.MethodGet, link.Path, nil).wantStatus(http.StatusOK)

	o.becomesDerived(f)

	// The table with its views still loads, and an export of the view works.
	getTable(c, o.lines.ID)
	exported := c.send(http.MethodPost, url("tables", o.lines.ID.String(), "export"), api.ExportRequest{Format: "csv", ViewID: &view.ID})
	exported.wantStatus(http.StatusOK)
	if !strings.Contains(string(exported.body), "0.3") || !strings.Contains(string(exported.body), "Three lamps") {
		t.Errorf("the export: %s", exported.body)
	}
	// Strangers never see more than the filter allowed.
	if shared := s.browser().send(http.MethodGet, link.Path, nil); shared.status == http.StatusOK || strings.Contains(string(shared.body), "Three lamps") {
		t.Errorf("the shared link shows records its filter hid: %d %s", shared.status, shared.body)
	}
	// An agent gets the records, and is told what was left out.
	agent := mcpClient{t: t, s: s, token: createGrantToken(c, "reader", api.TokenGrant{WorkspaceID: o.ws.ID, Capabilities: []string{"read"}}).Secret}
	got := agent.call("deskdb_query_records", map[string]any{"base": "Shop", "table": "Order lines", "view": "By score"})
	if len(rows(got)) != 4 || !strings.Contains(jsonOf(got), "were ignored") {
		t.Errorf("the agent's answer: %s", jsonOf(got))
	}
	described := jsonOf(agent.call("deskdb_describe_base", map[string]any{"base": "Shop", "detail": "full"}))
	if !strings.Contains(described, "calculated from linked records") {
		t.Errorf("the description does not mark the formula: %s", described)
	}

	// Copies: a table, and a base through its template, with the records.
	copied := duplicateTable(c, o.lines.ID, "Copy", true)
	first := recordNamed(c, copied, "Three lamps")
	wantValue(c, copied.ID, first.ID, tableField(t, copied, "Amount"), "0.30")
	doc, _, _ := exportTemplate(c, o.base.ID, true)
	imported := importOK(c, o.ws.ID, map[string]any{"template": doc, "includeRecords": true})
	for _, summary := range listTables(c, imported.ID) {
		if summary.Name != "Order lines" {
			continue
		}
		table := getTable(c, summary.ID)
		wantValue(c, table.ID, recordNamed(c, table, "Three lamps").ID, tableField(t, table, "Amount"), "0.30")
		if v := jsonOf(viewByName(t, table.Views, "By score")); strings.Contains(v, tableField(t, table, "Score").ID.String()) {
			t.Errorf("the imported view still uses the formula: %s", v)
		}
	}
}

func TestADerivedFormulaFollowsTheViewersRules(t *testing.T) {
	o := startOrders(t)
	c := o.admin
	editor := o.s.member(o.ws.ID, "orders-editor@example.org", "Eve", authz.RoleEditor)
	wantValue(editor, o.lines.ID, o.lineRecords[0].ID, o.amount, "0.30")

	hide := func(table api.Table, fields ...api.Field) {
		t.Helper()
		var rules []api.FieldAccessRule
		for _, f := range fields {
			rules = append(rules, api.FieldAccessRule{FieldID: f.ID, Access: api.RoleFieldAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}})
		}
		c.ok(http.MethodPut, url("tables", table.ID.String(), "permissions"), api.TableAccessRequest{
			Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"}, Fields: rules,
		}, nil)
	}
	// The price is hidden: whatever reads it, through three tables, tells the
	// editor nothing about it.
	hide(o.products, o.price)
	for _, r := range []response{
		getRecord(editor, o.lines.ID, o.lineRecords[1].ID),
		getRecord(editor, o.orders.ID, o.order.ID),
		editor.send(http.MethodPost, url("tables", o.lines.ID.String(), "records", "query"), api.RecordsQuery{}),
		editor.send(http.MethodPost, url("tables", o.orders.ID.String(), "export"), api.ExportRequest{Format: "json"}),
	} {
		r.wantStatus(http.StatusOK)
		if strings.Contains(string(r.body), "123456789") || strings.Contains(string(r.body), "617283945") {
			t.Errorf("the hidden price shows: %s", r.body)
		}
	}
	// The owner still sees it.
	wantValue(c, o.orders.ID, o.order.ID, o.total, "12345678901234568.19")
	hide(o.products)
	wantValue(editor, o.lines.ID, o.lineRecords[0].ID, o.amount, "0.30")
}

func TestADerivedFormulaOverPersonalData(t *testing.T) {
	h := newPersonalBase(t)
	c := h.ada
	o := &orderBase{s: h.s, admin: c}
	double := o.formula(h.teams, "Payroll twice", "{Payroll} * 2")
	band := o.formula(h.teams, "Pay band", "ROUND({Payroll} / 1000000, 0)")
	if f := tableField(t, getTable(c, h.teams.ID), "Payroll twice"); !f.Personal {
		t.Errorf("a formula over a personal rollup is not personal: %+v", f)
	}
	c.ok(http.MethodPatch, url("fields", band.ID.String()), map[string]any{"notPersonal": true}, nil)
	for role, member := range h.restricted() {
		body := member.send(http.MethodPost, url("tables", h.teams.ID.String(), "records", "query"), api.RecordsQuery{}).body
		h.noSecret(t, string(role)+": the teams", body)
		if strings.Contains(string(body), double.ID.String()) || strings.Contains(string(body), "1975308") {
			t.Errorf("%s sees the doubled payroll: %s", role, body)
		}
		// The exception shows its result, and only that.
		if !strings.Contains(string(body), `"`+band.ID.String()+`":1`) {
			t.Errorf("%s does not see the band: %s", role, body)
		}
		h.noSecret(t, string(role)+": the table", member.send(http.MethodGet, url("tables", h.teams.ID.String()), nil).body)
	}
}

// queryCounter counts the statements a pool sends.
type queryCounter struct{ n atomic.Int64 }

func (q *queryCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	q.n.Add(1)
	return ctx
}
func (*queryCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestDerivedFormulasTakeTheSameNumberOfQueriesForAnyPage(t *testing.T) {
	o := startOrders(t)
	// More formulas on the same page, one of which reads another.
	o.formula(o.orders, "With tax", "{Total} * 1.19")
	o.formula(o.orders, "With tax per parcel", "{With tax} / {Parcels}")
	const more = 199
	lamp := recordNamed(o.admin, o.products, "Lamp").ID.String()
	lines := make([]api.RecordInput, more)
	for i := range lines {
		lines[i] = api.RecordInput{Values: map[string]any{
			primary(o.admin, o.lines).ID.String(): fmt.Sprintf("Line %d", i), o.quantity.ID.String(): i + 1, o.product.ID.String(): []string{lamp},
		}}
	}
	stored := addRecordsWith(o.admin, o.lines.ID, lines)
	inputs := make([]api.RecordInput, more)
	oname := primary(o.admin, o.orders).ID.String()
	for i := range inputs {
		inputs[i] = api.RecordInput{Values: map[string]any{oname: fmt.Sprintf("Order %d", i+2), o.parts.ID.String(): 1, o.orderLines.ID.String(): []string{stored[i].ID.String()}}}
	}
	addRecordsWith(o.admin, o.orders.ID, inputs)

	counter := &queryCounter{}
	cfg := o.s.pool.Config()
	cfg.ConnConfig.Tracer = counter
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	svc := records.New(pool, o.s.app.Tables, records.Options{Collations: o.s.app.Collations, TimeSeries: o.s.app.TimeSeries})
	actor := o.s.actorOf(adminEmail)
	run := func(limit int) (int64, api.RecordsPage) {
		t.Helper()
		before := counter.n.Load()
		page, err := svc.Query(t.Context(), actor, o.orders.ID, records.Query{Limit: limit})
		if err != nil {
			t.Fatal(err)
		}
		return counter.n.Load() - before, page
	}
	run(1) // connects
	one, first := run(1)
	many, all := run(200)
	if len(first.Records) != 1 || len(all.Records) != 200 {
		t.Fatalf("pages of %d and %d records", len(first.Records), len(all.Records))
	}
	if one != many || one == 0 {
		t.Errorf("1 record takes %d queries, 200 records take %d", one, many)
	}
	t.Logf("%d queries a page", one)
	for _, r := range all.Records {
		if r.Values[o.perPart.ID.String()] == nil {
			t.Fatalf("a record without a result: %+v", r)
		}
	}
}
