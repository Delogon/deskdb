package authz

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/kernel"
)

// Granular permissions narrow the workspace role inside one base. Three
// things may be set by an owner or admin (docs/PERMISSIONS.md, "Granular
// permissions"):
//
//   - a base role: another role for one member in one base;
//   - a table rule: a table hidden from a role;
//   - a field rule: a field a role may only read, or may not see.
//
// Owners and admins are never narrowed. The rules name the three roles below
// them, and a member is held to the rules of the role they have in the base.

// TableAccess is what a role may do with one table, below what the role
// allows anyway.
type TableAccess string

// FieldAccess is what a role may do with one field, below what the role
// allows anyway.
type FieldAccess string

const (
	// TableEdit leaves the table as the role allows. It is never stored.
	TableEdit TableAccess = "edit"
	// TableHide hides the table and everything in it.
	TableHide TableAccess = "hide"

	// FieldEdit leaves the field as the role allows. It is never stored.
	FieldEdit FieldAccess = "edit"
	// FieldReadOnly shows the field but refuses changes to its values.
	FieldReadOnly FieldAccess = "read_only"
	// FieldHide hides the field and everything computed from it.
	FieldHide FieldAccess = "hide"
)

// Valid reports whether a is one of the table access levels.
func (a TableAccess) Valid() bool { return a == TableEdit || a == TableHide }

// Valid reports whether a is one of the field access levels.
func (a FieldAccess) Valid() bool { return a == FieldEdit || a == FieldReadOnly || a == FieldHide }

// RestrictedRoles are the roles that base roles and table and field rules
// apply to, from the most to the least capable.
var RestrictedRoles = []Role{RoleEditor, RoleCommenter, RoleViewer}

// Restricted reports whether table and field rules apply to the role. Owners
// and admins manage the rules and are never held to them.
func (r Role) Restricted() bool {
	return r == RoleEditor || r == RoleCommenter || r == RoleViewer
}

// SeesPersonal says whether a member of this role has the permission to see
// personal data, given the flag stored for them: owners and admins always have
// it (M6-A19).
func (r Role) SeesPersonal(flag bool) bool { return flag || !r.Restricted() }

// RestrictedForbidden is the error for a change to the structure of a table,
// a view or a base that would reach something a rule keeps from the member.
func RestrictedForbidden() error {
	return kernel.Forbidden("Some tables or fields here are hidden from your role or read-only for it, or hold personal data you may not see, so only an owner or admin can change this.")
}

// FieldReadOnlyForbidden is the error for a change to a value of a field the
// member's role may only read.
func FieldReadOnlyForbidden(name string) error {
	return kernel.Forbidden(fmt.Sprintf("Your role may only read the field \"%s\".", name))
}

// Structural reports whether the action changes the structure of a base or
// how the whole workspace sees it: its tables and fields, shared views, pages
// and share links. While a rule narrows a role in a base, the role may not take
// these actions there, so that nothing it cannot see is changed, copied or
// named back to it.
func Structural(action Action) bool {
	switch action {
	case ActionSchemaEdit, ActionViewEdit, ActionShareManage, ActionPageWrite, ActionPageAccess:
		return true
	default:
		return false
	}
}

// MembershipIn returns the user's membership of the workspace for something
// in the base: the role is the member's base role there, when they have one.
// WorkspaceRole keeps the role in the workspace. A user who is not a member,
// or a workspace outside the request's API token, gets a NotFound.
func (s *Service) MembershipIn(ctx context.Context, userID, workspaceID, baseID uuid.UUID) (Membership, error) {
	if !Visible(ctx, workspaceID) {
		return Membership{}, kernel.NotFound("workspace")
	}
	// A base outside the token's list does not exist for the request.
	if !BaseVisible(ctx, workspaceID, baseID) {
		return Membership{}, kernel.NotFound("base")
	}
	var m Membership
	var baseRole *Role
	var basePersonal *bool
	err := s.q.QueryRow(ctx, `
		SELECT m.workspace_id, m.user_id, m.role, br.role, w.require_two_factor, m.personal_data, br.personal_data
		FROM deskdb.memberships m
		JOIN deskdb.workspaces w ON w.id = m.workspace_id
		LEFT JOIN deskdb.base_roles br
		  ON br.base_id = $3 AND br.workspace_id = m.workspace_id AND br.user_id = m.user_id
		WHERE m.user_id = $1 AND m.workspace_id = $2`, userID, workspaceID, baseID).
		Scan(&m.WorkspaceID, &m.UserID, &m.Role, &baseRole, &m.RequireTwoFactor, &m.PersonalData, &basePersonal)
	if errors.Is(err, pgx.ErrNoRows) {
		return Membership{}, kernel.NotFound("workspace")
	}
	if err != nil {
		return Membership{}, fmt.Errorf("authz: read membership: %w", err)
	}
	// The workspace's two-factor requirement holds in every base.
	if err := CheckTwoFactor(ctx, m.RequireTwoFactor); err != nil {
		return Membership{}, err
	}
	m.inBase(baseID, baseRole, basePersonal)
	return m, nil
}

// Allow refuses an action the member's role, or the request's API token,
// does not allow.
func (m Membership) Allow(ctx context.Context, action Action) error {
	if !m.Can(action) {
		return Forbidden()
	}
	if m.BaseID != uuid.Nil {
		return CheckBaseScope(ctx, m.WorkspaceID, m.BaseID, action)
	}
	return CheckScope(ctx, m.WorkspaceID, action)
}

// RequireIn is Require for something inside a base: the member's base role
// there takes the place of the workspace role.
func (s *Service) RequireIn(ctx context.Context, userID, workspaceID, baseID uuid.UUID, action Action) (Membership, error) {
	m, err := s.MembershipIn(ctx, userID, workspaceID, baseID)
	if err != nil {
		return Membership{}, err
	}
	return m, m.Allow(ctx, action)
}

// CheckIn is RequireIn for a caller that needs only the answer.
func (s *Service) CheckIn(ctx context.Context, userID, workspaceID, baseID uuid.UUID, action Action) error {
	_, err := s.RequireIn(ctx, userID, workspaceID, baseID, action)
	return err
}

// Rules are the table and field rules of one base for one role. Tables and
// fields without a rule are absent. Fields lists rules of fields in the trash
// too; the caller decides what is live.
type Rules struct {
	Tables map[uuid.UUID]TableAccess
	Fields map[uuid.UUID]FieldAccess
	// FieldTables names the table of each field in Fields.
	FieldTables map[uuid.UUID]uuid.UUID
}

// Empty reports whether no rule narrows the role in the base.
func (r Rules) Empty() bool { return len(r.Tables) == 0 && len(r.Fields) == 0 }

// RulesIn reads the rules of one base for one role. A role the rules do not
// apply to has none.
func (s *Service) RulesIn(ctx context.Context, baseID uuid.UUID, role Role) (Rules, error) {
	out := Rules{
		Tables: map[uuid.UUID]TableAccess{}, Fields: map[uuid.UUID]FieldAccess{},
		FieldTables: map[uuid.UUID]uuid.UUID{},
	}
	if !role.Restricted() {
		return out, nil
	}
	rows, err := s.q.Query(ctx, `
		SELECT ta.table_id, NULL::uuid, ta.access
		FROM deskdb.table_access ta JOIN deskdb.tables t ON t.id = ta.table_id
		WHERE t.base_id = $1 AND ta.role = $2
		UNION ALL
		SELECT f.table_id, fa.field_id, fa.access
		FROM deskdb.field_access fa
		JOIN deskdb.fields f ON f.id = fa.field_id
		JOIN deskdb.tables t ON t.id = f.table_id
		WHERE t.base_id = $1 AND fa.role = $2`, baseID, string(role))
	if err != nil {
		return out, fmt.Errorf("authz: read rules: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var tableID uuid.UUID
		var fieldID *uuid.UUID
		var access string
		if err := rows.Scan(&tableID, &fieldID, &access); err != nil {
			return out, fmt.Errorf("authz: read rules: %w", err)
		}
		if fieldID == nil {
			out.Tables[tableID] = TableAccess(access)
			continue
		}
		out.Fields[*fieldID] = FieldAccess(access)
		out.FieldTables[*fieldID] = tableID
	}
	return out, rows.Err()
}

// inBase turns a workspace membership into the membership for something in the
// base, given the member's base role and personal-data flag when they have
// them.
func (m *Membership) inBase(baseID uuid.UUID, baseRole *Role, basePersonal *bool) {
	m.WorkspaceRole = m.Role
	m.BaseID = baseID
	// A base role replaces only a restricted workspace role. A member who was
	// made an admin or owner since keeps that role in every base.
	if baseRole != nil && m.Role.Restricted() && baseRole.Restricted() {
		m.Role = *baseRole
	}
	// The permission to see personal data follows the workspace, unless the
	// base says otherwise for a restricted member. Owners and admins always
	// have it.
	if basePersonal != nil && m.WorkspaceRole.Restricted() {
		m.PersonalData = *basePersonal
	}
	m.PersonalData = m.WorkspaceRole.SeesPersonal(m.PersonalData)
}
