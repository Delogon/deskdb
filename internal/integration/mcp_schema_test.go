package integration

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
)

// M6-A16: the schema and delete tools of the MCP endpoint, through HTTP.

type mcpSchemaFixture struct {
	s         *server
	ada       *client
	ws        api.WorkspaceInfo
	base      api.Base
	other     api.Base
	deals     api.Table
	companies api.Table
	elsewhere api.Table
	// records has records only; schema adds schema; del adds delete; all has
	// schema and delete; scoped has schema on the CRM base only.
	records, schema, del, all, scoped, ro mcpClient
}

func newMCPSchemaFixture(t *testing.T) *mcpSchemaFixture {
	t.Helper()
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.DataDir = t.TempDir()
		cfg.Limits.RequestsPerMinute = 1_000_000
		cfg.Limits.UserRequestsPerMinute = 1_000_000
		cfg.Limits.TokenRequestsPerMinute = 1_000_000
	})
	ada, ws := s.admin()
	enableMCP(ada)
	f := &mcpSchemaFixture{s: s, ada: ada, ws: ws}
	f.base = createBase(ada, ws.ID, "CRM")
	f.other = createBase(ada, ws.ID, "Archive")
	f.deals = createTable(ada, f.base.ID, "Deals")
	f.companies = createTable(ada, f.base.ID, "Companies")
	f.elsewhere = createTable(ada, f.other.ID, "Elsewhere")
	addField(ada, f.deals.ID, "Company", "link", linkBody(f.companies.ID, "", ""))
	f.deals = getTable(ada, f.deals.ID)
	addRecords(ada, f.companies, "Acme", "Globex")

	grant := func(name string, bases []uuid.UUID, caps ...string) mcpClient {
		secret := createGrantToken(ada, name, api.TokenGrant{WorkspaceID: ws.ID, BaseIDs: bases, Capabilities: append([]string{"read"}, caps...)}).Secret
		return mcpClient{t: t, s: s, token: secret}
	}
	f.ro = grant("reader", nil)
	f.records = grant("records", nil, "records")
	f.schema = grant("schema", nil, "schema")
	f.del = grant("deleter", nil, "records", "delete")
	f.all = grant("all", nil, "records", "schema", "delete")
	f.scoped = grant("scoped", []uuid.UUID{f.base.ID}, "schema")
	return f
}

var schemaTools = []string{"deskdb_create_table", "deskdb_change_fields", "deskdb_delete_records"}

func TestMCPSchemaAndDeleteToolsFollowTheirCapability(t *testing.T) {
	f := newMCPSchemaFixture(t)
	has := func(m mcpClient) []string {
		var out []string
		for _, n := range m.toolNames() {
			if slices.Contains(schemaTools, n) {
				out = append(out, n)
			}
		}
		slices.Sort(out)
		return out
	}
	// A token with records, and a read token, see none of the three.
	for name, m := range map[string]mcpClient{"read": f.ro, "records": f.records} {
		if got := has(m); len(got) != 0 {
			t.Errorf("%s token sees %v", name, got)
		}
	}
	if got := has(f.schema); !slices.Equal(got, []string{"deskdb_change_fields", "deskdb_create_table"}) {
		t.Errorf("schema token sees %v", got)
	}
	if got := has(f.del); !slices.Equal(got, []string{"deskdb_delete_records"}) {
		t.Errorf("delete token sees %v", got)
	}
	if got := has(f.all); len(got) != 3 {
		t.Errorf("full token sees %v", got)
	}

	// Called anyway, a token without the group is told how to get it, and
	// nothing happens.
	const schemaDenied = "This token may not change tables and fields. Its owner can allow that in DeskDB under API tokens."
	const deleteDenied = "This token may not delete records. Its owner can allow deleting in DeskDB under API tokens."
	for _, m := range []mcpClient{f.ro, f.records, f.del} {
		for _, tool := range []string{"deskdb_create_table", "deskdb_change_fields"} {
			if _, msg := m.callRaw(tool, map[string]any{"base": "CRM", "table": "Deals", "name": "Nope"}); msg != schemaDenied {
				t.Errorf("%s: %q", tool, msg)
			}
		}
	}
	for _, m := range []mcpClient{f.ro, f.records, f.schema} {
		if _, msg := m.callRaw("deskdb_delete_records", map[string]any{"table": "Deals", "ids": []any{uuid.NewString()}}); msg != deleteDenied {
			t.Errorf("delete: %q", msg)
		}
	}
	if n := len(listTables(f.ada, f.base.ID)); n != 3 {
		t.Errorf("%d tables after refused calls", n)
	}
}

func TestMCPCreateTableWithFields(t *testing.T) {
	f := newMCPSchemaFixture(t)
	ctx := context.Background()
	res := data(f.schema.call("deskdb_create_table", map[string]any{
		"base": "CRM", "name": "Invoices",
		"fields": []any{
			map[string]any{"name": "Number", "type": "text", "unique": true},
			map[string]any{"name": "Customer", "type": "link", "link_to": "Companies"},
			map[string]any{"name": "Amount", "type": "number", "format": "currency", "currency": "EUR", "required": true},
			map[string]any{"name": "Status", "type": "singleSelect", "choices": []any{"Open", "Paid", "Overdue"}, "description": "Where the invoice stands"},
			map[string]any{"name": "Due", "type": "date"},
			map[string]any{"name": "Quality", "type": "rating", "max_rating": 3},
			map[string]any{"name": "Gross", "type": "formula", "formula": "{Amount} * 1.19"},
			map[string]any{"name": "Seq", "type": "autoNumber"},
		},
	}))
	tableID := uuid.MustParse(res["tableId"].(string))
	fields := res["fields"].([]any)
	if res["table"] != "Invoices" || len(fields) != 8 {
		t.Fatalf("answer: %v", res)
	}
	first := fields[0].(map[string]any)
	if first["primary"] != true || first["id"] == "" || first["name"] != "Number" {
		t.Errorf("first field: %v", first)
	}

	// What the API shows is what was asked for.
	got := getTable(f.ada, tableID)
	if len(got.Fields) != 8 {
		t.Fatalf("%d fields", len(got.Fields))
	}
	by := map[string]api.Field{}
	for _, fld := range got.Fields {
		by[fld.Name] = fld
	}
	if !by["Number"].IsPrimary || !by["Number"].Unique || !by["Amount"].Required || by["Status"].Description != "Where the invoice stands" {
		t.Errorf("fields: %+v", by)
	}
	if by["Customer"].Link == nil || by["Customer"].Link.TargetTableID != f.companies.ID {
		t.Errorf("link: %+v", by["Customer"])
	}
	if by["Status"].Type != "singleSelect" || by["Gross"].Type != "formula" {
		t.Errorf("types: %+v", by)
	}

	// Table and fields are an audit event of the token, via mcp.
	var details string
	if err := f.s.pool.QueryRow(ctx, `SELECT details::text FROM deskdb.audit_events WHERE action = 'table.create' AND object_id = $1`, tableID.String()).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(details, `"via": "mcp"`) && !strings.Contains(details, `"via":"mcp"`) {
		t.Errorf("audit details: %s", details)
	}

	// Without fields the table has a Name field only.
	plain := data(f.schema.call("deskdb_create_table", map[string]any{"base": "CRM", "name": "Plain"}))
	if pf := plain["fields"].([]any); len(pf) != 1 || pf[0].(map[string]any)["name"] != "Name" {
		t.Errorf("plain table: %v", plain)
	}
}

func TestMCPCreateTableRefusesWholeAndNamesTheField(t *testing.T) {
	f := newMCPSchemaFixture(t)
	for what, c := range map[string]struct {
		args map[string]any
		want string
	}{
		"link to another base": {map[string]any{"base": "CRM", "name": "X", "fields": []any{
			map[string]any{"name": "Title", "type": "text"},
			map[string]any{"name": "Ref", "type": "link", "link_to": "Elsewhere"}}}, "fields[1], field 'Ref': link_to: Unknown table 'Elsewhere'"},
		"link to a table by id of another base": {map[string]any{"base": "CRM", "name": "X", "fields": []any{
			map[string]any{"name": "Title", "type": "text"},
			map[string]any{"name": "Ref", "type": "link", "link_to": f.elsewhere.ID.String()}}}, "fields[1], field 'Ref': link_to:"},
		"first field not text": {map[string]any{"base": "CRM", "name": "X", "fields": []any{
			map[string]any{"name": "N", "type": "number"}}}, "must be of type text"},
		"lookup is for the app": {map[string]any{"base": "CRM", "name": "X", "fields": []any{
			map[string]any{"name": "Title", "type": "text"}, map[string]any{"name": "L", "type": "lookup"}}}, "cannot be created here"},
		"option on the wrong type": {map[string]any{"base": "CRM", "name": "X", "fields": []any{
			map[string]any{"name": "Title", "type": "text", "choices": []any{"a"}}}}, "'choices' is for singleSelect and multiSelect fields"},
		"same name twice": {map[string]any{"base": "CRM", "name": "X", "fields": []any{
			map[string]any{"name": "Title", "type": "text"}, map[string]any{"name": "title", "type": "text"}}}, "already used by fields[0]"},
		"table exists":           {map[string]any{"base": "CRM", "name": "deals"}, "already has a table called 'Deals'"},
		"base outside the token": {map[string]any{"base": "Archive", "name": "X"}, "Unknown base 'Archive'"},
		"bad formula": {map[string]any{"base": "CRM", "name": "X", "fields": []any{
			map[string]any{"name": "Title", "type": "text"}, map[string]any{"name": "F", "type": "formula", "formula": "{Nope} +"}}}, "formula"},
	} {
		_, msg := f.scoped.callRaw("deskdb_create_table", c.args)
		if !strings.Contains(msg, c.want) {
			t.Errorf("%s: %q, want it to contain %q", what, msg, c.want)
		}
	}
	// None of it left a table behind.
	if n := len(listTables(f.ada, f.base.ID)); n != 3 {
		t.Errorf("%d tables in CRM, want 3", n)
	}
	if n := len(listTables(f.ada, f.other.ID)); n != 2 {
		t.Errorf("%d tables in Archive, want 2 (its first table and Elsewhere)", n)
	}
}

func TestMCPChangeFields(t *testing.T) {
	f := newMCPSchemaFixture(t)
	ctx := context.Background()
	tbl := getTable(f.ada, f.deals.ID)
	before := len(tbl.Fields)

	res := data(f.schema.call("deskdb_change_fields", map[string]any{
		"base": "CRM", "table": "Deals", "rename_table": "Opportunities",
		"add_fields": []any{
			map[string]any{"name": "Stage", "type": "singleSelect", "choices": []any{"Open", "Won"}},
			map[string]any{"name": "Owner", "type": "email"},
		},
		"change": []any{
			map[string]any{"field": "Company", "new_name": "Customer", "description": "Who buys"},
			map[string]any{"field": "Name", "description": "What we sell"},
		},
	}))
	if res["table"] != "Opportunities" || res["renamedFrom"] != "Deals" || len(res["added"].([]any)) != 2 || len(res["changed"].([]any)) != 2 {
		t.Fatalf("answer: %v", res)
	}
	if !strings.Contains(res["note"].(string), "use the DeskDB app") {
		t.Errorf("note: %v", res["note"])
	}
	for _, a := range res["added"].([]any) {
		if _, err := uuid.Parse(a.(map[string]any)["id"].(string)); err != nil {
			t.Errorf("added field without an id: %v", a)
		}
	}
	got := getTable(f.ada, f.deals.ID)
	if got.Name != "Opportunities" || len(got.Fields) != before+2 {
		t.Fatalf("table: %q with %d fields", got.Name, len(got.Fields))
	}
	by := map[string]api.Field{}
	for _, fld := range got.Fields {
		by[fld.Name] = fld
	}
	if by["Customer"].Description != "Who buys" || by["Name"].Description != "What we sell" || by["Customer"].Type != "link" {
		t.Errorf("fields: %+v", by)
	}
	// Values and ids stay: the renamed field is the same field.
	if by["Customer"].ID != tbl.Fields[len(tbl.Fields)-1].ID {
		t.Errorf("renaming changed the field's id")
	}
	var n int
	if err := f.s.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.audit_events WHERE action IN ('table.rename','field.create','field.update') AND details->>'via' = 'mcp'`).Scan(&n); err != nil || n < 5 {
		t.Errorf("%d audit events with via mcp (%v), want at least 5", n, err)
	}

	// An empty description removes it.
	f.schema.call("deskdb_change_fields", map[string]any{"table": "Opportunities", "base": "CRM", "change": []any{map[string]any{"field": "Customer", "description": ""}}})
	if d := getTable(f.ada, f.deals.ID); func() string {
		for _, fld := range d.Fields {
			if fld.Name == "Customer" {
				return fld.Description
			}
		}
		return "?"
	}() != "" {
		t.Errorf("description not removed")
	}

	for what, c := range map[string]struct {
		args map[string]any
		want string
	}{
		"nothing to do":    {map[string]any{"table": "Opportunities", "base": "CRM"}, "Nothing to do"},
		"unknown field":    {map[string]any{"table": "Opportunities", "base": "CRM", "change": []any{map[string]any{"field": "Stauts", "new_name": "x"}}}, "Unknown field 'Stauts'"},
		"name taken":       {map[string]any{"table": "Opportunities", "base": "CRM", "change": []any{map[string]any{"field": "Owner", "new_name": "stage"}}}, "already used by the field 'Stage'"},
		"added name taken": {map[string]any{"table": "Opportunities", "base": "CRM", "add_fields": []any{map[string]any{"name": "Owner", "type": "text"}}}, "already has a field called 'Owner'"},
		"link elsewhere":   {map[string]any{"table": "Opportunities", "base": "CRM", "add_fields": []any{map[string]any{"name": "Z", "type": "link", "link_to": "Elsewhere"}}}, "link_to: Unknown table 'Elsewhere'"},
		"table name taken": {map[string]any{"table": "Opportunities", "base": "CRM", "rename_table": "companies"}, "already has a table called 'Companies'"},
		"type change":      {map[string]any{"table": "Opportunities", "base": "CRM", "change": []any{map[string]any{"field": "Owner", "type": "text"}}}, "arguments are not valid"},
	} {
		_, msg := f.schema.callRaw("deskdb_change_fields", c.args)
		if !strings.Contains(msg, c.want) {
			t.Errorf("%s: %q, want it to contain %q", what, msg, c.want)
		}
	}
	// Refused calls changed nothing.
	if after := getTable(f.ada, f.deals.ID); after.Name != "Opportunities" || len(after.Fields) != before+2 {
		t.Errorf("a refused call changed the table: %q, %d fields", after.Name, len(after.Fields))
	}
}

func TestMCPSchemaToolsHonourTheOwnersRole(t *testing.T) {
	f := newMCPSchemaFixture(t)
	// A viewer's token can carry schema, but the role decides.
	eve := f.s.member(f.ws.ID, "eve@example.org", "Eve", authz.RoleViewer)
	m := mcpClient{t: t, s: f.s, token: createGrantToken(eve, "eve", api.TokenGrant{WorkspaceID: f.ws.ID, Capabilities: []string{"read", "schema"}}).Secret}
	_, msg := m.callRaw("deskdb_create_table", map[string]any{"base": "CRM", "name": "Sneaky"})
	if msg == "" {
		t.Error("a viewer created a table")
	}
	_, msg = m.callRaw("deskdb_change_fields", map[string]any{"base": "CRM", "table": "Deals", "add_fields": []any{map[string]any{"name": "Sneaky", "type": "text"}}})
	if msg == "" {
		t.Error("a viewer added a field")
	}
	if n := len(listTables(f.ada, f.base.ID)); n != 3 {
		t.Errorf("%d tables", n)
	}
	for _, fld := range getTable(f.ada, f.deals.ID).Fields {
		if fld.Name == "Sneaky" {
			t.Error("the viewer's field exists")
		}
	}
}

func (f *mcpSchemaFixture) dealRows(m mcpClient) []string {
	f.s.t.Helper()
	res := m.call("deskdb_query_records", map[string]any{"base": "CRM", "table": "Companies", "limit": 200})
	var ids []string
	for _, r := range res["data"].([]any) {
		ids = append(ids, r.(map[string]any)["id"].(string))
	}
	return ids
}

func TestMCPDeleteRecordsAndUndo(t *testing.T) {
	f := newMCPSchemaFixture(t)
	ids := f.dealRows(f.del)
	if len(ids) != 2 {
		t.Fatalf("%d companies", len(ids))
	}

	// A dry run deletes nothing and says what would go.
	dry := data(f.del.call("deskdb_delete_records", map[string]any{"base": "CRM", "table": "Companies", "ids": ids[:1], "dry_run": true}))
	if dry["dryRun"] != true || dry["wouldChange"] != float64(1) || len(dry["problems"].([]any)) != 0 {
		t.Fatalf("dry run: %v", dry)
	}
	if n := len(f.dealRows(f.del)); n != 2 {
		t.Fatalf("a dry run deleted: %d left", n)
	}

	res := data(f.del.call("deskdb_delete_records", map[string]any{"base": "CRM", "table": "Companies", "ids": ids[:1]}))
	change, _ := res["changeId"].(string)
	if res["deleted"] != float64(1) || change == "" || len(res["trashIds"].([]any)) != 1 || !strings.Contains(res["undo"].(string), change) {
		t.Fatalf("answer: %v", res)
	}
	if n := len(f.dealRows(f.del)); n != 1 {
		t.Fatalf("%d companies after the delete", n)
	}
	// The record is in the trash, with the token's mark in the history.
	var src string
	if err := f.s.pool.QueryRow(context.Background(), `SELECT source FROM deskdb.record_history WHERE record_id = $1 AND change_id = $2`, ids[0], change).Scan(&src); err != nil || src != "mcp" {
		t.Errorf("history source %q (%v)", src, err)
	}

	// Undo brings it back.
	undone := data(f.del.call("deskdb_undo", map[string]any{"change_id": change}))
	if undone["undone"] != float64(1) {
		t.Errorf("undo answer: %v", undone)
	}
	if n := len(f.dealRows(f.del)); n != 2 {
		t.Errorf("%d companies after the undo, want 2", n)
	}

	// Ids that are not records, the same id twice, too many ids, no ids.
	for what, c := range map[string]struct {
		ids  []any
		want string
	}{
		"not an id": {[]any{"Acme"}, "'Acme' is not a record id"},
		"twice":     {[]any{ids[0], ids[0]}, "already in ids[0]"},
		"none":      {[]any{}, "'ids' is empty"},
		"unknown":   {[]any{uuid.NewString()}, "nothing was deleted"},
	} {
		_, msg := f.del.callRaw("deskdb_delete_records", map[string]any{"base": "CRM", "table": "Companies", "ids": c.ids})
		if !strings.Contains(msg, c.want) {
			t.Errorf("%s: %q", what, msg)
		}
	}
	many := make([]any, 101)
	for i := range many {
		many[i] = uuid.NewString()
	}
	if _, msg := f.del.callRaw("deskdb_delete_records", map[string]any{"base": "CRM", "table": "Companies", "ids": many}); !strings.Contains(msg, "at most 100") {
		t.Errorf("101 ids: %q", msg)
	}
	if n := len(f.dealRows(f.del)); n != 2 {
		t.Errorf("%d companies after refused calls", n)
	}
}

func TestMCPDeleteHonoursTheOwnersRole(t *testing.T) {
	f := newMCPSchemaFixture(t)
	ids := f.dealRows(f.del)
	eve := f.s.member(f.ws.ID, "eve@example.org", "Eve", authz.RoleViewer)
	m := mcpClient{t: t, s: f.s, token: createGrantToken(eve, "eve", api.TokenGrant{WorkspaceID: f.ws.ID, Capabilities: []string{"read", "delete"}}).Secret}
	if _, msg := m.callRaw("deskdb_delete_records", map[string]any{"base": "CRM", "table": "Companies", "ids": ids[:1]}); msg == "" {
		t.Error("a viewer deleted a record")
	}
	if n := len(f.dealRows(f.del)); n != 2 {
		t.Errorf("%d companies", n)
	}
}

// The delete group does not reach the schema: no tool of it removes a field
// or a table, and the trash restore of the API is not an MCP tool.
func TestMCPNoToolRemovesStructure(t *testing.T) {
	f := newMCPSchemaFixture(t)
	for _, name := range f.all.toolNames() {
		if strings.Contains(name, "drop") || strings.Contains(name, "remove") || strings.Contains(name, "delete_table") || strings.Contains(name, "delete_field") {
			t.Errorf("tool %s", name)
		}
	}
	_ = http.StatusOK
}
