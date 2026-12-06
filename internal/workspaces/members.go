package workspaces

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
)

// The rules for changing memberships, beyond what the role matrix says:
//
//   - Only an owner may make someone an owner, or change or remove an owner.
//   - A workspace always keeps at least one owner: the last owner can be
//     neither demoted nor removed, and cannot leave.
//
// Every change locks the workspace's memberships, so two requests cannot
// each remove one of the last two owners.

// SetRole changes a member's role.
func (s *Service) SetRole(ctx context.Context, actor auth.Actor, workspaceID, userID uuid.UUID, role authz.Role) (api.WorkspaceMember, error) {
	if !role.Valid() {
		return api.WorkspaceMember{}, kernel.Invalid("Choose owner, admin, editor, commenter or viewer.")
	}
	var out api.WorkspaceMember
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		members, err := lockMembers(ctx, tx, workspaceID)
		if err != nil {
			return err
		}
		me, ok := members[actor.UserID]
		if !ok {
			return kernel.NotFound("workspace")
		}
		if !authz.Visible(ctx, workspaceID) {
			return kernel.NotFound("workspace")
		}
		if !authz.Can(me, authz.ActionMembersManage) {
			return authz.Forbidden()
		}
		if err := authz.CheckScope(ctx, workspaceID, authz.ActionMembersManage); err != nil {
			return err
		}
		if err := checkTwoFactor(ctx, tx, workspaceID); err != nil {
			return err
		}
		current, ok := members[userID]
		if !ok {
			return kernel.NotFound("member")
		}
		if (current == authz.RoleOwner || role == authz.RoleOwner) && me != authz.RoleOwner {
			return kernel.Forbidden("Only an owner can make someone an owner or change an owner's role.")
		}
		if current == role {
			return readMember(ctx, tx, workspaceID, userID, &out)
		}
		if current == authz.RoleOwner && owners(members) == 1 {
			return kernel.Conflict("The workspace needs at least one owner. Make someone else an owner first.")
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.memberships SET role = $3 WHERE workspace_id = $1 AND user_id = $2`,
			workspaceID, userID, role); err != nil {
			return fmt.Errorf("workspaces: change role: %w", err)
		}
		// An admin or owner has every right in every base already. A base
		// role set earlier must not come back when the person is demoted.
		if role == authz.RoleAdmin || role == authz.RoleOwner {
			if _, err := tx.Exec(ctx, `
				DELETE FROM deskdb.base_roles WHERE workspace_id = $1 AND user_id = $2`,
				workspaceID, userID); err != nil {
				return fmt.Errorf("workspaces: clear base roles: %w", err)
			}
		}
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: audit.MemberRoleChange,
			ObjectType: "user", ObjectID: userID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{"from": current, "to": role},
		}); err != nil {
			return err
		}
		if err := announce(ctx, tx, workspaceID); err != nil {
			return err
		}
		return readMember(ctx, tx, workspaceID, userID, &out)
	})
	return out, err
}

// RemoveMember takes a member out of the workspace. Removing oneself is
// leaving, which every member may do.
func (s *Service) RemoveMember(ctx context.Context, actor auth.Actor, workspaceID, userID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		members, err := lockMembers(ctx, tx, workspaceID)
		if err != nil {
			return err
		}
		me, ok := members[actor.UserID]
		if !ok {
			return kernel.NotFound("workspace")
		}
		if !authz.Visible(ctx, workspaceID) {
			return kernel.NotFound("workspace")
		}
		leaving := userID == actor.UserID
		if !leaving && !authz.Can(me, authz.ActionMembersManage) {
			return authz.Forbidden()
		}
		if err := authz.CheckWrite(ctx, workspaceID); err != nil {
			return err
		}
		if !leaving {
			if err := checkTwoFactor(ctx, tx, workspaceID); err != nil {
				return err
			}
		}
		current, ok := members[userID]
		if !ok {
			return kernel.NotFound("member")
		}
		if current == authz.RoleOwner && me != authz.RoleOwner {
			return kernel.Forbidden("Only an owner can remove an owner.")
		}
		if current == authz.RoleOwner && owners(members) == 1 {
			if leaving {
				return kernel.Conflict("You are the last owner. Make someone else an owner before you leave.")
			}
			return kernel.Conflict("The workspace needs at least one owner.")
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM deskdb.memberships WHERE workspace_id = $1 AND user_id = $2`,
			workspaceID, userID); err != nil {
			return fmt.Errorf("workspaces: remove member: %w", err)
		}
		// A connected app that reaches this workspace ends as a whole: the
		// person approved it with this workspace, and approves it again if
		// it is to go on without (M6-A13). Its connection ends when it next
		// refreshes, or at the OAuth sweep.
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.api_tokens SET revoked_at = now()
			WHERE user_id = $1 AND kind = 'oauth' AND revoked_at IS NULL
			  AND grants @> jsonb_build_array(jsonb_build_object('workspaceId', $2::text))`,
			userID, workspaceID.String()); err != nil {
			return fmt.Errorf("workspaces: end connected apps: %w", err)
		}
		// The person's tokens that name this workspace stop working for good,
		// so they do not come back if the person is added again.
		revoked, err := tx.Exec(ctx, `
			UPDATE deskdb.api_tokens t SET
			  grants = (SELECT coalesce(jsonb_agg(g), '[]'::jsonb) FROM jsonb_array_elements(t.grants) g
			            WHERE g->>'workspaceId' <> $2::text),
			  revoked_at = CASE WHEN EXISTS (SELECT 1 FROM jsonb_array_elements(t.grants) g
			                                 WHERE g->>'workspaceId' <> $2::text)
			               THEN NULL ELSE now() END
			WHERE user_id = $1 AND revoked_at IS NULL
			  AND grants @> jsonb_build_array(jsonb_build_object('workspaceId', $2::text))`,
			userID, workspaceID.String())
		if err != nil {
			return fmt.Errorf("workspaces: revoke tokens: %w", err)
		}
		action := audit.MemberRemove
		if leaving {
			action = audit.MemberLeave
		}
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: action,
			ObjectType: "user", ObjectID: userID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{"role": current, "accessRevoked": revoked.RowsAffected()},
		}); err != nil {
			return err
		}
		return announce(ctx, tx, workspaceID)
	})
}

// checkTwoFactor holds a membership change to the workspace's two-factor
// requirement, as Require does for every other action.
func checkTwoFactor(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID) error {
	var required bool
	if err := tx.QueryRow(ctx, `SELECT require_two_factor FROM deskdb.workspaces WHERE id = $1`, workspaceID).
		Scan(&required); err != nil {
		return fmt.Errorf("workspaces: read security: %w", err)
	}
	return authz.CheckTwoFactor(ctx, required)
}

// lockMembers locks and returns every membership of the workspace, by user.
func lockMembers(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID) (map[uuid.UUID]authz.Role, error) {
	rows, err := tx.Query(ctx, `
		SELECT user_id, role FROM deskdb.memberships
		WHERE workspace_id = $1 ORDER BY user_id FOR UPDATE`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("workspaces: lock members: %w", err)
	}
	defer rows.Close()
	out := make(map[uuid.UUID]authz.Role, 8)
	for rows.Next() {
		var id uuid.UUID
		var role authz.Role
		if err := rows.Scan(&id, &role); err != nil {
			return nil, fmt.Errorf("workspaces: lock members: %w", err)
		}
		out[id] = role
	}
	return out, rows.Err()
}

func owners(members map[uuid.UUID]authz.Role) int {
	n := 0
	for _, role := range members {
		if role == authz.RoleOwner {
			n++
		}
	}
	return n
}

func readMember(ctx context.Context, tx pgx.Tx, workspaceID, userID uuid.UUID, out *api.WorkspaceMember) error {
	err := tx.QueryRow(ctx, `
		SELECT u.id, u.name, u.email, m.role, m.personal_data
		FROM deskdb.memberships m JOIN deskdb.users u ON u.id = m.user_id
		WHERE m.workspace_id = $1 AND m.user_id = $2`, workspaceID, userID).
		Scan(&out.ID, &out.Name, &out.Email, &out.Role, &out.PersonalData)
	if errors.Is(err, pgx.ErrNoRows) {
		return kernel.NotFound("member")
	}
	if err != nil {
		return fmt.Errorf("workspaces: read member: %w", err)
	}
	if !authz.Role(out.Role).Restricted() {
		out.PersonalData = true
	}
	return nil
}

// announce tells open clients of the workspace that its members changed, so
// they read their role again.
func announce(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID) error {
	return outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: workspaceID, Topic: outbox.TopicWorkspace, Key: workspaceID,
		Name: outbox.EventWorkspaceChanged,
	})
}
