package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/toolschema"
)

// ------------------------------------------------------------- fixtures

type fakeAuth struct{ tokens map[string]*authz.Grant }

func (f fakeAuth) AuthenticateBearer(ctx context.Context, token string, channel auth.Channel) (context.Context, auth.Actor, error) {
	g, ok := f.tokens[token]
	if !ok {
		return nil, auth.Actor{}, kernel.Unauthorized()
	}
	if channel != auth.ChannelMCP {
		return nil, auth.Actor{}, errors.New("the server did not say the request came through /mcp")
	}
	actor := auth.Actor{UserID: uuid.New(), TokenID: uuid.New()}
	return auth.ContextFor(auth.WithChannel(ctx, channel), actor, g, channel), actor, nil
}

type fakeSwitch struct{ on bool }

func (f *fakeSwitch) Bool(context.Context, string) (bool, error) { return f.on, nil }

var (
	wsA = uuid.New()
	wsB = uuid.New()
)

const (
	readToken  = "dsk_read"
	writeToken = "dsk_write"
	emptyToken = "dsk_empty"
)

// observed is what the fake tools saw of their context.
type observed struct {
	source history.Source
	actor  auth.Actor
	grant  *authz.Grant
	chan_  auth.Channel
}

type echoInput struct {
	Text string `json:"text" desc:"What to echo."`
}

func fakeTools(seen *observed) []Tool {
	return []Tool{
		NewTool(Spec{Name: "fake_write", Title: "Fake write", Description: "Pretends to change records.", Group: GroupRecords},
			func(ctx context.Context, env *Env, in echoInput) (Result, error) {
				return Text("written " + in.Text), nil
			}),
		NewTool(Spec{Name: "fake_echo", Title: "Fake echo", Description: "Echoes.", Group: GroupRead, Hints: Hints{ReadOnly: true}},
			func(ctx context.Context, env *Env, in echoInput) (Result, error) {
				seen.source = history.SourceFrom(ctx)
				seen.actor, _ = auth.ActorFrom(ctx)
				seen.grant = authz.GrantFrom(ctx)
				seen.chan_ = auth.ChannelFrom(ctx)
				return Rows([]string{in.Text}).Next("c2"), nil
			}),
		NewTool(Spec{Name: "fake_fail", Title: "Fake fail", Description: "Fails.", Group: GroupRead},
			func(ctx context.Context, env *Env, in echoInput) (Result, error) {
				switch in.Text {
				case "user":
					return Result{}, UserError("Unknown field 'Stauts'. Fields of this table: Status, Owner, Due")
				case "kernel":
					return Result{}, kernel.NotFound("table")
				case "panic":
					panic("boom")
				}
				return Result{}, errors.New("database exploded")
			}),
		NewTool(Spec{Name: "fake_hidden", Title: "Hidden", Description: "Off.", Group: GroupRead,
			Available: func(context.Context, *Env) bool { return false }},
			func(ctx context.Context, env *Env, in echoInput) (Result, error) { return Text("x"), nil }),
	}
}

type rig struct {
	t    *testing.T
	srv  *Server
	sw   *fakeSwitch
	seen *observed
}

// grantOf builds an all-bases grant with the given capabilities per workspace.
func grantOf(m map[uuid.UUID][]authz.Capability) *authz.Grant {
	g := &authz.Grant{Entries: map[uuid.UUID]*authz.Entry{}}
	for ws, caps := range m {
		e := &authz.Entry{WorkspaceID: ws, Capabilities: map[authz.Capability]bool{}}
		for _, c := range caps {
			e.Capabilities[c] = true
		}
		g.Entries[ws] = e
	}
	return g
}

func newRig(t *testing.T) *rig {
	t.Helper()
	seen := &observed{}
	sw := &fakeSwitch{on: true}
	srv := New(Options{
		Auth: fakeAuth{tokens: map[string]*authz.Grant{
			readToken:  grantOf(map[uuid.UUID][]authz.Capability{wsA: {authz.CapRead}}),
			writeToken: grantOf(map[uuid.UUID][]authz.Capability{wsA: {authz.CapRead}, wsB: {authz.CapRead, authz.CapRecords, authz.CapSchema, authz.CapDelete}}),
			emptyToken: {Entries: map[uuid.UUID]*authz.Entry{}},
		}},
		Settings: sw, Tools: fakeTools(seen), Version: "test",
	})
	return &rig{t: t, srv: srv, sw: sw, seen: seen}
}

type reply struct {
	status int
	header http.Header
	body   []byte
}

func (r reply) rpc(t *testing.T) (result map[string]any, rpcErr map[string]any) {
	t.Helper()
	var m struct {
		Result map[string]any `json:"result"`
		Error  map[string]any `json:"error"`
	}
	if err := json.Unmarshal(r.body, &m); err != nil {
		t.Fatalf("not JSON: %s", r.body)
	}
	return m.Result, m.Error
}

func meta() map[string]any {
	return map[string]any{
		metaProtocolVersion:                          ProtocolVersion,
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "test", "version": "1"},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}
}

func rpcBody(method string, params map[string]any) string {
	if params == nil {
		params = map[string]any{}
	}
	if _, ok := params["_meta"]; !ok {
		params["_meta"] = meta()
	}
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	return string(b)
}

// post sends a well-formed request with the standard headers and the token.
func (r *rig) post(token, method string, params map[string]any) reply {
	h := http.Header{
		"Content-Type":         {"application/json"},
		"Accept":               {"application/json, text/event-stream"},
		"Mcp-Method":           {method},
		"Mcp-Protocol-Version": {ProtocolVersion},
	}
	if method == "tools/call" {
		h.Set("Mcp-Name", params["name"].(string))
	}
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	}
	return r.raw(http.MethodPost, h, rpcBody(method, params))
}

func (r *rig) raw(method string, h http.Header, body string) reply {
	r.t.Helper()
	req := httptest.NewRequest(method, Path, strings.NewReader(body))
	req.Header = h
	rec := httptest.NewRecorder()
	r.srv.ServeHTTP(rec, req)
	res := rec.Result()
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return reply{status: res.StatusCode, header: res.Header, body: b}
}

func toolNames(t *testing.T, r reply) []string {
	t.Helper()
	res, e := r.rpc(t)
	if e != nil {
		t.Fatalf("tools/list failed: %s", r.body)
	}
	var names []string
	for _, x := range res["tools"].([]any) {
		names = append(names, x.(map[string]any)["name"].(string))
	}
	return names
}

// ------------------------------------------------------------- tests

func TestOffMeansNotFound(t *testing.T) {
	r := newRig(t)
	r.sw.on = false
	for _, token := range []string{"", readToken, "dsk_nonsense"} {
		got := r.post(token, "server/discover", nil)
		if got.status != http.StatusNotFound {
			t.Errorf("token %q: status %d, want 404 while the endpoint is off", token, got.status)
		}
	}
	// Nothing was built: the registry is not touched while off.
	if r.srv.byName != nil {
		t.Error("the tool registry was built while the endpoint is off")
	}
	// A GET is 404 too, not 405: the endpoint does not exist.
	if got := r.raw(http.MethodGet, http.Header{}, ""); got.status != http.StatusNotFound {
		t.Errorf("GET while off: %d", got.status)
	}
}

func TestAuthenticationFailures(t *testing.T) {
	r := newRig(t)
	cases := map[string]http.Header{
		"no credential":    {},
		"bad token":        {"Authorization": {"Bearer dsk_unknown"}},
		"not an API token": {"Authorization": {"Bearer session-token"}},
		"basic scheme":     {"Authorization": {"Basic " + base64.StdEncoding.EncodeToString([]byte("a:b"))}},
		// A cookie is never read on this path, however valid.
		"cookie only": {"Cookie": {"deskdb_session=abc"}},
	}
	for name, h := range cases {
		h.Set("Mcp-Method", "server/discover")
		h.Set("Mcp-Protocol-Version", ProtocolVersion)
		got := r.raw(http.MethodPost, h, rpcBody("server/discover", nil))
		if got.status != http.StatusUnauthorized {
			t.Errorf("%s: status %d, want 401", name, got.status)
		}
		if got.header.Get("WWW-Authenticate") != "Bearer" {
			t.Errorf("%s: WWW-Authenticate %q, want Bearer", name, got.header.Get("WWW-Authenticate"))
		}
		if !strings.HasPrefix(got.header.Get("Content-Type"), "application/problem+json") {
			t.Errorf("%s: content type %q", name, got.header.Get("Content-Type"))
		}
	}
}

func TestDiscover(t *testing.T) {
	r := newRig(t)
	got := r.post(readToken, "server/discover", nil)
	if got.status != 200 {
		t.Fatalf("status %d: %s", got.status, got.body)
	}
	res, _ := got.rpc(t)
	if res["resultType"] != "complete" {
		t.Errorf("resultType %v", res["resultType"])
	}
	if v := res["supportedVersions"].([]any); len(v) != 1 || v[0] != ProtocolVersion {
		t.Errorf("supportedVersions %v", v)
	}
	if _, ok := res["capabilities"].(map[string]any)["tools"]; !ok {
		t.Errorf("capabilities %v", res["capabilities"])
	}
	if _, ok := res["ttlMs"]; !ok {
		t.Error("ttlMs is required on a discover result")
	}
	if res["cacheScope"] == nil {
		t.Error("cacheScope is required on a discover result")
	}
	info := res["_meta"].(map[string]any)[metaServerInfo].(map[string]any)
	if info["name"] != ServerName || info["version"] != "test" {
		t.Errorf("serverInfo %v", info)
	}
}

func TestToolsListIsDeterministicAndFollowsTheGrant(t *testing.T) {
	r := newRig(t)
	read := toolNames(t, r.post(readToken, "tools/list", nil))
	// A read token is not shown the write tool; the unavailable tool is gone for everyone.
	if want := []string{"fake_echo", "fake_fail"}; strings.Join(read, ",") != strings.Join(want, ",") {
		t.Errorf("read token sees %v, want %v", read, want)
	}
	write := toolNames(t, r.post(writeToken, "tools/list", nil))
	if want := []string{"fake_echo", "fake_fail", "fake_write"}; strings.Join(write, ",") != strings.Join(want, ",") {
		t.Errorf("write token sees %v, want %v", write, want)
	}
	// A token with no workspace has no capability at all.
	if got := toolNames(t, r.post(emptyToken, "tools/list", nil)); len(got) != 0 {
		t.Errorf("a token without scopes sees %v", got)
	}
	// Same answer every time.
	a, b := r.post(writeToken, "tools/list", nil), r.post(writeToken, "tools/list", nil)
	if !bytes.Equal(a.body, b.body) {
		t.Error("tools/list differs between two identical requests")
	}
	// Each tool has what a client needs.
	res, _ := a.rpc(t)
	for _, x := range res["tools"].([]any) {
		tool := x.(map[string]any)
		for _, k := range []string{"name", "title", "description", "inputSchema", "annotations"} {
			if tool[k] == nil || tool[k] == "" {
				t.Errorf("%v has no %s", tool["name"], k)
			}
		}
		if tool["inputSchema"].(map[string]any)["type"] != "object" {
			t.Errorf("%v: inputSchema is not an object schema", tool["name"])
		}
	}
	if res["cacheScope"] != "private" {
		t.Errorf("a list that differs per token must be private, got %v", res["cacheScope"])
	}
}

func TestCallingAToolTheTokenCannotSeeIsAnUnknownTool(t *testing.T) {
	r := newRig(t)
	for _, name := range []string{"fake_write", "fake_hidden", "no_such_tool"} {
		got := r.post(readToken, "tools/call", map[string]any{"name": name, "arguments": map[string]any{"text": "x"}})
		_, e := got.rpc(t)
		if e == nil || e["code"].(float64) != codeInvalidParams || !strings.Contains(e["message"].(string), "Unknown tool") {
			t.Errorf("%s: %s", name, got.body)
		}
	}
	// The write token may call the write tool.
	got := r.post(writeToken, "tools/call", map[string]any{"name": "fake_write", "arguments": map[string]any{"text": "x"}})
	res, e := got.rpc(t)
	if e != nil || res["isError"] == true {
		t.Fatalf("write token: %s", got.body)
	}
}

func TestCallResultShapeAndContext(t *testing.T) {
	r := newRig(t)
	got := r.post(readToken, "tools/call", map[string]any{"name": "fake_echo", "arguments": map[string]any{"text": "hi"}})
	res, e := got.rpc(t)
	if e != nil {
		t.Fatal(got.body)
	}
	if res["resultType"] != "complete" {
		t.Errorf("resultType %v", res["resultType"])
	}
	sc := res["structuredContent"].(map[string]any)
	if sc["nextCursor"] != "c2" || sc["truncated"] != true {
		t.Errorf("structuredContent %v", sc)
	}
	if d := sc["data"].([]any); len(d) != 1 || d[0] != "hi" {
		t.Errorf("data %v", sc["data"])
	}
	content := res["content"].([]any)[0].(map[string]any)
	var textCopy map[string]any
	text := strings.TrimPrefix(content["text"].(string), UntrustedNotice+"\n")
	if err := json.Unmarshal([]byte(text), &textCopy); err != nil || textCopy["nextCursor"] != "c2" {
		t.Errorf("the text copy is not the structured content: %v", content["text"])
	}

	// What the tool saw: the request is marked mcp for record history, the
	// token's owner and its grant are in the context, the channel is mcp.
	if r.seen.source != history.SourceMCP {
		t.Errorf("history source %q, want mcp", r.seen.source)
	}
	if r.seen.actor.TokenID == uuid.Nil || r.seen.grant == nil || !r.seen.grant.Entries[wsA].Has(authz.CapRead) {
		t.Errorf("actor or grant missing: %+v", r.seen)
	}
	if r.seen.chan_ != auth.ChannelMCP {
		t.Errorf("channel %q", r.seen.chan_)
	}
}

func TestAuditContextSaysViaMCP(t *testing.T) {
	// The audit package reads the marks on the context when it writes an entry;
	// the chain must set the via mark. Checked through a middleware that runs
	// after the shipped ones.
	r := newRig(t)
	var token, via string
	r.srv.Use(func(next Handler) Handler {
		return func(ctx context.Context, c *Call) (Result, error) {
			token, via = audit.TokenAndVia(ctx)
			return next(ctx, c)
		}
	})
	r.post(readToken, "tools/call", map[string]any{"name": "fake_echo", "arguments": map[string]any{"text": "hi"}})
	if via != "mcp" || token == "" {
		t.Errorf("audit context: token %q via %q, want a token id and via mcp", token, via)
	}
}

func TestMiddlewareRunsAroundTheCall(t *testing.T) {
	r := newRig(t)
	var order []string
	for _, n := range []string{"a", "b"} {
		r.srv.Use(func(next Handler) Handler {
			return func(ctx context.Context, c *Call) (Result, error) {
				order = append(order, n+">")
				res, err := next(ctx, c)
				order = append(order, "<"+n)
				return res, err
			}
		})
	}
	r.post(readToken, "tools/call", map[string]any{"name": "fake_echo", "arguments": map[string]any{"text": "hi"}})
	if got := strings.Join(order, ""); got != "a>b><b<a" {
		t.Errorf("order %q", got)
	}
}

func TestToolErrors(t *testing.T) {
	r := newRig(t)
	call := func(text string) (map[string]any, map[string]any) {
		return r.post(readToken, "tools/call", map[string]any{"name": "fake_fail", "arguments": map[string]any{"text": text}}).rpc(t)
	}
	// A message for the agent: a tool error that says what to do.
	res, e := call("user")
	if e != nil || res["isError"] != true || !strings.Contains(res["content"].([]any)[0].(map[string]any)["text"].(string), "Fields of this table: Status, Owner, Due") {
		t.Errorf("user error: %v %v", res, e)
	}
	res, e = call("kernel")
	if e != nil || res["isError"] != true {
		t.Errorf("kernel error: %v %v", res, e)
	}
	// What the agent cannot act on is a protocol error that leaks nothing.
	for _, text := range []string{"other", "panic"} {
		res, e = call(text)
		if e == nil || e["code"].(float64) != codeInternal || strings.Contains(e["message"].(string), "exploded") || strings.Contains(e["message"].(string), "boom") {
			t.Errorf("%s: %v %v", text, res, e)
		}
	}
	// Bad arguments are a tool error, with the names the tool knows.
	got := r.post(readToken, "tools/call", map[string]any{"name": "fake_echo", "arguments": map[string]any{"txt": "x"}})
	res, e = got.rpc(t)
	msg, _ := res["content"].([]any)[0].(map[string]any)["text"].(string)
	if e != nil || res["isError"] != true || !strings.Contains(msg, "text") {
		t.Errorf("unknown argument: %s", got.body)
	}
}

func TestMalformedRequests(t *testing.T) {
	r := newRig(t)
	std := func() http.Header {
		return http.Header{
			"Authorization":        {"Bearer " + readToken},
			"Mcp-Method":           {"tools/list"},
			"Mcp-Protocol-Version": {ProtocolVersion},
		}
	}
	type tc struct {
		name   string
		header func(http.Header)
		body   string
		status int
		code   float64
	}
	listBody := rpcBody("tools/list", nil)
	callBody := rpcBody("tools/call", map[string]any{"name": "fake_echo", "arguments": map[string]any{"text": "x"}})
	noMeta := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
	wrongMeta := strings.Replace(listBody, ProtocolVersion, "2025-11-25", 1)
	cases := []tc{
		{name: "not JSON", body: "{", status: 400, code: codeParse},
		{name: "empty body", body: "", status: 400, code: codeParse},
		{name: "a batch", body: "[" + listBody + "]", status: 400, code: codeInvalidRequest},
		{name: "no jsonrpc member", body: `{"id":1,"method":"tools/list"}`, status: 400, code: codeInvalidRequest},
		{name: "no method", body: `{"jsonrpc":"2.0","id":1}`, status: 400, code: codeInvalidRequest},
		{name: "params not an object", body: `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":[1]}`, status: 200, code: codeInvalidParams},
		{name: "no protocol version header", header: func(h http.Header) { h.Del("Mcp-Protocol-Version") }, body: listBody, status: 400, code: codeHeaderMismatch},
		{name: "unsupported version", header: func(h http.Header) { h.Set("Mcp-Protocol-Version", "1900-01-01") }, body: listBody, status: 400, code: codeUnsupportedVersion},
		{name: "no _meta version", body: noMeta, status: 400, code: codeInvalidParams},
		{name: "meta differs from header", body: wrongMeta, status: 400, code: codeHeaderMismatch},
		{name: "no Mcp-Method", header: func(h http.Header) { h.Del("Mcp-Method") }, body: listBody, status: 400, code: codeHeaderMismatch},
		{name: "Mcp-Method differs", header: func(h http.Header) { h.Set("Mcp-Method", "tools/call") }, body: listBody, status: 400, code: codeHeaderMismatch},
		{name: "no Mcp-Name", header: func(h http.Header) { h.Set("Mcp-Method", "tools/call") }, body: callBody, status: 400, code: codeHeaderMismatch},
		{name: "Mcp-Name differs", header: func(h http.Header) { h.Set("Mcp-Method", "tools/call"); h.Set("Mcp-Name", "fake_fail") }, body: callBody, status: 400, code: codeHeaderMismatch},
		{name: "unknown method", header: func(h http.Header) { h.Set("Mcp-Method", "resources/list") }, body: rpcBody("resources/list", nil), status: 404, code: codeMethodNotFound},
		{name: "removed method initialize", header: func(h http.Header) { h.Set("Mcp-Method", "initialize") }, body: rpcBody("initialize", nil), status: 404, code: codeMethodNotFound},
	}
	for _, c := range cases {
		h := std()
		if c.header != nil {
			c.header(h)
		}
		got := r.raw(http.MethodPost, h, c.body)
		if got.status != c.status {
			t.Errorf("%s: status %d, want %d: %s", c.name, got.status, c.status, got.body)
			continue
		}
		_, e := got.rpc(t)
		if e == nil || e["code"].(float64) != c.code {
			t.Errorf("%s: error %v, want code %v", c.name, e, c.code)
		}
	}

	// The unsupported-version error names the versions that work.
	h := std()
	h.Set("Mcp-Protocol-Version", "1900-01-01")
	_, e := r.raw(http.MethodPost, h, listBody).rpc(t)
	data := e["data"].(map[string]any)
	if data["requested"] != "1900-01-01" || data["supported"].([]any)[0] != ProtocolVersion {
		t.Errorf("error data %v", data)
	}

	// A notification is accepted without a body.
	h = std()
	got := r.raw(http.MethodPost, h, `{"jsonrpc":"2.0","method":"notifications/whatever"}`)
	if got.status != http.StatusAccepted || len(got.body) != 0 {
		t.Errorf("notification: %d %q", got.status, got.body)
	}

	// There is no GET stream and no session to end.
	for _, m := range []string{http.MethodGet, http.MethodDelete, http.MethodPut} {
		got := r.raw(m, std(), "")
		if got.status != http.StatusMethodNotAllowed || got.header.Get("Allow") != "POST" {
			t.Errorf("%s: %d allow %q", m, got.status, got.header.Get("Allow"))
		}
	}

	// A session header of an older client is ignored.
	h = std()
	h.Set("Mcp-Session-Id", "abc")
	if got := r.raw(http.MethodPost, h, listBody); got.status != 200 || got.header.Get("Mcp-Session-Id") != "" {
		t.Errorf("session header: %d %q", got.status, got.header.Get("Mcp-Session-Id"))
	}
}

func TestBase64ToolNameHeader(t *testing.T) {
	r := newRig(t)
	name := "fake_echo"
	h := http.Header{
		"Authorization":        {"Bearer " + readToken},
		"Mcp-Method":           {"tools/call"},
		"Mcp-Name":             {"=?base64?" + base64.StdEncoding.EncodeToString([]byte(name)) + "?="},
		"Mcp-Protocol-Version": {ProtocolVersion},
	}
	got := r.raw(http.MethodPost, h, rpcBody("tools/call", map[string]any{"name": name, "arguments": map[string]any{"text": "x"}}))
	if res, e := got.rpc(t); e != nil || res["isError"] == true {
		t.Errorf("%s", got.body)
	}
}

func TestSchemaDerivation(t *testing.T) {
	s := toolschema.Of(queryRecordsInput{})
	b, _ := json.Marshal(s)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["type"] != "object" || m["additionalProperties"] != false {
		t.Errorf("root: %s", b)
	}
	if req := m["required"].([]any); len(req) != 1 || req[0] != "table" {
		t.Errorf("required %v", m["required"])
	}
	props := m["properties"].(map[string]any)
	limit := props["limit"].(map[string]any)
	if limit["type"] != "integer" || limit["minimum"] != float64(1) || limit["maximum"] != float64(200) || limit["default"] != float64(25) {
		t.Errorf("limit %v", limit)
	}
	// The filter tree refers to itself: a definition, not an endless expansion.
	filter := props["filter"].(map[string]any)
	if filter["type"] != "object" {
		t.Errorf("filter %v", filter)
	}
	args := filter["properties"].(map[string]any)["args"].(map[string]any)["items"].(map[string]any)
	if args["$ref"] != "#/$defs/FilterNode" {
		t.Errorf("args items %v", args)
	}
	if _, ok := m["$defs"].(map[string]any)["FilterNode"]; !ok {
		t.Errorf("no definition of FilterNode: %s", b)
	}
	if got := toolschema.Of(listBasesInput{}); got["additionalProperties"] != false || got["type"] != "object" {
		t.Errorf("no-argument tool: %v", got)
	}
}

func TestRegistryIsConsistent(t *testing.T) {
	seen := map[string]bool{}
	for _, tool := range Registry() {
		if seen[tool.Name] {
			t.Errorf("%s is listed twice", tool.Name)
		}
		seen[tool.Name] = true
		if !strings.HasPrefix(tool.Name, "deskdb_") || tool.Title == "" || len(tool.Description) < 80 || tool.call == nil {
			t.Errorf("%s is incomplete", tool.Name)
		}
		if tool.Group == "" {
			t.Errorf("%s has no capability group", tool.Name)
		}
		if tool.Hints.ReadOnly && tool.Hints.Destructive {
			t.Errorf("%s is read-only and destructive", tool.Name)
		}
	}
	for _, name := range []string{"deskdb_list_bases", "deskdb_describe_base", "deskdb_query_records"} {
		if !seen[name] {
			t.Errorf("%s is missing", name)
		}
	}
}

func TestToolReferenceIsCurrent(t *testing.T) {
	have, err := os.ReadFile("../../docs/mcp-tools.md")
	if err != nil {
		t.Fatal(err)
	}
	if string(have) != Markdown() {
		t.Error("docs/mcp-tools.md is stale: run scripts/gen-api.sh (or `go run ./cmd/deskdb mcp-tools --markdown -o docs/mcp-tools.md`)")
	}
}
