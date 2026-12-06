package mcp

import (
	"context"

	"github.com/Delogon/deskdb/internal/authz"
)

// GroupAllowed reports whether the request's grant covers the capability
// group of a tool somewhere. tools/list shows a tool only when it does, and a
// call to a tool the grant does not cover is answered as if the tool did not
// exist.
//
// This is the one place where a tool's group meets the authorisation model, so
// that the capability groups of M6-A01 plug in here: it is a variable for that
// reason, and nothing else in the package looks at the grant. The default
// below knows only what tokens carry today, read or write access per
// workspace: read needs any workspace in the grant, every other group needs
// write access to one. The service layer still checks every single call.
var GroupAllowed = scopeGroupAllowed

func scopeGroupAllowed(ctx context.Context, g Group) bool {
	grant := authz.GrantFrom(ctx)
	if grant == nil {
		// Over MCP a request always carries the grant of its token.
		return false
	}
	for _, access := range grant.Scopes {
		switch g {
		case GroupRead:
			return true
		default:
			if access == authz.AccessWrite {
				return true
			}
		}
	}
	return false
}
