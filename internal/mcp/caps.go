package mcp

import (
	"context"
	"slices"

	"github.com/Delogon/deskdb/internal/authz"
)

// GroupAllowed reports whether the request's grant covers the capability
// group of a tool in at least one workspace. tools/list shows a tool only
// when it does, and a call to a tool the grant does not cover is answered as
// if the tool did not exist. The service layer still checks every single call
// against the base and the owner's role.
var GroupAllowed = capabilityGroupAllowed

// allowed reports whether the grant covers one of the tool's groups.
func (t *Tool) allowed(ctx context.Context) bool {
	return GroupAllowed(ctx, t.Group) || slices.ContainsFunc(t.Also, func(g Group) bool { return GroupAllowed(ctx, g) })
}

func capabilityGroupAllowed(ctx context.Context, g Group) bool {
	grant := authz.GrantFrom(ctx)
	if grant == nil {
		// Over MCP a request always carries the grant of its token.
		return false
	}
	for _, e := range grant.Entries {
		if e.Has(authz.Capability(g)) {
			return true
		}
	}
	return false
}
