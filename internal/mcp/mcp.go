// Package mcp is DeskDB's Model Context Protocol endpoint: POST /mcp on the
// main listener, in the stateless Streamable HTTP form of the 2026-07-28
// revision (no session, no handshake, one POST per call).
//
// The server is written by hand rather than on the official Go SDK; the
// numbers behind that choice are in docs/MCP.md, section "Design".
//
// A tool is one value of type Tool, built with NewTool, listed in tools.go and
// kept in its own file (tool_<name>.go). It receives the request context, which
// already carries the token owner and the token's grant, so every check of the
// service layer applies to it unchanged. A tool never reads SQL or calls the
// instance's own HTTP API.
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Delogon/deskdb/internal/toolschema"
)

// ProtocolVersion is the one revision of the protocol the server speaks.
const ProtocolVersion = "2026-07-28"

// Keys of the request and result metadata (_meta) the revision defines.
const (
	metaProtocolVersion = "io.modelcontextprotocol/protocolVersion"
	metaServerInfo      = "io.modelcontextprotocol/serverInfo"
)

// ServerName is what the server calls itself in server/discover.
const ServerName = "deskdb"

// Group is the capability group a tool needs (docs: contracts section 1). A
// token sees a tool in tools/list only when its grant allows the group.
type Group string

// The capability groups a tool can ask for. The group manage is never
// available over MCP and so has no constant here.
const (
	GroupRead    Group = "read"
	GroupRecords Group = "records"
	GroupSchema  Group = "schema"
	GroupDelete  Group = "delete"
)

// Hints tell a client what a tool does to data. They are hints only: the
// server enforces nothing on their account.
type Hints struct {
	ReadOnly    bool
	Destructive bool
	Idempotent  bool
}

// Tool is one thing an agent can call.
type Tool struct {
	// Name is the fixed name of contracts section 4, such as deskdb_list_bases.
	Name string
	// Title is a short name for people.
	Title string
	// Description is written as for a new teammate: what the tool is for, what
	// it returns and what to try when it fails.
	Description string
	Group       Group
	// Also lists other groups that allow the tool as well as Group does. The
	// service layer decides what a call may touch.
	Also  []Group
	Hints Hints
	// Input is a value of the Go struct the arguments decode into. The tool's
	// JSON Schema is derived from it.
	Input any
	// Available, when set, hides the tool from tools/list (and refuses calls)
	// where it returns false, for example when a base setting is off.
	Available func(ctx context.Context, env *Env) bool
	// Denied, when set, is what a token whose grant lacks the tool's group
	// hears if it calls the tool anyway, instead of "Unknown tool". The tool
	// stays out of tools/list for that token either way.
	Denied string

	call func(ctx context.Context, env *Env, raw json.RawMessage) (Result, error)
}

// Spec is what NewTool takes besides the function.
type Spec struct {
	Name        string
	Title       string
	Description string
	Group       Group
	Also        []Group
	Hints       Hints
	Available   func(ctx context.Context, env *Env) bool
	Denied      string
}

// NewTool builds a tool whose arguments decode into In. Unknown arguments are
// refused with a message that lists the known ones, so a model can correct
// itself. In must be a struct.
func NewTool[In any](spec Spec, call func(ctx context.Context, env *Env, in In) (Result, error)) Tool {
	var zero In
	return Tool{
		Name: spec.Name, Title: spec.Title, Description: spec.Description,
		Group: spec.Group, Also: spec.Also, Hints: spec.Hints, Available: spec.Available, Denied: spec.Denied, Input: zero,
		call: func(ctx context.Context, env *Env, raw json.RawMessage) (Result, error) {
			var in In
			if err := decodeArguments(raw, &in); err != nil {
				return Result{}, UserError(argumentMessage(err, zero))
			}
			return call(ctx, env, in)
		},
	}
}

// Call runs the tool on raw arguments, bypassing the middleware chain. The
// server runs tools through the chain; tests may call this.
func (t Tool) Call(ctx context.Context, env *Env, raw json.RawMessage) (Result, error) {
	return t.call(ctx, env, raw)
}

func decodeArguments(raw json.RawMessage, into any) error {
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage(`{}`)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("unexpected data after the arguments")
	}
	return nil
}

func argumentMessage(err error, in any) string {
	if msg := shapeRefusal(err); msg != "" { // M7-D18: what is not done through MCP, and who does it
		return msg
	}
	names := toolschema.PropertyNames(in)
	hint := ""
	if len(names) > 0 {
		hint = " Arguments of this tool: " + strings.Join(names, ", ") + "."
	} else {
		hint = " This tool takes no arguments."
	}
	return "The arguments are not valid: " + err.Error() + "." + hint
}

// UserErrorf is an error a model can act on: the server shows its text to the
// agent as a tool error (isError) instead of a failure of the protocol. State
// what is wrong and what to do next.
type userError struct{ msg string }

func (e *userError) Error() string { return e.msg }

// UserError returns an error whose text goes to the agent as it is.
func UserError(msg string) error { return &userError{msg: msg} }

// UserErrorf is UserError with a format.
func UserErrorf(format string, args ...any) error {
	return &userError{msg: fmt.Sprintf(format, args...)}
}
