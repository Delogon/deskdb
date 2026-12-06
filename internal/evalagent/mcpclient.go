package evalagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/Delogon/deskdb/internal/mcp"
)

// Result is what one tool call returned.
type Result struct {
	// Structured is the structured content, nil for a tool error.
	Structured map[string]any
	// Text is the first text item: the copy of the result, or the message of
	// a tool error.
	Text string
	// IsError says that the tool reported a problem to the agent.
	IsError bool
	// Size is the size of the whole answer as sent, in bytes.
	Size int
}

// ToolInfo is a tool as tools/list describes it.
type ToolInfo struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// Caller runs tools. MCPClient is the real one; tests may use a fake.
type Caller interface {
	Call(ctx context.Context, tool string, args map[string]any) (Result, error)
}

// MCPClient speaks to /mcp of a running DeskDB with an API token.
type MCPClient struct {
	// URL is the address of the endpoint, such as http://127.0.0.1:8080/mcp.
	URL   string
	Token string
	HTTP  *http.Client
}

var _ Caller = (*MCPClient)(nil)

// Call runs one tool. A tool error is a Result with IsError; an error is
// returned only when the call itself failed (transport, protocol).
func (c *MCPClient) Call(ctx context.Context, tool string, args map[string]any) (Result, error) {
	if args == nil {
		args = map[string]any{}
	}
	raw, err := c.post(ctx, "tools/call", map[string]any{"name": tool, "arguments": args}, tool)
	if err != nil {
		return Result{}, err
	}
	var out struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			StructuredContent map[string]any `json:"structuredContent"`
			IsError           bool           `json:"isError"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return Result{}, fmt.Errorf("evalagent: %s: the answer is not JSON: %w", tool, err)
	}
	if out.Error != nil {
		return Result{}, fmt.Errorf("evalagent: %s: protocol error: %s", tool, out.Error.Message)
	}
	res := Result{Structured: out.Result.StructuredContent, IsError: out.Result.IsError, Size: len(raw)}
	if len(out.Result.Content) > 0 {
		res.Text = out.Result.Content[0].Text
	}
	return res, nil
}

// Tools lists the tools the token may use.
func (c *MCPClient) Tools(ctx context.Context) ([]ToolInfo, error) {
	raw, err := c.post(ctx, "tools/list", nil, "")
	if err != nil {
		return nil, err
	}
	var out struct {
		Result struct {
			Tools []ToolInfo `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("evalagent: tools/list: %w", err)
	}
	return out.Result.Tools, nil
}

func (c *MCPClient) post(ctx context.Context, method string, params map[string]any, name string) ([]byte, error) {
	if params == nil {
		params = map[string]any{}
	}
	params["_meta"] = map[string]any{
		"io.modelcontextprotocol/protocolVersion":    mcp.ProtocolVersion,
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Method", method)
	req.Header.Set("Mcp-Protocol-Version", mcp.ProtocolVersion)
	if name != "" {
		req.Header.Set("Mcp-Name", name)
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("evalagent: %s: %w", method, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("evalagent: %s: %w", method, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("evalagent: %s: status %d: %s", method, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return raw, nil
}

// ErrNoToken is returned when a task needs a token the caller cannot make.
var ErrNoToken = errors.New("evalagent: no token for these capabilities")
