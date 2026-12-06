package authz

import (
	"context"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/kernel"
)

// Access is how much an API token may do in one workspace.
type Access string

const (
	// AccessRead allows only the actions that change nothing.
	AccessRead Access = "read"
	// AccessWrite allows every action, as far as the owner's role allows it.
	AccessWrite Access = "write"
)

// Valid reports whether a is one of the access levels.
func (a Access) Valid() bool { return a == AccessRead || a == AccessWrite }

// readOnly are the actions a read scope allows. Nothing in it changes stored
// data or what other people can reach.
var readOnly = map[Action]bool{
	ActionRead:   true,
	ActionExport: true,
}

// ReadOnly reports whether the action changes nothing, so a read scope
// allows it.
func ReadOnly(action Action) bool { return readOnly[action] }

// Grant limits a request made with an API token to the token's scopes. A
// request with a session carries no grant, and its user's role alone decides.
//
// A token never adds a right. Every check takes the role the owner holds
// right now and the token's scope for the workspace, and allows only what
// both allow; so removing a member or lowering a role takes effect on the
// member's tokens with the next request.
type Grant struct {
	Scopes map[uuid.UUID]Access
}

// allows reports whether the grant covers the action in the workspace. found
// is false when the workspace is outside the grant altogether.
func (g *Grant) allows(workspaceID uuid.UUID, action Action) (found, ok bool) {
	access, found := g.Scopes[workspaceID]
	if !found {
		return false, false
	}
	return true, access == AccessWrite || ReadOnly(action)
}

type grantKey struct{}

// WithGrant limits every check made with the context to the grant.
func WithGrant(ctx context.Context, g *Grant) context.Context {
	return context.WithValue(ctx, grantKey{}, g)
}

// GrantFrom returns the grant of the request, or nil for a session.
func GrantFrom(ctx context.Context) *Grant {
	g, _ := ctx.Value(grantKey{}).(*Grant)
	return g
}

// ScopeForbidden is the error for a token whose scope does not allow an action
// its owner's role would allow.
func ScopeForbidden() error {
	return kernel.Forbidden("This API token's scope does not allow this.")
}

// CheckScope refuses an action that the request's token does not cover in the
// workspace. A workspace outside the token is answered as if it did not exist.
// A request with a session passes. Require already applies it; call it
// directly only where the role is read some other way.
func CheckScope(ctx context.Context, workspaceID uuid.UUID, action Action) error {
	g := GrantFrom(ctx)
	if g == nil {
		return nil
	}
	found, ok := g.allows(workspaceID, action)
	if !found {
		return kernel.NotFound("workspace")
	}
	if !ok {
		return ScopeForbidden()
	}
	return nil
}

// Visible reports whether the request may see the workspace at all: always
// with a session, and with a token only when one of its scopes names it.
func Visible(ctx context.Context, workspaceID uuid.UUID) bool {
	g := GrantFrom(ctx)
	if g == nil {
		return true
	}
	_, found := g.Scopes[workspaceID]
	return found
}

// CapabilitiesIn lists the actions the role allows in the workspace for this
// request: the role's capabilities, limited by the token's scope when there is
// one.
func CapabilitiesIn(ctx context.Context, workspaceID uuid.UUID, role Role) []string {
	out := make([]string, 0, len(Actions))
	for _, a := range Actions {
		if Can(role, a) && CheckScope(ctx, workspaceID, a) == nil {
			out = append(out, string(a))
		}
	}
	return out
}

// ForAgents limits the request's grant for a call through /mcp: the
// capability group manage is never available there (M6). Without a grant it
// changes nothing.
func ForAgents(ctx context.Context) context.Context {
	return ctx // M6-A01 replaces this with the real limit.
}

// CheckWrite is CheckScope for a change that no single action of the matrix
// names, such as leaving a workspace: a token needs write access to it.
func CheckWrite(ctx context.Context, workspaceID uuid.UUID) error {
	return CheckScope(ctx, workspaceID, ActionMembersManage)
}
