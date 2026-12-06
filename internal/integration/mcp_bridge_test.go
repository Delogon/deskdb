package integration

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/cli"
	"github.com/Delogon/deskdb/internal/mcp"
)

// M6-A12: `deskdb mcp`, the local bridge, against the real server.

// bridgeSession runs the bridge with the given input lines and returns the
// lines of standard output and the text of standard error.
func bridgeSession(t *testing.T, url, token string, lines ...string) ([]map[string]any, string) {
	t.Helper()
	var out, errb bytes.Buffer
	env := cli.Env{
		Getenv: func(k string) string {
			switch k {
			case cli.EnvURL:
				return url
			case cli.EnvToken:
				return token
			}
			return ""
		},
		Stdin: strings.NewReader(strings.Join(lines, "\n") + "\n"), Stdout: &out, Stderr: &errb,
		ConfigDir: t.TempDir(), Version: "test",
	}
	if code := cli.Run(context.Background(), []string{"mcp"}, env); code != 0 {
		t.Fatalf("exit code %d: %s", code, errb.String())
	}
	var msgs []map[string]any
	sc := bufio.NewScanner(&out)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil || m["jsonrpc"] != "2.0" {
			t.Fatalf("standard output holds a line that is not a JSON-RPC message: %.200q", sc.Text())
		}
		msgs = append(msgs, m)
	}
	return msgs, errb.String()
}

func bridgeLine(id int, method string, params map[string]any) string {
	if params == nil {
		params = map[string]any{}
	}
	params["_meta"] = map[string]any{"io.modelcontextprotocol/protocolVersion": mcp.ProtocolVersion}
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	return string(b)
}

func TestMCPBridgeListsAndCallsTools(t *testing.T) {
	f := newMCPFixture(t)
	token := f.read.token
	msgs, stderr := bridgeSession(t, f.s.url, token,
		bridgeLine(1, "server/discover", nil),
		bridgeLine(2, "tools/list", nil),
		bridgeLine(3, "tools/call", map[string]any{"name": "deskdb_list_bases", "arguments": map[string]any{}}),
		`{"jsonrpc":"2.0","method":"notifications/unknown"}`,
	)
	if len(msgs) != 3 {
		t.Fatalf("%d answers, want 3: %v", len(msgs), msgs)
	}
	byID := map[float64]map[string]any{}
	for _, m := range msgs {
		byID[m["id"].(float64)] = m
	}
	if v := byID[1]["result"].(map[string]any)["supportedVersions"].([]any); v[0] != mcp.ProtocolVersion {
		t.Errorf("discover: %v", v)
	}
	var names []string
	for _, tl := range byID[2]["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tl.(map[string]any)["name"].(string))
	}
	if !strings.Contains(strings.Join(names, ","), "deskdb_list_bases") {
		t.Errorf("tools: %v", names)
	}
	res := byID[3]["result"].(map[string]any)
	if res["isError"] == true || !strings.Contains(fmt.Sprint(res["structuredContent"]), "Projects") {
		t.Errorf("list_bases through the bridge: %v", res)
	}
	if strings.Contains(stderr, token) {
		t.Errorf("the token is on standard error")
	}
}

func TestMCPBridgeFailureCases(t *testing.T) {
	s := start(t)
	ada, ws := s.admin()
	secret := createToken(ada, "agent", accessRead, ws.ID).Secret
	line := bridgeLine(1, "tools/list", nil)
	kind := func(msgs []map[string]any) string {
		t.Helper()
		if len(msgs) != 1 {
			t.Fatalf("answers: %v", msgs)
		}
		e, ok := msgs[0]["error"].(map[string]any)
		if !ok {
			t.Fatalf("no error: %v", msgs[0])
		}
		return e["data"].(map[string]any)["kind"].(string)
	}

	// MCP is off by default.
	msgs, _ := bridgeSession(t, s.url, secret, line)
	if k := kind(msgs); k != "disabled" {
		t.Errorf("MCP off: %s", k)
	}
	enableMCP(ada)

	msgs, _ = bridgeSession(t, s.url, "dsk_"+strings.Repeat("a", 40), line)
	if k := kind(msgs); k != "unauthorized" {
		t.Errorf("bad token: %s", k)
	}
	msgs, _ = bridgeSession(t, "http://127.0.0.1:1", secret, line)
	if k := kind(msgs); k != "unreachable" {
		t.Errorf("unreachable: %s", k)
	}
	// The server's own protocol errors pass through unchanged.
	msgs, _ = bridgeSession(t, s.url, secret, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"1999-01-01"}}}`)
	if e := msgs[0]["error"].(map[string]any); e["code"] != float64(-32022) {
		t.Errorf("unsupported version: %v", e)
	}
}

func TestMCPBridgeSpeaksTheServersRevision(t *testing.T) {
	// The bridge cannot import the server; it names the revision itself.
	if got := cli.BridgeProtocolVersion; got != mcp.ProtocolVersion {
		t.Errorf("the bridge speaks %s, the server %s", got, mcp.ProtocolVersion)
	}
}
