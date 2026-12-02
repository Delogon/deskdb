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
