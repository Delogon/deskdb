package integration

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mcp"
)

// M6-A07: the write tools of the MCP endpoint, through HTTP.

const readOnlyTokenText = "This token is read-only. Its owner can allow adding and changing records in DeskDB under API tokens."

type mcpWriteFixture struct {
	s         *server
	ada       *client
	ws        api.WorkspaceInfo
	base      api.Base
	deals     api.Table
	companies api.Table
	stage     api.Field
	amount    api.Field
	company   api.Field
	// rw and other are tokens with records; ro reads only.
	// rw may also delete, which undoing a create needs; narrow has records only.
	rw, other, narrow, ro mcpClient
}

func newMCPWriteFixture(t *testing.T) *mcpWriteFixture {
	t.Helper()
	s := startConfigured(t, func(cfg *kernel.Config) {
		cfg.DataDir = t.TempDir()
		cfg.Limits.RequestsPerMinute = 1_000_000
		cfg.Limits.UserRequestsPerMinute = 1_000_000
		cfg.Limits.TokenRequestsPerMinute = 1_000_000
	})
	ada, ws := s.admin()
	enableMCP(ada)
	f := &mcpWriteFixture{s: s, ada: ada, ws: ws}
	f.base = createBase(ada, ws.ID, "CRM")
	f.deals = createTable(ada, f.base.ID, "Deals")
	f.companies = createTable(ada, f.base.ID, "Companies")
	f.stage = addField(ada, f.deals.ID, "Stage", "singleSelect", map[string]any{
		"options": []map[string]string{{"name": "Open", "color": "#2457e6"}, {"name": "Won", "color": "#0a8a3a"}, {"name": "Lost", "color": "#c0392b"}},
	})
	addField(ada, f.deals.ID, "Tags", "multiSelect", map[string]any{
		"options": []map[string]string{{"name": "Hot", "color": "#c0392b"}, {"name": "Renewal", "color": "#2457e6"}},
	})
	f.amount = addField(ada, f.deals.ID, "Amount", "number", nil)
	f.company = addField(ada, f.deals.ID, "Company", "link", linkBody(f.companies.ID, "", ""))
	f.deals = getTable(ada, f.deals.ID)
	f.companies = getTable(ada, f.companies.ID)
	addRecords(ada, f.companies, "Acme", "Globex", "Twin", "Twin")

	records := []string{"read", "records", "delete"}
	grant := func(name string, caps []string) mcpClient {
		secret := createGrantToken(ada, name, api.TokenGrant{WorkspaceID: ws.ID, Capabilities: caps}).Secret
		return mcpClient{t: t, s: s, token: secret}
	}
	f.rw = grant("writer", records)
	f.other = grant("other writer", records)
	f.narrow = grant("narrow", []string{"read", "records"})
	f.ro = grant("reader", []string{"read"})
	return f
}

// tokenID is the id of the token that owns the secret.
func (f *mcpWriteFixture) tokenID(secret string) uuid.UUID {
	f.s.t.Helper()
	var id uuid.UUID
	for _, tok := range listTokens(f.ada) {
		if strings.HasSuffix(secret, tok.Hint) {
			id = tok.ID
		}
	}
	if id == uuid.Nil {
		f.s.t.Fatal("token not found")
	}
	return id
}

func listTokens(c *client) []api.APIToken {
	c.t.Helper()
	var out []api.APIToken
	c.ok(http.MethodGet, url("tokens"), nil, &out)
	return out
}

func (f *mcpWriteFixture) rows(m mcpClient) map[string]map[string]any {
	res := m.call("deskdb_query_records", map[string]any{"base": "CRM", "table": "Deals", "limit": 200})
	out := map[string]map[string]any{}
	for _, r := range res["data"].([]any) {
		row := r.(map[string]any)
		out[row["id"].(string)] = row["values"].(map[string]any)
	}
	return out
}

func data(res map[string]any) map[string]any { return res["data"].(map[string]any) }

func strs(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func TestMCPWriteToolsFollowTheCapability(t *testing.T) {
	f := newMCPWriteFixture(t)
	want := []string{"deskdb_create_records", "deskdb_undo", "deskdb_update_records"}
	got := f.rw.toolNames()
	for _, name := range want {
		if !slices.Contains(got, name) {
			t.Errorf("a token with records does not see %s: %v", name, got)
		}
	}
	for _, name := range f.ro.toolNames() {
		if slices.Contains(want, name) {
			t.Errorf("a read token sees %s", name)
		}
	}
	// A read token that calls them anyway hears how to get the capability.
	for tool, args := range map[string]map[string]any{
		"deskdb_create_records": {"table": "Deals", "records": []any{map[string]any{"Name": "x"}}},
		"deskdb_update_records": {"table": "Deals", "records": []any{}},
		"deskdb_undo":           {},
	} {
		_, msg := f.ro.callRaw(tool, args)
		if msg != readOnlyTokenText {
			t.Errorf("%s with a read token: %q", tool, msg)
		}
	}
	if n := len(f.rows(f.rw)); n != 0 {
		t.Errorf("%d deals exist after refused writes", n)
	}
}

func TestMCPCreateUpdateUndoRoundTrip(t *testing.T) {
	f := newMCPWriteFixture(t)
	ctx := context.Background()

	// A dry run leaves no trace.
	dry := data(f.rw.call("deskdb_create_records", map[string]any{
		"base": "CRM", "table": "Deals", "dry_run": true,
		"records": []any{
			map[string]any{"Name": "Big", "Stage": "open", "Amount": 100, "Company": "Acme", "Tags": []any{"Hot"}},
			map[string]any{"Name": "Small", "Stage": "Won", "Company": []any{"Globex"}},
		},
	}))
	if dry["dryRun"] != true || dry["wouldChange"] != float64(2) || len(dry["sample"].([]any)) != 2 || len(dry["problems"].([]any)) != 0 {
		t.Fatalf("dry run: %v", dry)
	}
	diff := dry["sample"].([]any)[0].(map[string]any)
	if diff["action"] != "create" || len(diff["fields"].([]any)) == 0 {
		t.Errorf("sample diff: %v", diff)
	}
	if n := len(f.rows(f.rw)); n != 0 {
		t.Fatalf("a dry run wrote %d records", n)
	}
	var changes int
	if err := f.s.pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.changes WHERE base_id = $1 AND token_id IS NOT NULL`, f.base.ID).Scan(&changes); err != nil || changes != 0 {
		t.Fatalf("a dry run left %d changes (%v)", changes, err)
	}

	// The real write.
	created := data(f.rw.call("deskdb_create_records", map[string]any{
		"base": "CRM", "table": "Deals",
		"records": []any{
			map[string]any{"Name": "Big", "Stage": "open", "Amount": 100, "Company": "Acme", "Tags": []any{"Hot"}},
			map[string]any{"Name": "Small", "Stage": "Won", "Company": []any{"Globex"}},
		},
	}))
	createChange := created["changeId"].(string)
	ids := strs(created["createdIds"])
	if created["count"] != float64(2) || len(ids) != 2 || createChange == "" || !strings.Contains(created["undo"].(string), createChange) {
		t.Fatalf("create answer: %v", created)
	}
	if !strings.Contains(created["undo"].(string), "deskdb_undo") {
		t.Errorf("undo line: %v", created["undo"])
	}

	// History says mcp and names the token, in record history and in the changes table.
	tokenID := f.tokenID(f.rw.token)
	var source string
	var historyToken *uuid.UUID
	var historyChange uuid.UUID
	if err := f.s.pool.QueryRow(ctx, `SELECT source, token_id, change_id FROM deskdb.record_history WHERE record_id = $1`, ids[0]).
		Scan(&source, &historyToken, &historyChange); err != nil {
		t.Fatal(err)
	}
	if source != "mcp" || historyToken == nil || *historyToken != tokenID || historyChange.String() != createChange {
		t.Errorf("record history: source %q token %v change %v", source, historyToken, historyChange)
	}
	var changeSource, kind string
	var changeToken *uuid.UUID
	var count int
	if err := f.s.pool.QueryRow(ctx, `SELECT source, kind, token_id, record_count FROM deskdb.changes WHERE id = $1`, createChange).
		Scan(&changeSource, &kind, &changeToken, &count); err != nil {
		t.Fatal(err)
	}
	if changeSource != "mcp" || kind != "create" || changeToken == nil || *changeToken != tokenID || count < 2 {
		t.Errorf("changes row: %s %s %v %d", changeSource, kind, changeToken, count)
	}

	// The values arrived: the option by name, the link by label.
	rows := f.rows(f.rw)
	big := rows[ids[0]]
	if big["Stage"] != optionIDs(f.stage)["Open"] || big["Amount"] != float64(100) {
		t.Errorf("Big: %v", big)
	}
	rec := mcpGetRecord(f.ada, f.deals.ID, uuid.MustParse(ids[0]))
	acme := linked(t, rec, f.company)
	if len(acme) != 1 || acme[0] != mcpRecordNamed(f.ada, f.companies, "Acme") {
		t.Errorf("Big links %v, want Acme", acme)
	}

	// Update, with a dry run first.
	patch := []any{map[string]any{"id": ids[0], "values": map[string]any{"Stage": "Lost", "Amount": 5}}}
	dryUpdate := data(f.rw.call("deskdb_update_records", map[string]any{"table": "Deals", "base": "CRM", "records": patch, "dry_run": true}))
	if dryUpdate["wouldChange"] != float64(1) {
		t.Fatalf("update dry run: %v", dryUpdate)
	}
	sample := dryUpdate["sample"].([]any)[0].(map[string]any)["fields"].([]any)
	var sawStage bool
	for _, fd := range sample {
		d := fd.(map[string]any)
		if d["field"] == "Stage" {
			sawStage = true
			if d["from"] != "Open" || d["to"] != "Lost" {
				t.Errorf("stage diff %v", d)
			}
		}
	}
	if !sawStage {
		t.Errorf("no Stage in the diff: %v", sample)
	}
	if f.rows(f.rw)[ids[0]]["Amount"] != float64(100) {
		t.Fatal("an update dry run wrote")
	}
	updated := data(f.rw.call("deskdb_update_records", map[string]any{"table": "Deals", "base": "CRM", "records": patch}))
	updateChange := updated["changeId"].(string)
	if updated["count"] != float64(1) || updateChange == "" || updateChange == createChange {
		t.Fatalf("update answer: %v", updated)
	}
	if got := f.rows(f.rw)[ids[0]]; got["Amount"] != float64(5) || got["Stage"] != optionIDs(f.stage)["Lost"] {
		t.Errorf("after update: %v", got)
	}

	// The list shows both, newest first, none undone.
	list := f.rw.call("deskdb_undo", nil)["data"].([]any)
	if len(list) != 2 || list[0].(map[string]any)["changeId"] != updateChange || list[1].(map[string]any)["changeId"] != createChange {
		t.Fatalf("recent changes: %v", list)
	}
	first := list[0].(map[string]any)
	if first["kind"] != "update" || first["table"] != "Deals" || first["records"] != float64(1) || first["undone"] != false || first["base"] != "CRM" {
		t.Errorf("change line: %v", first)
	}

	// Undo the update, then the create.
	undone := data(f.rw.call("deskdb_undo", map[string]any{"change_id": updateChange}))
	if undone["undone"] != float64(1) || undone["state"] != "done" || len(undone["conflicts"].([]any)) != 0 {
		t.Fatalf("undo: %v", undone)
	}
	if got := f.rows(f.rw)[ids[0]]; got["Amount"] != float64(100) || got["Stage"] != optionIDs(f.stage)["Open"] {
		t.Errorf("after undo: %v", got)
	}
	// A change nobody touched since can be undone as a whole, once.
	second := data(f.rw.call("deskdb_create_records", map[string]any{"table": "Deals", "base": "CRM", "records": []any{map[string]any{"Name": "Temp"}}}))
	tempChange := second["changeId"].(string)
	if n := len(f.rows(f.rw)); n != 3 {
		t.Fatalf("%d deals, want 3", n)
	}
	data(f.rw.call("deskdb_undo", map[string]any{"change_id": tempChange}))
	if n := len(f.rows(f.rw)); n != 2 {
		t.Errorf("%d deals after undoing the create, want 2", n)
	}
	_, msg := f.rw.callRaw("deskdb_undo", map[string]any{"change_id": tempChange})
	if !strings.Contains(msg, "already undone") {
		t.Errorf("second undo: %q", msg)
	}
	after := f.rw.call("deskdb_undo", nil)["data"].([]any)
	var marked int
	for _, c := range after {
		if c.(map[string]any)["undone"] == true {
			marked++
		}
	}
	// create, update, undo of the update, create, undo of that create: five;
	// the update and the second create are marked undone.
	if marked != 2 || len(after) != 5 {
		t.Errorf("list after undo: %d changes, %d undone", len(after), marked)
	}
}

func mcpRecordNamed(c *client, table api.Table, name string) uuid.UUID {
	c.t.Helper()
	main := primary(c, table)
	var page api.RecordsPage
	c.ok(http.MethodPost, url("tables", table.ID.String(), "records", "query"), api.RecordsQuery{Limit: 200}, &page)
	for _, r := range page.Records {
		if r.Values[main.ID.String()] == name {
			return r.ID
		}
	}
	c.t.Fatalf("no record %q", name)
	return uuid.Nil
}

func mcpGetRecord(c *client, tableID, id uuid.UUID) api.Record {
	c.t.Helper()
	var rec api.Record
	c.ok(http.MethodGet, url("tables", tableID.String(), "records", id.String()), nil, &rec)
	return rec
}

func TestMCPAnotherTokensChangeCannotBeUndone(t *testing.T) {
	f := newMCPWriteFixture(t)
	created := data(f.rw.call("deskdb_create_records", map[string]any{"table": "Deals", "base": "CRM", "records": []any{map[string]any{"Name": "Mine"}}}))
	change := created["changeId"].(string)

	_, msg := f.other.callRaw("deskdb_undo", map[string]any{"change_id": change})
	if !strings.Contains(msg, "only the changes made with it") {
		t.Errorf("another token: %q", msg)
	}
	if list := f.other.call("deskdb_undo", nil)["data"].([]any); len(list) != 0 {
		t.Errorf("another token lists %v", list)
	}
	if n := len(f.rows(f.rw)); n != 1 {
		t.Errorf("%d deals, want 1", n)
	}
}

func TestMCPWriteProblemsNameRecordFieldAndWhatIsAccepted(t *testing.T) {
	f := newMCPWriteFixture(t)
	create := func(records ...any) (map[string]any, string) {
		return f.rw.callRaw("deskdb_create_records", map[string]any{"table": "Deals", "base": "CRM", "records": records})
	}

	// A wrong option lists the options, with the record's position and the field.
	_, msg := create(map[string]any{"Name": "A"}, map[string]any{"Name": "B", "Stage": "Opne"})
	for _, want := range []string{"records[1]", "'Stage'", "'Opne' is not an option", "Options: Open, Won, Lost", "Nothing was changed"} {
		if !strings.Contains(msg, want) {
			t.Errorf("select problem lacks %q: %s", want, msg)
		}
	}
	// A bad field name lists what can be set.
	_, msg = create(map[string]any{"Name": "A", "Stauts": "Open"})
	if !strings.Contains(msg, "records[0]: unknown field 'Stauts'") || !strings.Contains(msg, "Name") || !strings.Contains(msg, "Amount") {
		t.Errorf("unknown field: %s", msg)
	}
	// A value of the wrong kind comes from the field type, with the field named.
	_, msg = create(map[string]any{"Name": "A", "Amount": "lots"})
	if !strings.Contains(msg, "records[0], field 'Amount'") {
		t.Errorf("number problem: %s", msg)
	}
	// A system field cannot be set.
	_, msg = create(map[string]any{"Name": "A", "Created": "2020-01-01"})
	if !strings.Contains(msg, "'Created'") || !strings.Contains(msg, "filled in automatically") {
		t.Errorf("system field: %s", msg)
	}
	// Links by label: unknown and ambiguous.
	_, msg = create(map[string]any{"Name": "A", "Company": "Nowhere"})
	if !strings.Contains(msg, "no record of 'Companies' is called 'Nowhere'") {
		t.Errorf("missing label: %s", msg)
	}
	_, msg = create(map[string]any{"Name": "A", "Company": "Twin"})
	if !strings.Contains(msg, "several records of 'Companies' are called 'Twin'") || !strings.Contains(msg, "Give the id") {
		t.Errorf("ambiguous label: %s", msg)
	}
	// A link by id is fine, even though the label is ambiguous.
	twin := mcpRecordNamed(f.ada, f.companies, "Twin")
	ok := data(f.rw.call("deskdb_create_records", map[string]any{"table": "Deals", "base": "CRM", "records": []any{map[string]any{"Name": "C", "Company": twin.String()}}}))
	if ok["count"] != float64(1) {
		t.Errorf("link by id: %v", ok)
	}
	// A dry run reports problems instead of failing.
	dry := data(f.rw.call("deskdb_create_records", map[string]any{"table": "Deals", "base": "CRM", "dry_run": true,
		"records": []any{map[string]any{"Name": "D", "Stage": "Nope"}}}))
	if probs := dry["problems"].([]any); len(probs) != 1 || !strings.Contains(probs[0].(string), "records[0], field 'Stage'") {
		t.Errorf("dry run problems: %v", dry)
	}

	// The service's own refusal of a record is named too: a required field.
	required := addField(f.ada, f.deals.ID, "Owner", "text", nil)
	updateField(f.ada, required.ID, map[string]any{"required": true}).wantStatus(http.StatusOK)
	_, msg = create(map[string]any{"Name": "E", "Owner": "Ann"}, map[string]any{"Name": "F"})
	if !strings.Contains(msg, "records[1]") || !strings.Contains(msg, "Owner") {
		t.Errorf("required field: %s", msg)
	}

	// An update names missing ids and bad ids.
	_, msg = f.rw.callRaw("deskdb_update_records", map[string]any{"table": "Deals", "base": "CRM",
		"records": []any{map[string]any{"id": "not-an-id", "values": map[string]any{"Amount": 1}}}})
	if !strings.Contains(msg, "records[0]: 'id' must be the record's id") {
		t.Errorf("bad id: %s", msg)
	}
	_, msg = f.rw.callRaw("deskdb_update_records", map[string]any{"table": "Deals", "base": "CRM",
		"records": []any{map[string]any{"id": uuid.NewString(), "values": map[string]any{"Amount": 1}}}})
	if !strings.Contains(msg, "None of the 1 record ids exists") {
		t.Errorf("missing record: %s", msg)
	}
}

func TestMCPWriteLimitOfOneHundredRecords(t *testing.T) {
	f := newMCPWriteFixture(t)
	mk := func(n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = map[string]any{"Name": "Deal"}
		}
		return out
	}
	_, msg := f.rw.callRaw("deskdb_create_records", map[string]any{"table": "Deals", "base": "CRM", "records": mk(101)})
	if !strings.Contains(msg, "at most 100 records") || !strings.Contains(msg, "has 101") || !strings.Contains(msg, "nothing was changed") {
		t.Errorf("101 records: %s", msg)
	}
	if n := len(f.rows(f.rw)); n != 0 {
		t.Errorf("%d records written by a refused call", n)
	}
	res := data(f.rw.call("deskdb_create_records", map[string]any{"table": "Deals", "base": "CRM", "records": mk(100)}))
	if res["count"] != float64(100) {
		t.Errorf("100 records: %v", res)
	}
	_, msg = f.rw.callRaw("deskdb_create_records", map[string]any{"table": "Deals", "base": "CRM", "records": []any{}})
	if !strings.Contains(msg, "Give at least one record") {
		t.Errorf("no records: %s", msg)
	}
}

func TestMCPUndoReportsConflictsAndPartial(t *testing.T) {
	f := newMCPWriteFixture(t)
	created := data(f.rw.call("deskdb_create_records", map[string]any{"table": "Deals", "base": "CRM",
		"records": []any{map[string]any{"Name": "One", "Amount": 1}, map[string]any{"Name": "Two", "Amount": 2}}}))
	ids := strs(created["createdIds"])
	updated := data(f.rw.call("deskdb_update_records", map[string]any{"table": "Deals", "base": "CRM",
		"records": []any{
			map[string]any{"id": ids[0], "values": map[string]any{"Amount": 10}},
			map[string]any{"id": ids[1], "values": map[string]any{"Amount": 20}},
		}}))
	change := updated["changeId"].(string)

	// Someone else changes the first record afterwards.
	f.ada.ok(http.MethodPatch, url("tables", f.deals.ID.String(), "records"), api.RecordsUpdate{Records: []api.RecordPatch{
		{ID: uuid.MustParse(ids[0]), Values: map[string]any{f.amount.ID.String(): 99}}}}, nil)

	res := f.rw.call("deskdb_undo", map[string]any{"change_id": change})
	d := data(res)
	conflicts := d["conflicts"].([]any)
	if d["undone"] != float64(0) || len(conflicts) != 1 || conflicts[0].(map[string]any)["record"] != ids[0] || !strings.Contains(res["hint"].(string), "partial") {
		t.Fatalf("without partial: %v", res)
	}
	if conflicts[0].(map[string]any)["field"] != "Amount" {
		t.Errorf("conflict names no field: %v", conflicts[0])
	}
	rows := f.rows(f.rw)
	if rows[ids[1]]["Amount"] != float64(20) {
		t.Errorf("a refused undo changed %v", rows[ids[1]])
	}

	d = data(f.rw.call("deskdb_undo", map[string]any{"change_id": change, "partial": true}))
	if d["undone"] != float64(1) || len(d["conflicts"].([]any)) != 1 {
		t.Fatalf("partial: %v", d)
	}
	rows = f.rows(f.rw)
	if rows[ids[0]]["Amount"] != float64(99) || rows[ids[1]]["Amount"] != float64(2) {
		t.Errorf("after partial undo: %v %v", rows[ids[0]], rows[ids[1]])
	}
}

type toggleGate struct{ on atomic.Bool }

func (g *toggleGate) ReadOnly() bool { return g.on.Load() }

func TestMCPWritesRefuseWhileTheInstanceIsReadOnly(t *testing.T) {
	f := newMCPWriteFixture(t)
	gate := &toggleGate{}
	f.s.app.MCP.Use(mcp.WriteGate(gate))
	records := []any{map[string]any{"Name": "Before"}}
	created := data(f.rw.call("deskdb_create_records", map[string]any{"table": "Deals", "base": "CRM", "records": records}))
	change := created["changeId"].(string)

	gate.on.Store(true)
	for tool, args := range map[string]map[string]any{
		"deskdb_create_records": {"table": "Deals", "base": "CRM", "records": records},
		"deskdb_update_records": {"table": "Deals", "base": "CRM", "records": []any{map[string]any{"id": strs(created["createdIds"])[0], "values": map[string]any{"Amount": 1}}}},
		"deskdb_undo":           {"change_id": change},
	} {
		_, msg := f.rw.callRaw(tool, args)
		if !strings.Contains(msg, "almost out of disk space") || !strings.Contains(msg, "Nothing was changed") {
			t.Errorf("%s while read-only: %q", tool, msg)
		}
	}
	if n := len(f.rows(f.rw)); n != 1 {
		t.Errorf("%d deals, want 1", n)
	}
	// Reading, a dry run and the list still work.
	f.rw.call("deskdb_create_records", map[string]any{"table": "Deals", "base": "CRM", "records": records, "dry_run": true})
	f.rw.call("deskdb_undo", nil)

	gate.on.Store(false)
	f.rw.call("deskdb_create_records", map[string]any{"table": "Deals", "base": "CRM", "records": records})
}

// Undoing a create deletes the records, which the grant must allow (A02): a
// token with records alone gets the reason per record, and nothing is undone.
func TestMCPUndoOfACreateNeedsTheDeleteCapability(t *testing.T) {
	f := newMCPWriteFixture(t)
	created := data(f.narrow.call("deskdb_create_records", map[string]any{"table": "Deals", "base": "CRM", "records": []any{map[string]any{"Name": "Keep"}}}))
	res := f.narrow.call("deskdb_undo", map[string]any{"change_id": created["changeId"]})
	conflicts := data(res)["conflicts"].([]any)
	if data(res)["undone"] != float64(0) || len(conflicts) != 1 || !strings.Contains(conflicts[0].(map[string]any)["reason"].(string), "does not allow deleting") {
		t.Errorf("undo without delete: %v", res)
	}
	if n := len(f.rows(f.narrow)); n != 1 {
		t.Errorf("%d deals, want 1", n)
	}
}

// A field a rule makes read-only for the token's owner refuses with its name;
// a hidden field is not named at all, as in the API.
func TestMCPWriteHonoursFieldRules(t *testing.T) {
	f := newMCPWriteFixture(t)
	eve := f.s.member(f.ws.ID, "eve@example.org", "Eve", authz.RoleEditor)
	m := mcpClient{t: t, s: f.s, token: createGrantToken(eve, "eve", api.TokenGrant{WorkspaceID: f.ws.ID, Capabilities: []string{"read", "records"}}).Secret}
	f.ada.ok(http.MethodPut, url("tables", f.deals.ID.String(), "permissions"), api.TableAccessRequest{
		Access: api.RoleTableAccess{Editor: "edit", Commenter: "edit", Viewer: "edit"},
		Fields: []api.FieldAccessRule{
			{FieldID: f.amount.ID, Access: api.RoleFieldAccess{Editor: "read_only", Commenter: "read_only", Viewer: "read_only"}},
			{FieldID: f.stage.ID, Access: api.RoleFieldAccess{Editor: "hide", Commenter: "hide", Viewer: "hide"}},
		},
	}, nil)

	_, msg := m.callRaw("deskdb_create_records", map[string]any{"table": "Deals", "base": "CRM", "records": []any{map[string]any{"Name": "A", "Amount": 5}}})
	if !strings.Contains(msg, "records[0], field 'Amount'") || !strings.Contains(msg, "read-only") {
		t.Errorf("read-only field: %s", msg)
	}
	_, msg = m.callRaw("deskdb_create_records", map[string]any{"table": "Deals", "base": "CRM", "records": []any{map[string]any{"Name": "A", "Stage": "Open"}}})
	if !strings.Contains(msg, "unknown field 'Stage'") {
		t.Errorf("hidden field: %s", msg)
	}
	if list := strings.SplitN(msg, "set in this table: ", 2); len(list) != 2 || strings.Contains(list[1], "Stage") || strings.Contains(list[1], "Amount") {
		t.Errorf("the list of fields names a hidden or read-only field: %s", msg)
	}
	ok := data(m.call("deskdb_create_records", map[string]any{"table": "Deals", "base": "CRM", "records": []any{map[string]any{"Name": "Fine"}}}))
	if ok["count"] != float64(1) {
		t.Errorf("a plain write: %v", ok)
	}
}
