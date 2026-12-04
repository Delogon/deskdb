package audit

import (
	"context"

	"github.com/Delogon/deskdb/internal/httpx"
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
		return clip(info.UserAgent)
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
