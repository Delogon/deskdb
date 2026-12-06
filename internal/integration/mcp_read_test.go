package integration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
)

// M6-A06: the read tools of the MCP endpoint, against a real server, with a
// token that may only read.

var readTools = []string{
	"deskdb_aggregate", "deskdb_check_expression", "deskdb_describe_base", "deskdb_get_record",
	"deskdb_list_bases", "deskdb_query_records", "deskdb_record_history", "deskdb_search",
}

// shop is a base with every kind of value the read tools shape: a select, a
// number, a date, long text, a formula, a link and a lookup.
type shop struct {
	*mcpFixture
	orders, customers api.Table
	item, status      api.Field
	amount, due       api.Field
	notes, total      api.Field
	customer          api.Field
	region            api.Field
	options           map[string]string
	longText          string
	records           []api.Record
	ann               api.Record
}

func newShop(t *testing.T) *shop {
	f := newMCPFixture(t)
	ada := f.ada
	sh := &shop{mcpFixture: f}
	sh.customers = createTable(ada, f.baseA.ID, "Customers")
	cname := primary(ada, sh.customers)
	sh.region = addField(ada, sh.customers.ID, "Region", "text", nil)
	custs := addRecordsWith(ada, sh.customers.ID, []api.RecordInput{
		{Values: map[string]any{cname.ID.String(): "Acme", sh.region.ID.String(): "North"}},
		{Values: map[string]any{cname.ID.String(): "Birch", sh.region.ID.String(): "South"}},
	})

	sh.orders = createTable(ada, f.baseA.ID, "Orders")
	sh.item = primary(ada, sh.orders)
	sh.status = fieldNamed(ada, sh.orders, "Status")
	sh.options = optionIDs(sh.status)
	sh.amount = addField(ada, sh.orders.ID, "Amount", "number", map[string]any{"format": "integer"})
	sh.due = addField(ada, sh.orders.ID, "Due", "date", nil)
	sh.notes = fieldNamed(ada, sh.orders, "Notes")
	sh.total = addField(ada, sh.orders.ID, "Double", "formula", map[string]any{"formula": "{Amount} * 2"})
	sh.customer = addField(ada, sh.orders.ID, "Customer", "link", linkBody(sh.customers.ID, "", ""))
	addField(ada, sh.orders.ID, "Customer region", "lookup",
		map[string]any{"linkFieldId": sh.customer.ID, "targetFieldId": sh.region.ID, "mode": "first"})
	sh.longText = strings.Repeat("long text ", 120)

	v := func(name, status string, amount int, due, notes string, cust int) api.RecordInput {
		values := map[string]any{
			sh.item.ID.String(): name, sh.status.ID.String(): sh.options[status], sh.amount.ID.String(): amount,
			sh.due.ID.String(): due, sh.notes.ID.String(): notes,
		}
		if cust >= 0 {
			values[sh.customer.ID.String()] = []string{custs[cust].ID.String()}
		}
		return api.RecordInput{Values: values}
	}
	sh.records = addRecordsWith(ada, sh.orders.ID, []api.RecordInput{
		v("Anvil", "To do", 100, "2026-03-01", sh.longText, 0),
		v("Bolt", "To do", 50, "2026-01-15", "short", 0),
		v("Chain", "In progress", 70, "2026-02-10", "", 1),
		v("Drill", "Done", 30, "2026-04-01", "", -1),
	})
	sh.ann = sh.records[0]
	return sh
}

func rows(res map[string]any) []map[string]any {
	var out []map[string]any
	for _, r := range res["data"].([]any) {
		out = append(out, r.(map[string]any))
	}
	return out
}

// values of a query row, as "Name:Status" pairs for the given fields.
func pick(rs []map[string]any, fields ...string) []string {
	var out []string
	for _, r := range rs {
		vals := r["values"].(map[string]any)
		var parts []string
		for _, f := range fields {
			parts = append(parts, fmt.Sprint(vals[f]))
		}
		out = append(out, strings.Join(parts, ":"))
	}
	return out
}

func TestMCPReadToolsListIsStable(t *testing.T) {
	f := newMCPFixture(t)
	first := f.read.rawPost("tools/list", nil, nil)
	first.wantStatus(http.StatusOK)
	second := f.read.rawPost("tools/list", nil, nil)
	if !bytes.Equal(first.body, second.body) {
		t.Errorf("tools/list differs between two calls")
	}
	got := f.read.toolNames()
	if !sort.StringsAreSorted(got) {
		t.Errorf("tools are not listed by name: %v", got)
	}
	for _, name := range readTools {
		if !slices.Contains(got, name) {
			t.Errorf("a read token does not see %s: %v", name, got)
		}
	}
	// Descriptions say which tool to use for what.
	var list struct {
		Result struct {
			Tools []struct {
				Name, Description string
				Annotations       struct{ ReadOnlyHint bool }
			}
		}
	}
	first.into(&list)
	desc := map[string]string{}
	for _, tool := range list.Result.Tools {
		desc[tool.Name] = tool.Description
	}
	if !strings.Contains(desc["deskdb_query_records"], "deskdb_aggregate") || !strings.Contains(desc["deskdb_aggregate"], "deskdb_query_records") {
		t.Errorf("the descriptions of query and aggregate do not point at each other")
	}
}

func TestMCPDescribeBaseFullDetail(t *testing.T) {
	sh := newShop(t)
	// A saved view with a filter and a sort, read back in words.
	view := createView(sh.ada, sh.orders.ID, "Open orders")
	sh.ada.ok(http.MethodPatch, url("views", view.ID.String()), map[string]any{"config": map[string]any{
		"filter": map[string]any{"operator": "and", "args": []any{
			map[string]any{"operator": "eq", "fieldId": sh.status.ID, "value": sh.options["To do"]},
			map[string]any{"operator": "isNotEmpty", "fieldId": sh.customer.ID},
		}},
		"sorts": []any{map[string]any{"fieldId": sh.amount.ID, "direction": "desc"}},
	}}, nil)

	concise := sh.read.call("deskdb_describe_base", map[string]any{"base": "Projects", "tables": []string{"Orders"}})["data"].(map[string]any)
	if concise["filterOperators"] != nil {
		t.Errorf("concise detail lists operators")
	}
	tb := concise["tables"].([]any)
	if len(tb) != 1 || tb[0].(map[string]any)["table"] != "Orders" {
		t.Fatalf("the table list: %v", tb)
	}
	if tb[0].(map[string]any)["fields"].([]any)[0].(map[string]any)["id"] != nil {
		t.Errorf("concise fields carry ids")
	}

	full := sh.read.call("deskdb_describe_base", map[string]any{"base": "Projects", "detail": "full", "tables": []string{sh.orders.ID.String()}})["data"].(map[string]any)
	fields := map[string]map[string]any{}
	for _, x := range full["tables"].([]any)[0].(map[string]any)["fields"].([]any) {
		fields[x.(map[string]any)["name"].(string)] = x.(map[string]any)
	}
	if got := fields["Status"]["choices"]; fmt.Sprint(got) != "[To do In progress Done]" {
		t.Errorf("select choices %v", got)
	}
	if fields["Double"]["formula"] != "{Amount} * 2" {
		t.Errorf("formula %v", fields["Double"]["formula"])
	}
	if fields["Customer"]["linksTo"] != "Customers" {
		t.Errorf("link target %v", fields["Customer"]["linksTo"])
	}
	if fields["Customer region"]["reads"] != "Customer > Region (first)" {
		t.Errorf("lookup reads %v", fields["Customer region"]["reads"])
	}
	// The operators come from the registry of field types.
	ops := full["filterOperators"].(map[string]any)
	for _, id := range []fieldtypes.ID{fieldtypes.Number, fieldtypes.SingleSelect, fieldtypes.LongText, fieldtypes.Date} {
		typ, _ := sh.s.app.Tables.FieldType(id)
		var want []string
		for _, op := range typ.Operators() {
			want = append(want, string(op))
		}
		var got []string
		for _, op := range ops[string(id)].([]any) {
			got = append(got, op.(string))
		}
		if !slices.Equal(got, want) {
			t.Errorf("operators of %s: %v, registry says %v", id, got, want)
		}
	}
	if fields["Double"]["filterOperators"] == nil {
		t.Errorf("a formula lists its own operators")
	}
	var found map[string]any
	for _, v := range full["tables"].([]any)[0].(map[string]any)["views"].([]any) {
		if v.(map[string]any)["name"] == "Open orders" {
			found = v.(map[string]any)
		}
	}
	if found == nil || found["filter"] != `Status is "To do" and Customer is not empty` || found["sorts"] != "Amount descending" {
		t.Errorf("the view in words: %v", found)
	}
}

func TestMCPQueryRecordsShapesValues(t *testing.T) {
	sh := newShop(t)
	q := func(args map[string]any) map[string]any {
		args["table"] = "Orders"
		return sh.read.call("deskdb_query_records", args)
	}
	// Select values read as names, and a filter takes the name too.
	res := q(map[string]any{
		"filter": map[string]any{"operator": "eq", "field": "Status", "value": "in progress"},
		"fields": []string{"Name", "Status"},
	})
	if got := pick(rows(res), "Name", "Status"); strings.Join(got, ",") != "Chain:In progress" {
		t.Errorf("filter by option name: %v", got)
	}
	res = q(map[string]any{
		"filter": map[string]any{"operator": "and", "args": []any{
			map[string]any{"operator": "gte", "field": "Amount", "value": 50},
			map[string]any{"operator": "contains", "field": sh.item.ID.String(), "value": "o"},
		}},
		"sorts": []any{map[string]any{"field": "Amount"}},
	})
	if got := pick(rows(res), "Name", "Amount"); strings.Join(got, ",") != "Bolt:50" {
		t.Errorf("by field id and name: %v", got)
	}
	_, msg := sh.read.callRaw("deskdb_query_records", map[string]any{"table": "Orders",
		"filter": map[string]any{"operator": "eq", "field": "Status", "value": "Sent"}})
	if !strings.Contains(msg, "'Sent' is not an option of field 'Status'. Options: To do, In progress, Done.") {
		t.Errorf("unknown option: %q", msg)
	}

	// Long text is cut with a note in a list, whole in get_record.
	res = q(map[string]any{"filter": map[string]any{"operator": "eq", "field": "Name", "value": "Anvil"}})
	notes := rows(res)[0]["values"].(map[string]any)["Notes"].(string)
	if len([]rune(notes)) > 700 || !strings.Contains(notes, "[cut:") || !strings.Contains(res["hint"].(string), "cut at 500") {
		t.Errorf("long text in a list: %d characters, hint %v", len(notes), res["hint"])
	}
	rec := sh.read.call("deskdb_get_record", map[string]any{"table": "Orders", "record": sh.ann.ID.String()})["data"].(map[string]any)
	if rec["values"].(map[string]any)["Notes"] != sh.longText {
		t.Errorf("get_record cut the long text")
	}
	if rec["values"].(map[string]any)["Status"] != "To do" {
		t.Errorf("status %v", rec["values"].(map[string]any)["Status"])
	}
	links := rec["values"].(map[string]any)["Customer"].([]any)
	if len(links) != 1 || links[0].(map[string]any)["label"] != "Acme" {
		t.Errorf("linked records by label: %v", links)
	}
	if rec["values"].(map[string]any)["Customer region"] == nil {
		t.Errorf("lookup value missing: %v", rec["values"])
	}

	// A saved view applies: its filter, its sort.
	view := createView(sh.ada, sh.orders.ID, "Big open")
	sh.ada.ok(http.MethodPatch, url("views", view.ID.String()), map[string]any{"config": map[string]any{
		"filter": map[string]any{"operator": "eq", "fieldId": sh.status.ID, "value": sh.options["To do"]},
		"sorts":  []any{map[string]any{"fieldId": sh.amount.ID, "direction": "asc"}},
	}}, nil)
	res = q(map[string]any{"view": "Big open", "fields": []string{"Name"}})
	if got := pick(rows(res), "Name"); strings.Join(got, ",") != "Bolt,Anvil" {
		t.Errorf("view: %v", got)
	}
	_, msg = sh.read.callRaw("deskdb_query_records", map[string]any{"table": "Orders", "view": "Nope"})
	if !strings.Contains(msg, "Unknown view 'Nope'") || !strings.Contains(msg, "Big open") {
		t.Errorf("unknown view: %q", msg)
	}
}

func TestMCPSearchAggregateHistoryAndCheck(t *testing.T) {
	sh := newShop(t)
	// Search finds a record by a word of its value.
	res := sh.read.call("deskdb_search", map[string]any{"text": "anvil"})
	hits := rows(res)
	if len(hits) != 1 || hits[0]["kind"] != "record" || hits[0]["id"] != sh.ann.ID.String() || hits[0]["table"] != "Orders" {
		t.Errorf("search: %v", hits)
	}
	_, msg := sh.read.callRaw("deskdb_search", map[string]any{"base": "Secrets", "text": "x"})
	if !strings.Contains(msg, "Unknown base") {
		t.Errorf("search in a base out of reach: %q", msg)
	}

	// Aggregate: groups, metrics, a filter.
	res = sh.read.call("deskdb_aggregate", map[string]any{
		"table": "Orders", "groupBy": []string{"Status"},
		"metrics": []any{map[string]any{"operator": "sum", "field": "Amount"}, map[string]any{"operator": "max", "field": "Due"}},
	})
	got := map[string]string{}
	for _, g := range rows(res) {
		m := g["metrics"].(map[string]any)
		got[g["group"].(map[string]any)["Status"].(string)] = fmt.Sprint(g["count"], " ", m["sum(Amount)"], " ", m["max(Due)"])
	}
	want := map[string]string{"To do": "2 150 2026-03-01", "In progress": "1 70 2026-02-10", "Done": "1 30 2026-04-01"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("group %s: %q, want %q (all: %v)", k, got[k], v, got)
		}
	}
	res = sh.read.call("deskdb_aggregate", map[string]any{
		"table": "Orders", "metrics": []any{map[string]any{"operator": "average", "field": "Amount"}, map[string]any{"operator": "min", "field": "Amount"}},
		"filter": map[string]any{"operator": "neq", "field": "Status", "value": "Done"},
	})
	one := rows(res)[0]
	om, _ := one["metrics"].(map[string]any)
	if one["count"] != float64(3) || fmt.Sprint(om["min(Amount)"]) != "50" || fmt.Sprintf("%.2f", om["average(Amount)"]) != "73.33" {
		t.Errorf("total: %v", one)
	}
	two := sh.read.call("deskdb_aggregate", map[string]any{"table": "Orders", "groupBy": []string{"Status", "Due"}})
	if len(rows(two)) == 0 {
		t.Errorf("group by two fields: %v", two)
	}
	for _, bad := range []map[string]any{
		{"table": "Orders", "metrics": []any{map[string]any{"operator": "sum", "field": "Name"}}},
		{"table": "Orders", "metrics": []any{map[string]any{"operator": "sum"}}},
		{"table": "Orders", "groupBy": []string{"Status", "Name", "Amount"}},
		{"table": "Orders", "groupBy": []string{"Stauts"}},
		{"table": "Orders", "groupBy": []string{"Customer region"}},
	} {
		if _, msg := sh.read.callRaw("deskdb_aggregate", bad); msg == "" {
			t.Errorf("aggregate %v was accepted", bad)
		}
	}

	// History: the write of this fixture, with the person and the source.
	sh.ada.ok(http.MethodPatch, url("tables", sh.orders.ID.String(), "records"), api.RecordsUpdate{Records: []api.RecordPatch{
		{ID: sh.ann.ID, Values: map[string]any{sh.amount.ID.String(): 120, sh.status.ID.String(): sh.options["In progress"]}},
	}}, nil)
	res = sh.read.call("deskdb_record_history", map[string]any{"table": "Orders", "record": sh.ann.ID.String(), "limit": 1})
	entries := rows(res)
	if len(entries) != 1 || entries[0]["action"] != "update" || res["truncated"] != true || res["nextCursor"] == nil {
		t.Fatalf("history page 1: %v", res)
	}
	changes := entries[0]["changes"].([]any)
	var seen []string
	for _, c := range changes {
		c := c.(map[string]any)
		seen = append(seen, fmt.Sprint(c["field"], ":", c["from"], ">", c["to"]))
	}
	slices.Sort(seen)
	if strings.Join(seen, "|") != "Amount:100>120|Status:To do>In progress" {
		t.Errorf("history changes %v", seen)
	}
	older := sh.read.call("deskdb_record_history", map[string]any{"table": "Orders", "record": sh.ann.ID.String(), "cursor": res["nextCursor"]})
	if len(rows(older)) != 1 || rows(older)[0]["action"] != "create" {
		t.Errorf("history page 2: %v", older)
	}
	_, msg = sh.read.callRaw("deskdb_record_history", map[string]any{"table": "Orders", "record": "not-an-id"})
	if !strings.Contains(msg, "not a record id") {
		t.Errorf("history of a bad id: %q", msg)
	}

	// check_expression: normal form, words, positions.
	chk := func(args map[string]any) map[string]any {
		args["table"] = "Orders"
		return sh.read.call("deskdb_check_expression", args)["data"].(map[string]any)
	}
	ok := chk(map[string]any{"filter": map[string]any{"operator": "or", "args": []any{
		map[string]any{"operator": "eq", "field": "status", "value": "to do"},
		map[string]any{"operator": "gt", "field": "Amount", "value": 60},
	}}})
	if ok["valid"] != true || ok["inWords"] != `Status is "To do" or Amount is greater than 60` {
		t.Errorf("valid filter: %v", ok)
	}
	bad := chk(map[string]any{"filter": map[string]any{"operator": "and", "args": []any{
		map[string]any{"operator": "eq", "field": "Status", "value": "To do"},
		map[string]any{"operator": "gt", "field": "Name", "value": 1},
	}}})
	probs, _ := bad["problems"].([]any)
	if bad["valid"] != false || len(probs) != 1 || probs[0].(map[string]any)["path"] != "args[1]" {
		t.Errorf("invalid filter: %v", bad)
	}
	fok := chk(map[string]any{"formula": "{amount} + 1"})
	if fok["valid"] != true || fok["normal"] != "{Amount} + 1" || fok["resultType"] != "number" {
		t.Errorf("valid formula: %v", fok)
	}
	fbad := chk(map[string]any{"formula": "{Amount} +\n {Missing}"})
	probs, _ = fbad["problems"].([]any)
	if fbad["valid"] != false || len(probs) == 0 || probs[0].(map[string]any)["line"] != float64(2) {
		t.Errorf("invalid formula: %v", fbad)
	}
	if _, msg := sh.read.callRaw("deskdb_check_expression", map[string]any{"table": "Orders"}); !strings.Contains(msg, "either") {
		t.Errorf("nothing to check: %q", msg)
	}
	// Nothing was changed by checking.
	if n := query(sh.ada, sh.orders.ID, api.RecordsQuery{}).Records; len(n) != 4 {
		t.Errorf("%d orders", len(n))
	}
}

func TestMCPCursorWalksALargeTableWithoutRepeats(t *testing.T) {
	f := newMCPFixture(t)
	table := createTable(f.ada, f.baseA.ID, "Big")
	name := primary(f.ada, table)
	group := addField(f.ada, table.ID, "Group", "number", nil)
	for batch := 0; batch < 4; batch++ {
		inputs := make([]api.RecordInput, 250)
		for i := range inputs {
			n := batch*250 + i
			inputs[i] = api.RecordInput{Values: map[string]any{name.ID.String(): fmt.Sprintf("row %04d", n), group.ID.String(): n % 7}}
		}
		addRecordsWith(f.ada, table.ID, inputs)
	}
	for _, sorts := range [][]any{nil, {map[string]any{"field": "Group", "direction": "desc"}}} {
		seen := map[string]bool{}
		cursor, pages := "", 0
		for {
			args := map[string]any{"table": "Big", "limit": 200, "fields": []string{"Name"}}
			if sorts != nil {
				args["sorts"] = sorts
			}
			if cursor != "" {
				args["cursor"] = cursor
			}
			res := f.read.call("deskdb_query_records", args)
			pages++
			for _, r := range rows(res) {
				id := r["id"].(string)
				if seen[id] {
					t.Fatalf("record %s came twice", id)
				}
				seen[id] = true
			}
			cursor, _ = res["nextCursor"].(string)
			if cursor == "" {
				if res["truncated"] != false {
					t.Errorf("the last page says truncated")
				}
				break
			}
			if res["truncated"] != true || res["hint"] == nil {
				t.Errorf("a cut page does not say how to go on: %v", res["hint"])
			}
		}
		if len(seen) != 1000 || pages != 5 {
			t.Errorf("sorts %v: %d records in %d pages, want 1000 in 5", sorts, len(seen), pages)
		}
	}
	// The same count, exact, from aggregate.
	res := f.read.call("deskdb_aggregate", map[string]any{"table": "Big"})
	if rows(res)[0]["count"] != float64(1000) {
		t.Errorf("count %v", rows(res)[0])
	}
}

func TestMCPReadToolsKeepHiddenThingsHidden(t *testing.T) {
	h := newHRBase(t)
	enableMCP(h.ada)
	for role, who := range h.restricted() {
		agent := mcpClient{t: t, s: h.s, token: createToken(who, "agent", accessRead, h.ws.ID).Secret}
		name := string(role)
		everything := func(label string, res map[string]any, msg string) {
			t.Helper()
			body, _ := json.Marshal(res)
			h.noSecret(t, name+" "+label, append(body, msg...))
		}
		person := h.person.ID.String()

		d, msg := agent.callRaw("deskdb_describe_base", map[string]any{"detail": "full"})
		everything("describe", d, msg)
		for _, tb := range d["data"].(map[string]any)["tables"].([]any) {
			if tb.(map[string]any)["table"] == "Vault" {
				t.Errorf("%s sees the hidden table", name)
			}
		}
		for _, args := range []map[string]any{{"tables": []string{"Vault"}}, {"tables": []string{h.secret.ID.String()}}} {
			if _, msg := agent.callRaw("deskdb_describe_base", args); !strings.Contains(msg, "Unknown table") || strings.Contains(msg, "Vault,") {
				t.Errorf("%s describing the hidden table: %q", name, msg)
			}
		}
		for _, call := range []struct {
			tool string
			args map[string]any
		}{
			{"deskdb_query_records", map[string]any{"table": "People"}},
			{"deskdb_query_records", map[string]any{"table": "Teams"}},
			{"deskdb_get_record", map[string]any{"table": "People", "record": person}},
			{"deskdb_get_record", map[string]any{"table": "Teams", "record": h.team.ID.String()}},
			{"deskdb_search", map[string]any{"text": "Grace"}},
			{"deskdb_search", map[string]any{"text": "987654"}},
			{"deskdb_search", map[string]any{"text": "TOPSECRET"}},
			{"deskdb_search", map[string]any{"text": "Salary"}},
			{"deskdb_aggregate", map[string]any{"table": "People", "groupBy": []string{"Email"}}},
			{"deskdb_record_history", map[string]any{"table": "People", "record": person}},
			{"deskdb_check_expression", map[string]any{"table": "People", "formula": "{Email}"}},
		} {
			res, msg := agent.callRaw(call.tool, call.args)
			everything(call.tool, res, msg)
		}
		// The linked record in the hidden table, by id and by name.
		if _, msg := agent.callRaw("deskdb_query_records", map[string]any{"table": "Vault"}); !strings.Contains(msg, "Unknown table 'Vault'") {
			t.Errorf("%s reading the hidden table: %q", name, msg)
		}
		if _, msg := agent.callRaw("deskdb_get_record", map[string]any{"table": h.secret.ID.String(), "record": uuid.NewString()}); !strings.Contains(msg, "Unknown table") {
			t.Errorf("%s reading the hidden table by id: %q", name, msg)
		}

		// A filter, sort, group, metric or formula on a hidden field answers as
		// for a field that does not exist.
		ghost := "Nonexistent"
		wants := map[string]string{}
		for _, hidden := range []string{"Salary", h.salary.ID.String(), "Vault code"} {
			for tool, args := range map[string]func(field string) map[string]any{
				"deskdb_query_records": func(field string) map[string]any {
					return map[string]any{"table": "People", "filter": map[string]any{"operator": "gt", "field": field, "value": 1}}
				},
				"deskdb_query_records ": func(field string) map[string]any {
					return map[string]any{"table": "People", "sorts": []any{map[string]any{"field": field}}}
				},
				"deskdb_query_records  ": func(field string) map[string]any {
					return map[string]any{"table": "People", "fields": []string{field}}
				},
				"deskdb_aggregate": func(field string) map[string]any {
					return map[string]any{"table": "People", "groupBy": []string{field}}
				},
				"deskdb_aggregate ": func(field string) map[string]any {
					return map[string]any{"table": "People", "metrics": []any{map[string]any{"operator": "sum", "field": field}}}
				},
			} {
				_, got := agent.callRaw(strings.TrimSpace(tool), args(hidden))
				want, ok := wants[tool]
				if !ok {
					_, want = agent.callRaw(strings.TrimSpace(tool), args(ghost))
					wants[tool] = want
				}
				if got == "" || strings.ReplaceAll(got, hidden, ghost) != want {
					t.Errorf("%s %s on %q: %q, but on a field that does not exist: %q", name, tool, hidden, got, want)
				}
			}
			chk, _ := agent.callRaw("deskdb_check_expression", map[string]any{"table": "People", "formula": "{" + hidden + "} + 1"})
			if chk["data"].(map[string]any)["valid"] != false {
				t.Errorf("%s: a formula over the hidden field %q is valid", name, hidden)
			}
		}

		// What is visible still works.
		res := agent.call("deskdb_query_records", map[string]any{"table": "People", "filter": map[string]any{"operator": "eq", "field": "Email", "value": "grace@example.org"}})
		if len(rows(res)) != 1 {
			t.Errorf("%s: the visible field does not filter: %v", name, res)
		}
	}
}

func TestMCPReadToolsStayInsideTheTokensBases(t *testing.T) {
	f := newMCPFixture(t)
	other := firstTable(f.ada, f.baseB.ID)
	rec := addRecords(f.ada, getTable(f.ada, other.ID), "Hidden record")[0]
	for tool, args := range map[string]map[string]any{
		"deskdb_query_records":    {"table": other.ID.String()},
		"deskdb_get_record":       {"table": other.ID.String(), "record": rec.ID.String()},
		"deskdb_aggregate":        {"table": other.ID.String()},
		"deskdb_record_history":   {"table": other.ID.String(), "record": rec.ID.String()},
		"deskdb_check_expression": {"table": other.ID.String(), "formula": "1"},
		"deskdb_search":           {"base": "Secrets", "text": "Hidden"},
		"deskdb_describe_base":    {"base": f.baseB.ID.String()},
	} {
		res, msg := f.read.callRaw(tool, args)
		if !strings.Contains(msg, "Unknown") {
			t.Errorf("%s on a base the token does not reach: %q %v", tool, msg, res)
		}
		if strings.Contains(msg, "Hidden record") || strings.Contains(msg, "Secrets") && !strings.Contains(msg, "Unknown base 'Secrets'") {
			t.Errorf("%s names what is out of reach: %q", tool, msg)
		}
	}
	// A token for both workspaces finds it, by name too.
	res := f.none.call("deskdb_search", map[string]any{"base": "Secrets", "text": "Hidden"})
	if len(rows(res)) != 1 {
		t.Errorf("search with a token that reaches the base: %v", res)
	}
}
