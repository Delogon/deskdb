package mcp

import (
	"context"
	"encoding/json"
	"errors"
)

// Call is one tools/call as the middleware chain sees it.
type Call struct {
	Tool *Tool
	Env  *Env
	// Arguments are the raw arguments of the request.
	Arguments json.RawMessage
}

// Handler runs a call.
type Handler func(ctx context.Context, c *Call) (Result, error)

// Middleware wraps a Handler. Register one with Server.Use.
type Middleware func(next Handler) Handler

// errToolUnavailable is returned by the capability check. The server answers
// it exactly like a tool that does not exist.
var errToolUnavailable = errors.New("mcp: tool not available to this token")

// chain wraps h in mw, the first of mw outermost.
func chain(h Handler, mw []Middleware) Handler {
	for i := len(mw) - 1; i >= 0; i-- {
		h = mw[i](h)
	}
	return h
}

// requireCapability refuses a call to a tool the token's grant does not cover
// or that is not available now.
func requireCapability(next Handler) Handler {
	return func(ctx context.Context, c *Call) (Result, error) {
		if !toolVisible(ctx, c.Env, c.Tool) {
			return Result{}, errToolUnavailable
		}
		return next(ctx, c)
	}
}

// toolVisible is the one rule for tools/list and tools/call: the grant covers
// the tool's group and the tool says it is available.
func toolVisible(ctx context.Context, env *Env, t *Tool) bool {
	if !GroupAllowed(ctx, t.Group) {
		return false
	}
	return t.Available == nil || t.Available(ctx, env)
}

// run is the innermost handler: the tool itself.
func run(ctx context.Context, c *Call) (Result, error) {
	return c.Tool.call(ctx, c.Env, c.Arguments)
}
