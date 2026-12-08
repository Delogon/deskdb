package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// runBridge feeds lines to the bridge and returns the lines it wrote to
// standard output and what it wrote to standard error.
func runBridge(t *testing.T, url, token string, input string) (out []string, errText string) {
	t.Helper()
	var so, se bytes.Buffer
	env := Env{
		Getenv: func(k string) string {
			switch k {
			case EnvURL:
				return url
			case EnvToken:
				return token
			}
			return ""
		},
		Stdin: strings.NewReader(input), Stdout: &so, Stderr: &se, ConfigDir: t.TempDir(), Version: "test",
	}
	done := make(chan int, 1)
	go func() { done <- Run(context.Background(), []string{"mcp"}, env) }()
	select {
	case code := <-done:
		if code != ExitOK {
			t.Fatalf("exit code %d, stderr %q", code, se.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the bridge did not end when standard input closed")
	}
	sc := bufio.NewReaderSize(&so, 1<<20)
	for {
		line, err := sc.ReadString('\n')
		if line != "" {
			if !strings.HasSuffix(line, "\n") {
				t.Fatalf("an unterminated line on standard output: %q", line)
			}
			out = append(out, strings.TrimSuffix(line, "\n"))
		}
		if err != nil {
			break
		}
	}
	for _, l := range out { // nothing but protocol messages
		var m struct{ JSONRPC string }
		if json.Unmarshal([]byte(l), &m) != nil || m.JSONRPC != "2.0" {
			t.Fatalf("standard output holds something that is not a JSON-RPC message: %.200q", l)
		}
	}
	return out, se.String()
}

func rpcErr(t *testing.T, line string) (code int, msg, kind string) {
	t.Helper()
	var m struct {
		ID    json.RawMessage
		Error struct {
			Code    int
			Message string
			Data    struct{ Kind string }
		}
	}
	if err := json.Unmarshal([]byte(line), &m); err != nil || m.Error.Code == 0 {
		t.Fatalf("not a JSON-RPC error: %q", line)
	}
	return m.Error.Code, m.Error.Message, m.Error.Data.Kind
}

func TestBridgeSetsHeadersAndPassesAnswers(t *testing.T) {
	var mu sync.Mutex
	var seen []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, r.Header.Clone())
		mu.Unlock()
		if r.URL.Path != "/mcp" || r.Method != http.MethodPost {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		var m bridgeMsg
		_ = json.Unmarshal(body, &m)
		if len(m.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		if m.Method == "stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, ": keep-alive\n\nevent: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\n"+
				"data: {\"jsonrpc\":\"2.0\",\"id\":"+string(m.ID)+",\"result\":{}}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		// Pretty-printed with newlines: the bridge must send one line.
		_, _ = io.WriteString(w, "{\n \"jsonrpc\": \"2.0\",\n \"id\": "+string(m.ID)+",\n \"result\": {\"x\": \"a\\nb\"}\n}\n")
	}))
	defer srv.Close()

	const meta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}`
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{` + meta + `}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/other","params":{}}` + "\n" +
		"\n" +
		`{"jsonrpc":"2.0","id":"s","method":"stream","params":{}}` + "\n" +
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"Ünï tool","arguments":{},` + meta + `}}` + "\n"
	out, stderr := runBridge(t, srv.URL, "dsk_secret", input)
	if len(out) != 4 { // list, stream progress, stream result, call; no answer for the notification
		t.Fatalf("got %d lines: %q", len(out), out)
	}
	if strings.Contains(stderr, "dsk_secret") {
		t.Errorf("the token is on standard error: %q", stderr)
	}
	byMethod := map[string]http.Header{}
	for _, h := range seen {
		byMethod[h.Get("Mcp-Method")] = h
	}
	h := byMethod["tools/list"]
	if h.Get("Authorization") != "Bearer dsk_secret" || h.Get("MCP-Protocol-Version") != "2026-07-28" ||
		!strings.Contains(h.Get("Accept"), "application/json") || !strings.Contains(h.Get("Accept"), "text/event-stream") ||
		h.Get("Content-Type") != "application/json" || h.Get("User-Agent") != "deskdb-cli/test" {
		t.Errorf("headers: %v", h)
	}
	if byMethod["notifications/other"] == nil {
		t.Error("the notification was not forwarded")
	}
	if got := byMethod["tools/call"].Get("Mcp-Name"); got != "=?base64?w5xuw68gdG9vbA==?=" {
		t.Errorf("Mcp-Name %q", got)
	}
	// Answers are forwarded concurrently, so they come in any order.
	var list string
	for _, line := range out {
		if strings.Contains(line, `"id":1,`) {
			list = line
		}
	}
	if !strings.Contains(list, `"result":{"x":"a\nb"}`) {
		t.Errorf("answer not compacted: %q", out)
	}
	// No version in the message: the bridge names the revision it speaks.
	if byMethod["stream"].Get("MCP-Protocol-Version") != bridgeProtocolVersion {
		t.Errorf("default version %q", byMethod["stream"].Get("MCP-Protocol-Version"))
	}
}

func TestBridgeLargeAnswerPassesUnbroken(t *testing.T) {
	big := strings.Repeat("x", 6<<20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"text":"`+big+`"}}`)
	}))
	defer srv.Close()
	// A large request too: 2 MiB of arguments on one line.
	req := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"t","arguments":{"v":"` + strings.Repeat("y", 2<<20) + `"}}}` + "\n"
	out, _ := runBridge(t, srv.URL, "dsk_t", req)
	if len(out) != 1 {
		t.Fatalf("%d lines", len(out))
	}
	var m struct{ Result struct{ Text string } }
	if err := json.Unmarshal([]byte(out[0]), &m); err != nil || m.Result.Text != big {
		t.Fatalf("the large answer was changed (err %v, len %d)", err, len(m.Result.Text))
	}
}

func TestBridgeFailuresAreJSONRPCErrors(t *testing.T) {
	status := func(code int, body, ct string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", ct)
			w.WriteHeader(code)
			_, _ = io.WriteString(w, body)
		}))
	}
	const call = `{"jsonrpc":"2.0","id":7,"method":"tools/list","params":{}}` + "\n"
	problem := `{"title":"Not Found","detail":"Not found."}`

	t.Run("unauthorized", func(t *testing.T) {
		s := status(401, `{"title":"Unauthorized"}`, "application/problem+json")
		defer s.Close()
		out, _ := runBridge(t, s.URL, "dsk_bad", call)
		_, msg, kind := rpcErr(t, out[0])
		if kind != "unauthorized" || !strings.Contains(msg, "token") || strings.Contains(msg, "dsk_bad") {
			t.Errorf("%s: %s", kind, msg)
		}
	})
	t.Run("disabled", func(t *testing.T) {
		s := status(404, problem, "application/problem+json")
		defer s.Close()
		out, _ := runBridge(t, s.URL, "dsk_t", call)
		_, msg, kind := rpcErr(t, out[0])
		if kind != "disabled" || !strings.Contains(msg, "switch MCP on") {
			t.Errorf("%s: %s", kind, msg)
		}
	})
	t.Run("a JSON-RPC error body with an error status is passed on", func(t *testing.T) {
		s := status(400, `{"jsonrpc":"2.0","id":7,"error":{"code":-32020,"message":"Header mismatch"}}`, "application/json")
		defer s.Close()
		out, _ := runBridge(t, s.URL, "dsk_t", call)
		if code, msg, _ := rpcErr(t, out[0]); code != -32020 || msg != "Header mismatch" {
			t.Errorf("%d %s", code, msg)
		}
	})
	t.Run("server error", func(t *testing.T) {
		s := status(502, "<html>bad gateway</html>", "text/html")
		defer s.Close()
		out, _ := runBridge(t, s.URL, "dsk_t", call)
		_, msg, kind := rpcErr(t, out[0])
		if kind != "server" || !strings.Contains(msg, "502") {
			t.Errorf("%s: %s", kind, msg)
		}
	})
	t.Run("unreachable", func(t *testing.T) {
		s := httptest.NewServer(http.NotFoundHandler())
		url := s.URL
		s.Close()
		out, errText := runBridge(t, url, "dsk_t", call+`{"jsonrpc":"2.0","method":"notifications/x"}`+"\n")
		if len(out) != 1 { // the notification gets no error line
			t.Fatalf("%d lines: %q", len(out), out)
		}
		_, msg, kind := rpcErr(t, out[0])
		if kind != "unreachable" || !strings.Contains(msg, "Check the address") || !strings.Contains(errText, "unreachable") {
			t.Errorf("%s: %s / %s", kind, msg, errText)
		}
	})
	t.Run("tls", func(t *testing.T) {
		s := httptest.NewTLSServer(http.NotFoundHandler()) // a certificate the client does not trust
		defer s.Close()
		out, _ := runBridge(t, s.URL, "dsk_t", call)
		_, msg, kind := rpcErr(t, out[0])
		if kind != "tls" || !strings.Contains(msg, "Check the address") {
			t.Errorf("%s: %s", kind, msg)
		}
	})
	t.Run("plain http to a tls address", func(t *testing.T) {
		s := httptest.NewTLSServer(http.NotFoundHandler())
		defer s.Close()
		out, _ := runBridge(t, strings.Replace(s.URL, "https://", "http://", 1), "dsk_t", call)
		if _, _, kind := rpcErr(t, out[0]); kind == "" {
			t.Error("no kind")
		}
	})
	t.Run("not signed in", func(t *testing.T) {
		out, errText := runBridge(t, "", "", call)
		_, msg, kind := rpcErr(t, out[0])
		if kind != "notSignedIn" || !strings.Contains(msg, "deskdb login") || !strings.Contains(errText, "not signed in") {
			t.Errorf("%s: %s", kind, msg)
		}
	})
	t.Run("not JSON", func(t *testing.T) {
		s := status(200, "hello", "text/plain")
		defer s.Close()
		out, _ := runBridge(t, s.URL, "dsk_t", "{oops\n"+call)
		if len(out) != 2 {
			t.Fatalf("%d lines: %q", len(out), out)
		}
		// The bridge handles lines concurrently, so the two answers come in
		// either order: the parse error has no id, the call's answer id 7.
		if strings.Contains(out[0], `"id":7`) {
			out[0], out[1] = out[1], out[0]
		}
		if code, _, _ := rpcErr(t, out[0]); code != bridgeParseError {
			t.Errorf("code %d", code)
		}
		if _, _, kind := rpcErr(t, out[1]); kind != "badAnswer" {
			t.Errorf("kind %s", kind)
		}
	})
}

func TestBridgeCancelAbandonsTheRequest(t *testing.T) {
	started := make(chan struct{})
	gone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // lets the server notice a closed connection
		close(started)
		<-r.Context().Done()
		close(gone)
		// (a second request would panic on the closed channels: the
		// cancellation notification must not reach the server)
	}))
	defer srv.CloseClientConnections()
	defer srv.Close()
	pr, pw := io.Pipe()
	var so bytes.Buffer
	env := Env{
		Getenv: func(k string) string { return map[string]string{EnvURL: srv.URL, EnvToken: "dsk_t"}[k] },
		Stdin:  pr, Stdout: &so, Stderr: io.Discard, ConfigDir: t.TempDir(),
	}
	done := make(chan int, 1)
	go func() { done <- Run(context.Background(), []string{"mcp"}, env) }()
	_, _ = io.WriteString(pw, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"slow"}}`+"\n")
	<-started
	_, _ = io.WriteString(pw, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":5}}`+"\n")
	select {
	case <-gone:
	case <-time.After(10 * time.Second):
		t.Fatal("the request was not abandoned")
	}
	_ = pw.Close()
	<-done
	if so.Len() != 0 {
		t.Errorf("an answer for a cancelled request: %q", so.String())
	}
}

func TestBridgeRejectsArguments(t *testing.T) {
	var out, errb bytes.Buffer
	if code := Run(context.Background(), []string{"mcp", "extra"}, Env{Stdout: &out, Stderr: &errb}); code != ExitUsage {
		t.Errorf("exit %d", code)
	}
}
