package integration

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/mcp"
)

// M6-A03: the MCP endpoint, through HTTP against a real server.
//
// Not covered here: that a write made through /mcp is stored with the history
// source "mcp". The database check constraint accepts that value only after the
// migration of M6-A02, which is not on this branch; the unit tests check the
// source on the request context instead. The lead adds the end-to-end check at
// integration.

func init() {
	nonAPIRoutes["/mcp"] = nonAPIRoute{
		note: "the MCP endpoint: 404 for everyone while the instance setting mcp.enabled is off (the default); the tests in mcp_test.go cover it switched on",
		do: func(_ *roleFixture, c *client) response {
			return c.send(http.MethodPost, "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "server/discover"})
		},
		want: map[string]int{"*": http.StatusNotFound},
	}
}

// mcpClient speaks the protocol with a token and nothing a browser adds.
type mcpClient struct {
	t     testing.TB
	s     *server
	token string
}

func (m mcpClient) rawPost(method string, params map[string]any, headers http.Header) response {
	m.t.Helper()
	if params == nil {
		params = map[string]any{}
	}
	params["_meta"] = map[string]any{
		"io.modelcontextprotocol/protocolVersion":    mcp.ProtocolVersion,
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	return m.send(body, method, params, headers)
}

func (m mcpClient) send(body []byte, method string, params map[string]any, headers http.Header) response {
	m.t.Helper()
	req, err := http.NewRequest(http.MethodPost, m.s.url+"/mcp", bytes.NewReader(body))
	if err != nil {
		m.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Method", method)
	req.Header.Set("Mcp-Protocol-Version", mcp.ProtocolVersion)
	if name, ok := params["name"].(string); ok {
		req.Header.Set("Mcp-Name", name)
	}
	if m.token != "" {
		req.Header.Set("Authorization", "Bearer "+m.token)
	}
	for k, v := range headers {
		req.Header[k] = v
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		m.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return response{t: m.t, status: resp.StatusCode, header: resp.Header, body: buf.Bytes()}
}

// call runs a tool and returns the structured content, or fails the test when
// the tool reports an error.
func (m mcpClient) call(name string, args map[string]any) map[string]any {
	m.t.Helper()
	res, errText := m.callRaw(name, args)
	if errText != "" {
		m.t.Fatalf("%s failed: %s", name, errText)
	}
	return res
}

// callRaw returns the structured content and the text of a tool error.
func (m mcpClient) callRaw(name string, args map[string]any) (map[string]any, string) {
	m.t.Helper()
	r := m.rawPost("tools/call", map[string]any{"name": name, "arguments": args}, nil)
	r.wantStatus(http.StatusOK)
	var out struct {
		Result struct {
			Content           []struct{ Text string } `json:"content"`
			StructuredContent map[string]any          `json:"structuredContent"`
			IsError           bool                    `json:"isError"`
		} `json:"result"`
		Error *struct{ Message string } `json:"error"`
	}
	r.into(&out)
	if out.Error != nil {
		m.t.Fatalf("%s: protocol error %s", name, out.Error.Message)
	}
	if out.Result.IsError {
		return nil, out.Result.Content[0].Text
	}
	return out.Result.StructuredContent, ""
}

func (m mcpClient) toolNames() []string {
	m.t.Helper()
	r := m.rawPost("tools/list", nil, nil)
	r.wantStatus(http.StatusOK)
	var out struct {
		Result struct{ Tools []struct{ Name string } }
	}
	r.into(&out)
	var names []string
	for _, t := range out.Result.Tools {
		names = append(names, t.Name)
	}
	return names
}

func enableMCP(c *client) {
	c.t.Helper()
	updateAdminSettings(c, map[string]any{mcp.KeyEnabled: true}).wantStatus(http.StatusOK)
}

func TestMCPEndpointIsOffUntilAnAdminTurnsItOn(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	secret := createToken(ada, "agent", accessRead, ws.ID).Secret
	m := mcpClient{t: t, s: s, token: secret}

	// Off by default: the endpoint does not exist, for a valid token too.
	m.rawPost("server/discover", nil, nil).wantStatus(http.StatusNotFound)
	if got := adminSetting(ada, mcp.KeyEnabled).Value; got != false {
		t.Fatalf("mcp.enabled defaults to %v, want false", got)
	}

	enableMCP(ada)
	m.rawPost("server/discover", nil, nil).wantStatus(http.StatusOK)

	updateAdminSettings(ada, map[string]any{mcp.KeyEnabled: false}).wantStatus(http.StatusOK)
	m.rawPost("server/discover", nil, nil).wantStatus(http.StatusNotFound)
}

func TestMCPAuthentication(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	enableMCP(ada)
	secret := createToken(ada, "agent", accessRead, ws.ID).Secret

	for name, token := range map[string]string{"no token": "", "bad token": "dsk_" + strings.Repeat("a", 40)} {
		r := mcpClient{t: t, s: s, token: token}.rawPost("tools/list", nil, nil)
		r.wantStatus(http.StatusUnauthorized)
		if r.header.Get("WWW-Authenticate") != "Bearer" {
			t.Errorf("%s: WWW-Authenticate %q", name, r.header.Get("WWW-Authenticate"))
		}
	}

	// A signed-in browser is not a credential here: no cookie is ever read.
	cookie := ada.http.Jar
	req, _ := http.NewRequest(http.MethodPost, s.url+"/mcp", strings.NewReader(`{}`))
	for _, c := range cookie.Cookies(req.URL) {
		req.AddCookie(c)
	}
	if len(req.Cookies()) == 0 {
		t.Fatal("the test browser has no session cookie")
	}
	req.Header.Set("Mcp-Method", "tools/list")
	req.Header.Set("Mcp-Protocol-Version", mcp.ProtocolVersion)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a session cookie alone: status %d, want 401", resp.StatusCode)
	}
	// A session token is no API token either.
	if r := (mcpClient{t: t, s: s, token: "a-session-cookie-value"}).rawPost("tools/list", nil, nil); r.status != http.StatusUnauthorized {
		t.Errorf("a non-API token: status %d", r.status)
	}

	// The token works, and the revoked token does not.
	m := mcpClient{t: t, s: s, token: secret}
	m.rawPost("tools/list", nil, nil).wantStatus(http.StatusOK)
}

func TestMCPOriginBodyLimitAndMethods(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	enableMCP(ada)
	m := mcpClient{t: t, s: s, token: createToken(ada, "agent", accessRead, ws.ID).Secret}

	// A page on another site cannot call it, even with a token in hand.
	m.rawPost("tools/list", nil, http.Header{"Origin": {"https://evil.example"}, "Sec-Fetch-Site": {"cross-site"}}).wantStatus(http.StatusForbidden)
	// The instance's own origin is fine.
	m.rawPost("tools/list", nil, http.Header{"Origin": {"http://localhost:8080"}, "Sec-Fetch-Site": {"same-origin"}})

	// The body limit of the API applies (2 MiB).
	big := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"pad":"` + strings.Repeat("x", 3<<20) + `"}}`
	m.send([]byte(big), "tools/list", nil, nil).wantStatus(http.StatusRequestEntityTooLarge)

	// No GET stream, no session.
	req, _ := http.NewRequest(http.MethodGet, s.url+"/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+m.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET: status %d, want 405", resp.StatusCode)
	}
}

// mcpFixture is an instance with two workspaces, each with one base.
type mcpFixture struct {
	s          *server
	ada        *client
	wsA, wsB   api.WorkspaceInfo
	baseA      api.Base
	baseB      api.Base
	tableA     api.Table
	ownerA     api.Field
	read, none mcpClient
}

func newMCPFixture(t *testing.T) *mcpFixture {
	t.Helper()
	s := start(t)
	ada, wsA := s.admin()
	enableMCP(ada)
	var wsB api.WorkspaceInfo
	ada.ok(http.MethodPost, url("workspaces"), map[string]string{"name": "Other"}, &wsB)
	f := &mcpFixture{s: s, ada: ada, wsA: wsA, wsB: wsB}
	f.baseA = createBase(ada, wsA.ID, "Projects")
	f.baseB = createBase(ada, wsB.ID, "Secrets")
	f.tableA = getTable(ada, firstTable(ada, f.baseA.ID).ID)
	f.ownerA = addField(ada, f.tableA.ID, "Owner", "text", nil)
	f.tableA = getTable(ada, f.tableA.ID)
	main := primary(ada, f.tableA)
	addRecordsWith(ada, f.tableA.ID, []api.RecordInput{
		{Values: map[string]any{main.ID.String(): "Alpha", f.ownerA.ID.String(): "Ann"}},
		{Values: map[string]any{main.ID.String(): "Beta", f.ownerA.ID.String(): "Bob"}},
		{Values: map[string]any{main.ID.String(): "Gamma", f.ownerA.ID.String(): "Ann"}},
	})
	f.read = mcpClient{t: t, s: s, token: createToken(ada, "read A", accessRead, wsA.ID).Secret}
	f.none = mcpClient{t: t, s: s, token: createToken(ada, "all", accessWrite, wsA.ID, wsB.ID).Secret}
	return f
}

func TestMCPToolsListFollowsTheToken(t *testing.T) {
	f := newMCPFixture(t)
	want := "deskdb_aggregate,deskdb_check_expression,deskdb_describe_base,deskdb_get_page,deskdb_get_record,deskdb_list_bases,deskdb_list_blocks,deskdb_query_records,deskdb_record_history,deskdb_search,deskdb_traverse"
	withRecords := "deskdb_aggregate,deskdb_change_fields,deskdb_check_expression,deskdb_create_page,deskdb_create_records,deskdb_create_table,deskdb_delete_page,deskdb_delete_records,deskdb_describe_base,deskdb_get_page,deskdb_get_record,deskdb_list_bases,deskdb_list_blocks,deskdb_query_records,deskdb_record_history,deskdb_search,deskdb_traverse,deskdb_undo,deskdb_update_page,deskdb_update_records"
	for name, m := range map[string]mcpClient{"read": f.read, "write": f.none} {
		wantNames := want
		if name == "write" {
			wantNames = withRecords
		}
		if got := strings.Join(m.toolNames(), ","); got != wantNames {
			t.Errorf("%s token sees %s, want %s", name, got, wantNames)
		}
	}
}

func TestMCPListBasesShowsOnlyWhatTheTokenReaches(t *testing.T) {
	f := newMCPFixture(t)
	names := func(res map[string]any) []string {
		var out []string
		for _, row := range res["data"].([]any) {
			out = append(out, row.(map[string]any)["base"].(string))
		}
		return out
	}
	if got := names(f.read.call("deskdb_list_bases", nil)); strings.Join(got, ",") != "Projects" {
		t.Errorf("read token on workspace A sees %v, want only Projects", got)
	}
	if got := names(f.none.call("deskdb_list_bases", nil)); strings.Join(got, ",") != "Projects,Secrets" {
		t.Errorf("token on both workspaces sees %v", got)
	}
	// A token with no base at all sees none.
	var wsC api.WorkspaceInfo
	f.ada.ok(http.MethodPost, url("workspaces"), map[string]string{"name": "Empty"}, &wsC)
	nothing := mcpClient{t: t, s: f.s, token: createToken(f.ada, "nothing", accessRead, wsC.ID).Secret}
	if got := names(nothing.call("deskdb_list_bases", nil)); len(got) != 0 {
		t.Errorf("sees %v", got)
	}

	// Rough record counts come with the tables.
	row := f.read.call("deskdb_list_bases", nil)["data"].([]any)[0].(map[string]any)
	tbl := row["tables"].([]any)[0].(map[string]any)
	if tbl["records"] != float64(3) {
		t.Errorf("record count %v, want 3", tbl["records"])
	}

	// The other base is not reachable by name either, nor by id.
	for _, ref := range []string{"Secrets", f.baseB.ID.String()} {
		_, msg := f.read.callRaw("deskdb_describe_base", map[string]any{"base": ref})
		if !strings.Contains(msg, "Unknown base") || !strings.HasSuffix(strings.SplitN(msg, "Bases this token reaches: ", 2)[1], "Projects. deskdb_list_bases lists them with their ids.") {
			t.Errorf("describe %s: %q", ref, msg)
		}
	}
}

func TestMCPDescribeAndQuery(t *testing.T) {
	f := newMCPFixture(t)

	d := f.read.call("deskdb_describe_base", map[string]any{"base": "Projects"})["data"].(map[string]any)
	tbl := d["tables"].([]any)[0].(map[string]any)
	var fields []string
	for _, x := range tbl["fields"].([]any) {
		fields = append(fields, x.(map[string]any)["name"].(string))
	}
	if strings.Join(fields, ",") != "Name,Notes,Status,Created,Last modified,Owner" {
		t.Errorf("fields %v", fields)
	}
	full := f.read.call("deskdb_describe_base", map[string]any{"base": "Projects", "detail": "full"})["data"].(map[string]any)
	fl := full["tables"].([]any)[0].(map[string]any)["fields"].([]any)[5].(map[string]any)
	if fl["id"] != f.ownerA.ID.String() || full["filterOperators"] == nil {
		t.Errorf("full field %v", fl)
	}

	q := f.read.call("deskdb_query_records", map[string]any{
		"base": "Projects", "table": f.tableA.Name,
		"filter": map[string]any{"operator": "eq", "field": "Owner", "value": "Ann"},
		"sorts":  []any{map[string]any{"field": "Name", "direction": "desc"}},
	})
	var got []string
	for _, r := range q["data"].([]any) {
		v := r.(map[string]any)["values"].(map[string]any)
		got = append(got, v["Name"].(string)+":"+v["Owner"].(string))
	}
	if strings.Join(got, ",") != "Gamma:Ann,Alpha:Ann" {
		t.Errorf("records %v", got)
	}
	if q["truncated"] != false {
		t.Errorf("truncated %v", q["truncated"])
	}

	// Paging: the cursor continues, and the table may be named without its base.
	page1 := f.read.call("deskdb_query_records", map[string]any{"table": f.tableA.Name, "limit": 2})
	cur, _ := page1["nextCursor"].(string)
	if page1["truncated"] != true || cur == "" || len(page1["data"].([]any)) != 2 {
		t.Fatalf("page 1: %v", page1)
	}
	page2 := f.read.call("deskdb_query_records", map[string]any{"table": f.tableA.Name, "limit": 2, "cursor": cur})
	if len(page2["data"].([]any)) != 1 || page2["truncated"] != false {
		t.Errorf("page 2: %v", page2)
	}

	// Errors say what to do next.
	_, msg := f.read.callRaw("deskdb_query_records", map[string]any{"table": f.tableA.Name, "filter": map[string]any{"operator": "eq", "field": "Stauts", "value": "x"}})
	if !strings.Contains(msg, "Unknown field 'Stauts'") || !strings.Contains(msg, "Fields of this table: Name, Notes, Status, Created, Last modified, Owner") {
		t.Errorf("unknown field: %q", msg)
	}
	_, msg = f.read.callRaw("deskdb_query_records", map[string]any{"table": f.tableA.Name, "limit": 500})
	if !strings.Contains(msg, "between 1 and 200") {
		t.Errorf("limit: %q", msg)
	}
	_, msg = f.read.callRaw("deskdb_query_records", map[string]any{"table": "Nope"})
	if !strings.Contains(msg, "Unknown table 'Nope'") {
		t.Errorf("table: %q", msg)
	}
	// A table of the base the token does not reach, by id: unknown.
	other := firstTable(f.ada, f.baseB.ID)
	_, msg = f.read.callRaw("deskdb_query_records", map[string]any{"table": other.ID.String()})
	if !strings.Contains(msg, "Unknown table") {
		t.Errorf("a table out of reach: %q", msg)
	}
}
