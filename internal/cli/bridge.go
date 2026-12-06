package cli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
)

// The local bridge (`deskdb mcp`, docs/CLI.md "Use as a local MCP server"):
// a client that starts a local program and talks to it over standard input and
// output gets the instance's /mcp endpoint. The server is stateless, so the
// bridge keeps no state either: each line of standard input is one JSON-RPC
// message, posted to <DESKDB_URL>/mcp with the bearer token, and each answer
// is written as one line of standard output.
//
// The rules it follows are those of the stdio and Streamable HTTP bindings of
// revision 2026-07-28: newline-delimited messages with nothing else on
// standard output, diagnostics on standard error, the request metadata of the
// body mirrored into the headers MCP-Protocol-Version, Mcp-Method and Mcp-Name
// (the body stays the source of truth), an Accept header for both answer
// forms, 202 for a notification, and a JSON or SSE answer. A client that
// speaks an older revision (initialize handshake) is not translated: the
// server refuses it with a JSON-RPC error, which the bridge passes on.
// The bridge imports no server package.

const (
	// bridgeProtocolVersion is the revision the server speaks
	// (internal/mcp.ProtocolVersion; a test keeps the two equal). It is used
	// for the header when a message names no version, so that the server can
	// answer with its own error.
	bridgeProtocolVersion = "2026-07-28"
	metaProtocolVersion   = "io.modelcontextprotocol/protocolVersion"

	// maxBridgeMessage bounds one line of input and one answer.
	maxBridgeMessage = 64 << 20
	// maxInFlight bounds the requests the bridge forwards at the same time:
	// the server runs at most two calls of one token at once (MCP limits).
	maxInFlight = 2
)

// JSON-RPC error codes the bridge itself uses. The data member names the
// kind of failure for programs.
const (
	bridgeParseError     = -32700
	bridgeInvalidRequest = -32600
	bridgeFailure        = -32000
)

// bridge is one run of the local bridge.
type bridge struct {
	env  Env
	cfg  Profile
	cerr error // why the configuration is unusable; every request then fails with it
	c    *Client

	out   *bufio.Writer
	outMu sync.Mutex
	// logMu serialises writes to standard error: answers are forwarded
	// concurrently and each may log.
	logMu sync.Mutex

	mu       sync.Mutex
	inflight map[string]context.CancelFunc // by the JSON text of the request id
}

type bridgeMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func cmdMCP(ctx context.Context, args []string, env Env) error {
	fs := newFlags("mcp")
	pos, err := parseFlags(fs, args, env)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usagef("this command takes no arguments")
	}
	b := &bridge{env: env, out: bufio.NewWriter(env.Stdout), inflight: map[string]context.CancelFunc{}}
	b.cfg, b.cerr = env.resolveConfig()
	if b.cerr == nil {
		b.c = NewClient(b.cfg.URL, b.cfg.Token, env.Version)
		if plainHTTPRemote(b.cfg.URL) {
			b.logf("warning: %s is not encrypted; the token travels in plain text", b.cfg.URL)
		}
	} else {
		b.logf("%v", b.cerr)
	}
	return b.serve(ctx)
}

func (b *bridge) logf(format string, args ...any) {
	// The token is never part of an error text; the client does not print it.
	b.logMu.Lock()
	defer b.logMu.Unlock()
	_, _ = fmt.Fprintf(b.env.Stderr, "deskdb mcp: "+format+"\n", args...)
}

// serve reads messages until standard input ends (the client's signal to shut
// down), forwards them concurrently, and waits for the answers in flight.
func (b *bridge) serve(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	sem := make(chan struct{}, maxInFlight)
	in := bufio.NewReaderSize(b.env.Stdin, 64<<10)
	for {
		line, err := readBridgeLine(in)
		switch {
		case errors.Is(err, errBridgeLineTooLong):
			b.writeError(nil, bridgeInvalidRequest, "tooLarge", "The message is larger than the bridge accepts.")
			continue
		case err != nil && len(line) == 0:
			if !errors.Is(err, io.EOF) {
				b.logf("read standard input: %v", err)
			}
			wg.Wait()
			return nil
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return nil
		}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			b.handle(ctx, line)
		}()
	}
}

var errBridgeLineTooLong = errors.New("line too long")

// readBridgeLine reads one line of any length up to maxBridgeMessage. A longer
// line is skipped to its end and reported.
func readBridgeLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	tooLong := false
	for {
		part, isPrefix, err := r.ReadLine()
		if err != nil {
			if len(line) > 0 && !tooLong {
				return line, nil
			}
			if tooLong {
				return nil, errBridgeLineTooLong
			}
			return nil, err
		}
		if !tooLong {
			line = append(line, part...)
			if len(line) > maxBridgeMessage {
				tooLong, line = true, nil
			}
		}
		if !isPrefix {
			if tooLong {
				return nil, errBridgeLineTooLong
			}
			return line, nil
		}
	}
}

// handle forwards one message.
func (b *bridge) handle(ctx context.Context, line []byte) {
	var m bridgeMsg
	if err := json.Unmarshal(line, &m); err != nil {
		b.writeError(nil, bridgeParseError, "parse", "The message is not valid JSON.")
		return
	}
	if m.JSONRPC != "2.0" || m.Method == "" {
		if m.Method == "" && m.JSONRPC == "2.0" {
			b.logf("ignored a message that is a response; clients send requests and notifications only")
			return
		}
		b.writeError(m.ID, bridgeInvalidRequest, "invalidRequest", "Not a JSON-RPC 2.0 request.")
		return
	}
	isRequest := len(m.ID) > 0
	if m.Method == "notifications/cancelled" {
		// Over HTTP, abandoning the request is the cancellation; the
		// notification itself is not sent (the HTTP binding defines none).
		b.cancelRequest(m.Params)
		return
	}
	if b.cerr != nil {
		if isRequest {
			b.writeError(m.ID, bridgeFailure, "notSignedIn", b.cerr.Error())
		}
		return
	}
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	key := string(m.ID)
	if isRequest {
		b.mu.Lock()
		b.inflight[key] = cancel
		b.mu.Unlock()
		defer func() {
			b.mu.Lock()
			delete(b.inflight, key)
			b.mu.Unlock()
		}()
	}
	b.forward(rctx, m, line, isRequest)
}

// cancelRequest ends the request a notifications/cancelled names: the HTTP
// request is abandoned, which the server treats as cancellation. No answer is
// written for it.
func (b *bridge) cancelRequest(params json.RawMessage) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(params, &p) != nil || len(p.RequestID) == 0 {
		return
	}
	b.mu.Lock()
	cancel := b.inflight[string(p.RequestID)]
	b.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// requestMeta reads what the headers mirror from the body.
func requestMeta(m bridgeMsg) (version, name string) {
	var p struct {
		Name string `json:"name"`
		URI  string `json:"uri"`
		Meta struct {
			Version string `json:"io.modelcontextprotocol/protocolVersion"`
		} `json:"_meta"`
	}
	_ = json.Unmarshal(m.Params, &p)
	version = p.Meta.Version
	if version == "" {
		version = bridgeProtocolVersion
	}
	switch m.Method {
	case "tools/call", "prompts/get":
		name = p.Name
	case "resources/read":
		name = p.URI
	}
	return version, name
}

// headerValue encodes a value for a header: as it is when it is plain visible
// ASCII, else, or when it looks like the sentinel, as =?base64?...?=.
func headerValue(v string) string {
	safe := v != "" && v == strings.TrimSpace(v)
	for i := 0; safe && i < len(v); i++ {
		if v[i] < 0x20 || v[i] > 0x7e {
			safe = false
		}
	}
	if safe && strings.HasPrefix(v, "=?base64?") && strings.HasSuffix(v, "?=") {
		safe = false
	}
	if safe {
		return v
	}
	return "=?base64?" + base64.StdEncoding.EncodeToString([]byte(v)) + "?="
}

func (b *bridge) forward(ctx context.Context, m bridgeMsg, body []byte, isRequest bool) {
	version, name := requestMeta(m)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.c.base+"/mcp", bytes.NewReader(body))
	if err != nil {
		b.fail(m.ID, isRequest, "address", err.Error())
		return
	}
	req.Header.Set("Authorization", "Bearer "+b.c.token)
	req.Header.Set("User-Agent", b.c.agent)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", version)
	req.Header.Set("Mcp-Method", m.Method)
	if name != "" {
		req.Header.Set("Mcp-Name", headerValue(name))
	}
	resp, err := b.c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return // cancelled by the client, or shutting down
		}
		kind, msg := b.transportFailure(err)
		b.fail(m.ID, isRequest, kind, msg)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))

	switch {
	case resp.StatusCode == http.StatusAccepted:
		return // a notification was accepted: nothing to answer
	case mt == "text/event-stream" && resp.StatusCode == http.StatusOK:
		if err := b.relayStream(resp.Body); err != nil && ctx.Err() == nil {
			b.fail(m.ID, isRequest, "stream", "The answer was cut off: "+err.Error())
		}
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBridgeMessage+1))
	if err != nil {
		if ctx.Err() == nil {
			b.fail(m.ID, isRequest, "unreachable", fmt.Sprintf("The answer from %s was cut off: %v", b.c.base, err))
		}
		return
	}
	if len(data) > maxBridgeMessage {
		b.fail(m.ID, isRequest, "tooLarge", "The answer is larger than the bridge passes on.")
		return
	}
	// A JSON-RPC body is the server's own answer or error: pass it on, also
	// with an HTTP error status (a header mismatch is a 400 with a body).
	if strings.HasSuffix(mt, "json") && looksLikeRPC(data) {
		b.writeLine(data)
		return
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		b.fail(m.ID, isRequest, "badAnswer", "The server's answer is not a JSON-RPC message; check that the address leads to a DeskDB server.")
		return
	}
	kind, msg := b.statusFailure(resp)
	b.fail(m.ID, isRequest, kind, msg)
}

func looksLikeRPC(data []byte) bool {
	var probe struct {
		JSONRPC string `json:"jsonrpc"`
	}
	return json.Unmarshal(data, &probe) == nil && probe.JSONRPC == "2.0"
}

// relayStream writes each event of a server-sent events answer as one line.
func (b *bridge) relayStream(body io.Reader) error {
	r := bufio.NewReaderSize(body, 64<<10)
	var data []byte
	flush := func() {
		if len(data) > 0 {
			if looksLikeRPC(data) {
				b.writeLine(data)
			}
			data = nil
		}
	}
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			line = bytes.TrimRight(line, "\r\n")
			switch {
			case len(line) == 0:
				flush()
			case bytes.HasPrefix(line, []byte("data:")):
				chunk := bytes.TrimPrefix(bytes.TrimPrefix(line, []byte("data:")), []byte(" "))
				if len(data) > 0 {
					data = append(data, '\n')
				}
				data = append(data, chunk...)
				if len(data) > maxBridgeMessage {
					return errors.New("an event is too large")
				}
			}
			// Comments (":") and other fields (event, id, retry) carry nothing here.
		}
		if err != nil {
			flush()
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// transportFailure names a request that got no HTTP answer.
func (b *bridge) transportFailure(err error) (kind, msg string) {
	hint := " Check the address in DESKDB_URL (or run \"deskdb login\" again)."
	var (
		unknownAuth x509.UnknownAuthorityError
		hostErr     x509.HostnameError
		certInvalid x509.CertificateInvalidError
		recHdr      tls.RecordHeaderError
	)
	switch {
	case errors.As(err, &unknownAuth), errors.As(err, &hostErr), errors.As(err, &certInvalid), errors.As(err, &recHdr):
		return "tls", fmt.Sprintf("Cannot make a secure connection to %s: %v.%s If the server uses a private certificate authority, make this machine trust it.", b.c.base, err, hint)
	case strings.Contains(err.Error(), "tls:") || strings.Contains(err.Error(), "x509:") || strings.Contains(err.Error(), "server gave HTTP response to HTTPS client"):
		return "tls", fmt.Sprintf("Cannot make a secure connection to %s: %v.%s", b.c.base, err, hint)
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return "unreachable", fmt.Sprintf("Cannot find the host of %s: %v.%s", b.c.base, dns.Err, hint)
	}
	return "unreachable", fmt.Sprintf("Cannot reach %s: %v.%s", b.c.base, err, hint)
}

// statusFailure names an HTTP error that carries no JSON-RPC message.
func (b *bridge) statusFailure(resp *http.Response) (kind, msg string) {
	detail := ""
	if p, ok := problemFrom(resp).(*ProblemError); ok {
		detail = strings.TrimSpace(p.Detail)
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return "unauthorized", "The server refused the token (401). It may be wrong, expired or revoked: create a new API token in the web app and set DESKDB_TOKEN or run \"deskdb login\"."
	case http.StatusForbidden:
		return "forbidden", "The server refused the request (403)." + suffix(detail)
	case http.StatusNotFound:
		return "disabled", "The server has no MCP endpoint at " + b.c.base + "/mcp. An admin must switch MCP on in the instance settings, or the address is not the DeskDB server's (check DESKDB_URL)."
	case http.StatusRequestEntityTooLarge:
		return "tooLarge", "The server refused the request as too large (413)."
	case http.StatusTooManyRequests:
		ra := resp.Header.Get("Retry-After")
		if ra != "" {
			ra = " Retry after " + ra + " seconds."
		}
		return "rateLimited", "The server asks for fewer requests (429)." + ra
	}
	return "server", fmt.Sprintf("The server answered %d %s.%s", resp.StatusCode, http.StatusText(resp.StatusCode), suffix(detail))
}

func suffix(detail string) string {
	if detail == "" {
		return ""
	}
	return " " + detail
}

// fail reports a failure to the client as a JSON-RPC error when the message
// was a request, and to standard error either way.
func (b *bridge) fail(id json.RawMessage, isRequest bool, kind, msg string) {
	b.logf("%s: %s", kind, msg)
	if isRequest {
		b.writeError(id, bridgeFailure, kind, msg)
	}
}

func (b *bridge) writeError(id json.RawMessage, code int, kind, msg string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	out, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": msg, "data": map[string]string{"kind": kind}},
	})
	b.writeLine(out)
}

// writeLine writes one message and a newline. The message is compacted: a
// message must not hold a newline.
func (b *bridge) writeLine(msg []byte) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, msg); err != nil {
		b.logf("dropped an answer that is not valid JSON")
		return
	}
	buf.WriteByte('\n')
	b.outMu.Lock()
	defer b.outMu.Unlock()
	if _, err := b.out.Write(buf.Bytes()); err == nil {
		err = b.out.Flush()
		if err != nil {
			b.logf("write standard output: %v", err)
		}
	} else {
		b.logf("write standard output: %v", err)
	}
}
