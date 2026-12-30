// Package authz answers one question: may this user do this in this workspace?
//
// Every endpoint that touches stored data reaches a workspace in the end, so
// one check covers all of them. The check names an Action, and the role the
// user holds in the workspace either allows it or does not. Anything the
// matrix does not list is refused.
//
// A user who is not a member receives the same answer as for a workspace that
// does not exist (404). A member whose role does not allow the action is told
// so (403): the member can already see the object, so nothing leaks.
package authz

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Role is what a member may do in a workspace. docs/PERMISSIONS.md describes
// each one.
type Role string

const (
	RoleOwner     Role = "owner"
	RoleAdmin     Role = "admin"
	RoleEditor    Role = "editor"
	RoleCommenter Role = "commenter"
	RoleViewer    Role = "viewer"
)

// Roles lists every role, from the most to the least capable.
var Roles = []Role{RoleOwner, RoleAdmin, RoleEditor, RoleCommenter, RoleViewer}

// Valid reports whether r is one of the roles.
func (r Role) Valid() bool {
	for _, known := range Roles {
		if r == known {
			return true
		}
	}
	return false
}

// rank orders the roles: a higher rank may do everything a lower one may.
func (r Role) rank() int {
	switch r {
	case RoleOwner:
		return 5
	case RoleAdmin:
		return 4
	case RoleEditor:
		return 3
	case RoleCommenter:
		return 2
	case RoleViewer:
		return 1
	default:
		return 0
	}
}

// AtLeast reports whether r may do everything min may.
func (r Role) AtLeast(min Role) bool { return r.rank() > 0 && r.rank() >= min.rank() }

// Action is something a member may try to do in a workspace.
type Action string

// The actions. Each endpoint checks exactly one before it reads or changes
// anything; docs/PERMISSIONS.md lists which endpoint checks which.
const (
	// Read anything in the workspace: its name and members, bases, tables,
	// fields, shared views, records, attachments, search and the overview.
	ActionRead Action = "workspace.read"
	// Rename the workspace.
	ActionWorkspaceUpdate Action = "workspace.update"
	// Change another member's role or remove a member.
	ActionMembersManage Action = "members.manage"

	// Create, rename or reorder bases, tables and fields, and import a base
	// template.
	ActionSchemaEdit Action = "schema.edit"
	// Trash bases, tables and fields (M6: split out of schema.edit, so that a
	// token can change a schema without deleting from it).
	ActionSchemaDelete Action = "schema.delete"
	// Create, change, reorder or remove views shared with the workspace,
	// including a form's questions.
	ActionViewEdit Action = "views.edit"
	// Create, change, reorder or remove one's own personal views.
	ActionPersonalViewEdit Action = "views.personal"

	// Create or change records, and upload or remove attachments.
	ActionRecordWrite Action = "records.write"
	// Delete records (M6: split out of records.write, so that a token can
	// write records without deleting them).
	ActionRecordDelete Action = "records.delete"
	// Comment on records.
	ActionComment Action = "comments.write"

	// Publish or revoke a read-only view link or a public form.
	ActionShareManage Action = "share.manage"

	// Create, change, list and remove a base's webhooks, read their delivery
	// log and redeliver.
	ActionWebhooksManage Action = "webhooks.manage"

	// Import a file into a table.
	ActionImport Action = "data.import"
	// Export a table, a view or a base template.
	ActionExport Action = "data.export"

	// List the trash and restore what is in it.
	ActionTrashRestore Action = "trash.restore"
	// Delete something in the trash for good.
	ActionTrashPurge Action = "trash.purge"

	// Change how members must sign in, such as requiring two-factor
	// authentication.
	ActionSecurityManage Action = "security.manage"

	// Create, change, turn on or off, and delete a base's automations, and
	// read their run history.
	ActionAutomationManage Action = "automations.manage"

	// Read and export the workspace audit log.
	ActionAuditRead Action = "audit.read"

	// #84: take, list, restore, fork and delete the snapshots of a base.
	ActionSnapshotsManage Action = "snapshots.manage"

	// PC03: make, list, change the password of and revoke one's own read
	// connections (PostgreSQL logins) to a base.
	ActionPgConnect Action = "pgconn.own"
	// List and revoke every member's read connections, and include personal
	// data in one's own.
	ActionPgConnManage Action = "pgconn.manage"

	// M8: open a page of a base and list its pages. What its blocks show is
	// checked again, block by block.
	ActionPageRead Action = "page.read"
	// Create, change, order and trash pages, and read their versions.
	ActionPageWrite Action = "page.write"
	// Change who sees a page.
	ActionPageAccess Action = "page.access"
)

// minimum is the role matrix: the least capable role that may take each
// action. An action missing from it is allowed to nobody.
var minimum = map[Action]Role{
	ActionRead:             RoleViewer,
	ActionWorkspaceUpdate:  RoleAdmin,
	ActionMembersManage:    RoleAdmin,
	ActionSchemaEdit:       RoleEditor,
	ActionSchemaDelete:     RoleEditor,
	ActionViewEdit:         RoleEditor,
	ActionPersonalViewEdit: RoleViewer,
	ActionRecordWrite:      RoleEditor,
	ActionRecordDelete:     RoleEditor,
	ActionComment:          RoleCommenter,
	ActionShareManage:      RoleAdmin,
	ActionWebhooksManage:   RoleAdmin,
	ActionImport:           RoleEditor,
	ActionExport:           RoleViewer,
	ActionTrashRestore:     RoleEditor,
	ActionTrashPurge:       RoleAdmin,
	ActionSecurityManage:   RoleOwner,
	ActionAutomationManage: RoleEditor,
	ActionAuditRead:        RoleAdmin,
	ActionSnapshotsManage:  RoleAdmin,
	ActionPgConnect:        RoleViewer,
	ActionPgConnManage:     RoleOwner,
	ActionPageRead:         RoleViewer,
	ActionPageWrite:        RoleEditor,
	ActionPageAccess:       RoleEditor,
}

// Actions lists every action, in the order of the matrix in docs/PERMISSIONS.md.
var Actions = []Action{
	ActionRead, ActionWorkspaceUpdate, ActionMembersManage,
	ActionSchemaEdit, ActionSchemaDelete, ActionViewEdit, ActionPersonalViewEdit,
	ActionRecordWrite, ActionRecordDelete, ActionComment, ActionShareManage, ActionWebhooksManage,
	ActionImport, ActionExport, ActionTrashRestore, ActionTrashPurge,
	ActionSecurityManage,
	ActionAutomationManage,
	ActionAuditRead,
	ActionSnapshotsManage, // #84
	ActionPgConnect, ActionPgConnManage,
	ActionPageRead, ActionPageWrite, ActionPageAccess,
}

// Can reports whether a member with the role may take the action. Unknown
// roles and unknown actions are refused.
func Can(role Role, action Action) bool {
	min, ok := minimum[action]
	return ok && role.AtLeast(min)
}

// Capabilities lists the actions the role allows, for a client that shows or
// hides its controls.
func Capabilities(role Role) []string {
	out := make([]string, 0, len(Actions))
	for _, a := range Actions {
		if Can(role, a) {
			out = append(out, string(a))
		}
	}
	return out
}

// Forbidden is the error for a member whose role does not allow an action.
func Forbidden() error {
	return kernel.Forbidden("Your role in this workspace does not allow this.")
}

// Membership is one user's role in one workspace.
type Membership struct {
	WorkspaceID uuid.UUID
	UserID      uuid.UUID
	Role        Role
	// RequireTwoFactor is the workspace's setting, read with the role by
	// Membership. The keys of Members and Roles leave it false.
	RequireTwoFactor bool
	// WorkspaceRole and BaseID are set by MembershipIn: Role is then the
	// member's role in that base, and WorkspaceRole the role in the workspace.
	WorkspaceRole Role
	BaseID        uuid.UUID
	// PersonalData is the member's permission to see personal data (M6-A19):
	// what is stored for the workspace or, after MembershipIn, for the base.
	// Owners and admins always have it. A request made with an API token also
	// needs the token's capability; SeesPersonal answers both.
	PersonalData bool
}

// Can reports whether the member may take the action.
func (m Membership) Can(action Action) bool { return Can(m.Role, action) }

// Service checks membership.
type Service struct {
	q db.Querier
}

// New creates the service.
func New(q db.Querier) *Service { return &Service{q: q} }

// Membership returns the user's membership of the workspace. A user who is
// not a member gets a NotFound, the same as for a workspace that does not exist.
func (s *Service) Membership(ctx context.Context, userID, workspaceID uuid.UUID) (Membership, error) {
	var m Membership
	err := s.q.QueryRow(ctx, `
		SELECT m.workspace_id, m.user_id, m.role, w.require_two_factor, m.personal_data
		FROM deskdb.memberships m
		JOIN deskdb.workspaces w ON w.id = m.workspace_id
		WHERE m.user_id = $1 AND m.workspace_id = $2`, userID, workspaceID).
		Scan(&m.WorkspaceID, &m.UserID, &m.Role, &m.RequireTwoFactor, &m.PersonalData)
	if errors.Is(err, pgx.ErrNoRows) {
		return Membership{}, kernel.NotFound("workspace")
	}
	if err != nil {
		return Membership{}, fmt.Errorf("authz: read membership: %w", err)
	}
	m.PersonalData = m.Role.SeesPersonal(m.PersonalData)
	return m, nil
}

// Require returns the user's membership when its role allows the action. A
// user who is not a member gets a NotFound; a member whose role does not allow
// the action gets a Forbidden.
//
// A request made with an API token is also held to the token's scopes: a
// workspace outside them is not found, and an action the scope does not allow
// is forbidden even when the role allows it.
//
// In a workspace that requires two-factor authentication, a request whose
// session (or token) was not signed in with two factors is forbidden, whatever
// the action (CheckTwoFactor).
func (s *Service) Require(ctx context.Context, userID, workspaceID uuid.UUID, action Action) (Membership, error) {
	if !Visible(ctx, workspaceID) {
		return Membership{}, kernel.NotFound("workspace")
	}
	m, err := s.Membership(ctx, userID, workspaceID)
	if err != nil {
		return Membership{}, err
	}
	if err := CheckTwoFactor(ctx, m.RequireTwoFactor); err != nil {
		return m, err
	}
	if !m.Can(action) {
		return m, Forbidden()
	}
	if err := CheckScope(ctx, workspaceID, action); err != nil {
		return m, err
	}
	return m, nil
}

// Check is Require for a caller that needs only the answer.
func (s *Service) Check(ctx context.Context, userID, workspaceID uuid.UUID, action Action) error {
	_, err := s.Require(ctx, userID, workspaceID, action)
	return err
}

// Members returns which of the given user and workspace pairs are members. One
// query answers many pairs, for a check that is repeated over many objects.
// The Role of each pair is ignored; the keys of the answer carry none.
func (s *Service) Members(ctx context.Context, pairs []Membership) (map[Membership]bool, error) {
	roles, err := s.Roles(ctx, pairs)
	if err != nil {
		return nil, err
	}
	out := make(map[Membership]bool, len(roles))
	for m := range roles {
		out[m] = true
	}
	return out, nil
}

// Roles returns the role of each given user and workspace pair that is a
// membership. The keys carry no Role; a pair that is no membership is absent.
func (s *Service) Roles(ctx context.Context, pairs []Membership) (map[Membership]Role, error) {
	out := make(map[Membership]Role, len(pairs))
	if len(pairs) == 0 {
		return out, nil
	}
	users := make([]uuid.UUID, len(pairs))
	workspaces := make([]uuid.UUID, len(pairs))
	for i, p := range pairs {
		users[i], workspaces[i] = p.UserID, p.WorkspaceID
	}
	rows, err := s.q.Query(ctx, `
		SELECT user_id, workspace_id, role FROM deskdb.memberships
		WHERE (user_id, workspace_id) IN (SELECT * FROM unnest($1::uuid[], $2::uuid[]))`,
		users, workspaces)
	if err != nil {
		return nil, fmt.Errorf("authz: read memberships: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var m Membership
		var role Role
		if err := rows.Scan(&m.UserID, &m.WorkspaceID, &role); err != nil {
			return nil, fmt.Errorf("authz: read memberships: %w", err)
		}
		out[m] = role
	}
	return out, rows.Err()
}
