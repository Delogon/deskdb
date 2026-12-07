package audit

import (
	"context"

	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// IP returns the client address of the request in ctx, or "".
func IP(ctx context.Context) string {
	if info := httpx.InfoFromContext(ctx); info != nil {
		return info.ClientIP
	}
	return ""
}

// UserAgent returns a clipped form of the request's user agent, or "".
func UserAgent(ctx context.Context) string {
	if info := httpx.InfoFromContext(ctx); info != nil {
		return kernel.ClipBytes(info.UserAgent, maxText)
	}
	return ""
}

type tokenKey struct{}

// WithToken marks ctx as a request made with the API token of the given id,
// so every audit entry written for it says so.
func WithToken(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, tokenKey{}, id)
}

func tokenFrom(ctx context.Context) string {
	id, _ := ctx.Value(tokenKey{}).(string)
	return id
}

type viaKey struct{}

// WithVia names the channel a token's request came through, such as "mcp",
// for the "via" detail of every audit entry written for it. Without it the
// detail says "api_token".
func WithVia(ctx context.Context, via string) context.Context {
	return context.WithValue(ctx, viaKey{}, via)
}

func viaFrom(ctx context.Context) string {
	v, _ := ctx.Value(viaKey{}).(string)
	return v
}

// TokenAndVia returns the token id and the channel name ctx was marked with,
// for tests of the code that marks a request.
func TokenAndVia(ctx context.Context) (token, via string) { return tokenFrom(ctx), viaFrom(ctx) }
