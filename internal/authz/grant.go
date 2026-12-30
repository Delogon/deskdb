package authz

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/kernel"
)

// Capability is one of the groups of actions an API token may hold, or the
// extra key personal. docs/PERMISSIONS.md ("Tokens and capabilities") lists
// what each one allows.
type Capability string

const (
	// CapRead allows reading and exporting. Every token has it.
	CapRead Capability = "read"
	// CapRecords allows adding and changing records, comments and imports.
	CapRecords Capability = "records"
	// CapSchema allows creating and changing tables, fields and views.
	CapSchema Capability = "schema"
	// CapDelete allows deleting records and schema and restoring from the trash.
	CapDelete Capability = "delete"
	// CapManage allows every other action the owner's role allows. It is
	// never available through /mcp.
	CapManage Capability = "manage"
	// CapPersonal lets personal data come back in clear (M6-A19 enforces it).
	// No action belongs to it.
	CapPersonal Capability = "personal"
)

// CapabilityKeys lists every key a grant may hold, in the order the token
// screen shows them.
var CapabilityKeys = []Capability{CapRead, CapRecords, CapSchema, CapDelete, CapManage, CapPersonal}

// Valid reports whether c is one of the keys.
func (c Capability) Valid() bool { return slices.Contains(CapabilityKeys, c) }

// groups says which capability group each action belongs to. Every action is
// in exactly one (TestEveryActionHasACapability).
var groups = map[Action]Capability{
	ActionRead:             CapRead,
	ActionExport:           CapRead,
	ActionRecordWrite:      CapRecords,
	ActionComment:          CapRecords,
	ActionImport:           CapRecords,
	ActionPersonalViewEdit: CapRecords,
	ActionSchemaEdit:       CapSchema,
	ActionViewEdit:         CapSchema,
	ActionRecordDelete:     CapDelete,
	ActionSchemaDelete:     CapDelete,
	ActionTrashRestore:     CapDelete,
	ActionWorkspaceUpdate:  CapManage,
	ActionMembersManage:    CapManage,
	ActionShareManage:      CapManage,
	ActionWebhooksManage:   CapManage,
	ActionAutomationManage: CapManage,
	ActionAuditRead:        CapManage,
	ActionSnapshotsManage:  CapManage,
	ActionTrashPurge:       CapManage,
	ActionSecurityManage:   CapManage,
	ActionPgConnect:        CapManage,
	ActionPgConnManage:     CapManage,
	ActionPageRead:         CapRead,
	ActionPageWrite:        CapSchema,
	ActionPageAccess:       CapManage,
}

// GroupOf returns the capability group of an action, or "" for an action that
// has none. A token never passes an action without a group.
func GroupOf(a Action) Capability { return groups[a] }

// Entry is what a token may do in one workspace.
type Entry struct {
	WorkspaceID uuid.UUID
	// Bases limits the token to these bases. Nil means every base of the
	// workspace, also the ones made later.
	Bases        map[uuid.UUID]bool
	Capabilities map[Capability]bool
}

// Has reports whether the entry holds the capability.
func (e *Entry) Has(c Capability) bool { return e != nil && e.Capabilities[c] }

// Limited reports whether the entry reaches only some bases.
func (e *Entry) Limited() bool { return e != nil && e.Bases != nil }

// Covers reports whether the entry reaches the base.
func (e *Entry) Covers(baseID uuid.UUID) bool { return e != nil && (e.Bases == nil || e.Bases[baseID]) }

// Grant limits a request made with an API token. A request with a session
// carries no grant, and its user's role alone decides.
//
// A token never adds a right. Every check takes the role the owner holds
// right now and the token's entry for the workspace, and allows only what
// both allow; so removing a member or lowering a role takes effect on the
// member's tokens with the next request.
type Grant struct {
	Entries map[uuid.UUID]*Entry
}

// withoutManage returns a copy of the grant that holds no manage capability.
func (g *Grant) withoutManage() *Grant {
	out := &Grant{Entries: make(map[uuid.UUID]*Entry, len(g.Entries))}
	for id, e := range g.Entries {
		c := &Entry{WorkspaceID: e.WorkspaceID, Bases: e.Bases, Capabilities: make(map[Capability]bool, len(e.Capabilities))}
		for k, v := range e.Capabilities {
			if k != CapManage {
				c.Capabilities[k] = v
			}
		}
		out.Entries[id] = c
	}
	return out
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

// ScopeForbidden is the error for a token whose capabilities do not allow an
// action its owner's role would allow.
func ScopeForbidden() error {
	return kernel.Forbidden("This API token's capabilities do not allow this.")
}

// LimitedToBases is the error for a workspace-level action refused to a token
// that is limited to some bases.
func LimitedToBases() error {
	return kernel.Forbidden("This token is limited to some bases.")
}

// CheckScope refuses a workspace-level action that the request's token does
// not cover. A workspace outside the token is answered as if it did not
// exist. A token limited to some bases covers no workspace-level action at
// all; the few reads that show the workspace itself use CheckShell. A request
// with a session passes. Require already applies it; call it directly only
// where the role is read some other way.
func CheckScope(ctx context.Context, workspaceID uuid.UUID, action Action) error {
	g := GrantFrom(ctx)
	if g == nil {
		return nil
	}
	e := g.Entries[workspaceID]
	if e == nil {
		return kernel.NotFound("workspace")
	}
	if e.Limited() {
		return LimitedToBases()
	}
	if c := GroupOf(action); c == "" || !e.Has(c) {
		return ScopeForbidden()
	}
	return nil
}

// CheckShell is CheckScope for reading the workspace itself: its name and the
// bases the token reaches. It is the one workspace-level action a token that
// is limited to some bases may take.
func CheckShell(ctx context.Context, workspaceID uuid.UUID) error {
	g := GrantFrom(ctx)
	if g == nil {
		return nil
	}
	if e := g.Entries[workspaceID]; !e.Has(CapRead) {
		return kernel.NotFound("workspace")
	}
	return nil
}

// CheckBaseScope refuses an action inside a base that the request's token
// does not cover. A workspace outside the token is not found, and neither is a
// base outside the token's base list.
func CheckBaseScope(ctx context.Context, workspaceID, baseID uuid.UUID, action Action) error {
	g := GrantFrom(ctx)
	if g == nil {
		return nil
	}
	e := g.Entries[workspaceID]
	if e == nil {
		return kernel.NotFound("workspace")
	}
	if !e.Covers(baseID) {
		return kernel.NotFound("base")
	}
	if c := GroupOf(action); c == "" || !e.Has(c) {
		return ScopeForbidden()
	}
	return nil
}

// Visible reports whether the request may see the workspace at all: always
// with a session, and with a token only when one of its entries names it.
func Visible(ctx context.Context, workspaceID uuid.UUID) bool {
	g := GrantFrom(ctx)
	if g == nil {
		return true
	}
	_, found := g.Entries[workspaceID]
	return found
}

// BaseVisible reports whether the request may see the base: always with a
// session, and with a token when its entry for the workspace reaches the base.
// List filters use it.
func BaseVisible(ctx context.Context, workspaceID, baseID uuid.UUID) bool {
	g := GrantFrom(ctx)
	if g == nil {
		return true
	}
	return g.Entries[workspaceID].Covers(baseID)
}

// BaseLimited reports whether the request's token reaches only some bases of
// the workspace.
func BaseLimited(ctx context.Context, workspaceID uuid.UUID) bool {
	g := GrantFrom(ctx)
	return g != nil && g.Entries[workspaceID].Limited()
}

// PersonalData reports whether the request may see personal data in clear as
// far as its token is concerned: always for a session, and for a token only
// when its entry for the workspace holds the capability personal. The
// member's own permission is checked separately (M6-A19).
func PersonalData(ctx context.Context, workspaceID uuid.UUID) bool {
	g := GrantFrom(ctx)
	if g == nil {
		return true
	}
	return g.Entries[workspaceID].Has(CapPersonal)
}

// CapabilitiesIn lists the actions the role allows in the workspace for this
// request: the role's capabilities, limited by the token's entry when there is
// one. A token limited to some bases may only read.
func CapabilitiesIn(ctx context.Context, workspaceID uuid.UUID, role Role) []string {
	out := make([]string, 0, len(Actions))
	for _, a := range Actions {
		if !Can(role, a) {
			continue
		}
		if BaseLimited(ctx, workspaceID) {
			if a == ActionRead && CheckShell(ctx, workspaceID) == nil {
				out = append(out, string(a))
			}
			continue
		}
		if CheckScope(ctx, workspaceID, a) == nil {
			out = append(out, string(a))
		}
	}
	return out
}

// CapabilitiesInBase is CapabilitiesIn for one base: the role there, limited by
// what the token's entry allows in that base.
func CapabilitiesInBase(ctx context.Context, workspaceID, baseID uuid.UUID, role Role) []string {
	out := make([]string, 0, len(Actions))
	for _, a := range Actions {
		if Can(role, a) && CheckBaseScope(ctx, workspaceID, baseID, a) == nil {
			out = append(out, string(a))
		}
	}
	return out
}

// ForAgents limits the request's grant for a call through /mcp: the
// capability group manage is never available there. The stored grant stays as
// it is; the context gets a copy. Without a grant it changes nothing.
func ForAgents(ctx context.Context) context.Context {
	g := GrantFrom(ctx)
	if g == nil {
		return ctx
	}
	return WithGrant(ctx, g.withoutManage())
}

// CheckWrite is CheckScope for a change that no single action of the matrix
// names, such as leaving a workspace: a token needs the manage capability.
func CheckWrite(ctx context.Context, workspaceID uuid.UUID) error {
	return CheckScope(ctx, workspaceID, ActionMembersManage)
}

// RequireShell is Require for reading the workspace itself (its name and the
// bases the token reaches): it is the one check that a token limited to some
// bases passes. Callers must leave out everything else of the workspace for
// such a token (BaseLimited).
func (s *Service) RequireShell(ctx context.Context, userID, workspaceID uuid.UUID) (Membership, error) {
	if err := CheckShell(ctx, workspaceID); err != nil {
		return Membership{}, err
	}
	m, err := s.Membership(ctx, userID, workspaceID)
	if err != nil {
		return Membership{}, err
	}
	if err := CheckTwoFactor(ctx, m.RequireTwoFactor); err != nil {
		return m, err
	}
	return m, nil
}
