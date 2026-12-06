package permissions

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
)

// The permission "May see personal data" (docs/PERMISSIONS.md, "Personal
// data"): per member and workspace, and optionally different in one base.
// Owners and admins always have it and cannot be set. New members do not.

type workspaceMemberInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
	UserID      uuid.UUID `path:"userId"`
	Body        api.PersonalDataRequest
}

type memberOutput struct {
	Body api.WorkspaceMember
}

type baseMemberInput struct {
	BaseID uuid.UUID `path:"baseId"`
	UserID uuid.UUID `path:"userId"`
	Body   api.BasePersonalDataRequest
}

func (s *Service) registerPersonal(srv *httpx.Server) {
	p := httpx.APIPrefix
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPut, p+"/workspaces/{workspaceId}/members/{userId}/personal-data", "setMemberPersonalData",
			"Give a member the permission to see personal data in the workspace, or take it away. Owners and admins always have it."),
		auth.Protected(func(ctx context.Context, input *workspaceMemberInput, actor auth.Actor) (*memberOutput, error) {
			out, err := s.SetPersonalData(ctx, actor, input.WorkspaceID, input.UserID, input.Body.PersonalData)
			if err != nil {
				return nil, httpx.Err(err)
			}
			return &memberOutput{Body: out}, nil
		}))
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPut, p+"/bases/{baseId}/members/{userId}/personal-data", "setBaseMemberPersonalData",
			"Say in one base whether a member may see personal data, or let the workspace setting apply again."),
		auth.Protected(func(ctx context.Context, input *baseMemberInput, actor auth.Actor) (*permissionsOutput, error) {
			out, err := s.SetBasePersonalData(ctx, actor, input.BaseID, input.UserID, input.Body.PersonalData)
			if err != nil {
				return nil, httpx.Err(err)
			}
			return &permissionsOutput{Body: out}, nil
		}))
}

// SetPersonalData gives a member the permission to see personal data in the
// workspace, or takes it away.
func (s *Service) SetPersonalData(ctx context.Context, actor auth.Actor, workspaceID, userID uuid.UUID, allowed bool) (api.WorkspaceMember, error) {
	var out api.WorkspaceMember
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := authz.New(tx).Require(ctx, actor.UserID, workspaceID, authz.ActionMembersManage); err != nil {
			return err
		}
		var role authz.Role
		var current bool
		err := tx.QueryRow(ctx, `
			SELECT role, personal_data FROM deskdb.memberships
			WHERE workspace_id = $1 AND user_id = $2 FOR UPDATE`, workspaceID, userID).Scan(&role, &current)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.NotFound("member")
		}
		if err != nil {
			return fmt.Errorf("permissions: read member: %w", err)
		}
		if !role.Restricted() {
			return kernel.Invalid("Owners and admins always may see personal data.")
		}
		if current != allowed {
			if _, err := tx.Exec(ctx, `
				UPDATE deskdb.memberships SET personal_data = $3 WHERE workspace_id = $1 AND user_id = $2`,
				workspaceID, userID, allowed); err != nil {
				return fmt.Errorf("permissions: set personal data: %w", err)
			}
			if err := recordPersonalPermission(ctx, tx, actor, workspaceID, uuid.Nil, userID, allowed); err != nil {
				return err
			}
			if err := outbox.Add(ctx, tx, outbox.Event{
				WorkspaceID: workspaceID, Topic: outbox.TopicWorkspace, Key: workspaceID, Name: outbox.EventWorkspaceChanged,
			}); err != nil {
				return err
			}
		}
		return tx.QueryRow(ctx, `
			SELECT u.id, u.name, u.email, m.role, m.personal_data
			FROM deskdb.memberships m JOIN deskdb.users u ON u.id = m.user_id
			WHERE m.workspace_id = $1 AND m.user_id = $2`, workspaceID, userID).
			Scan(&out.ID, &out.Name, &out.Email, &out.Role, &out.PersonalData)
	})
	return out, err
}

// SetBasePersonalData says in one base whether a member may see personal
// data; nil lets the workspace setting apply again.
func (s *Service) SetBasePersonalData(ctx context.Context, actor auth.Actor, baseID, userID uuid.UUID, allowed *bool) (api.BasePermissions, error) {
	var out api.BasePermissions
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		workspaceID, err := s.authorizeBase(ctx, tx, actor, baseID)
		if err != nil {
			return err
		}
		if err := lock(ctx, tx, baseID); err != nil {
			return err
		}
		var role authz.Role
		err = tx.QueryRow(ctx, `SELECT role FROM deskdb.memberships WHERE workspace_id = $1 AND user_id = $2`,
			workspaceID, userID).Scan(&role)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.NotFound("member")
		}
		if err != nil {
			return fmt.Errorf("permissions: read member: %w", err)
		}
		if !role.Restricted() {
			return kernel.Invalid("Owners and admins always may see personal data.")
		}
		var before *bool
		err = tx.QueryRow(ctx, `SELECT personal_data FROM deskdb.base_roles WHERE base_id = $1 AND user_id = $2`,
			baseID, userID).Scan(&before)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("permissions: read base setting: %w", err)
		}
		if allowed == nil {
			// Without a base role the row has no reason to stay.
			if _, err := tx.Exec(ctx, `
				DELETE FROM deskdb.base_roles WHERE base_id = $1 AND user_id = $2 AND role IS NULL`,
				baseID, userID); err != nil {
				return fmt.Errorf("permissions: clear base setting: %w", err)
			}
			if _, err := tx.Exec(ctx, `
				UPDATE deskdb.base_roles SET personal_data = NULL WHERE base_id = $1 AND user_id = $2`, baseID, userID); err != nil {
				return fmt.Errorf("permissions: clear base setting: %w", err)
			}
		} else if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.base_roles (base_id, workspace_id, user_id, role, personal_data) VALUES ($1, $2, $3, NULL, $4)
			ON CONFLICT (base_id, user_id) DO UPDATE SET personal_data = EXCLUDED.personal_data`,
			baseID, workspaceID, userID, *allowed); err != nil {
			return fmt.Errorf("permissions: set base setting: %w", err)
		}
		if (before != nil || allowed != nil) && (before == nil || allowed == nil || *before != *allowed) {
			granted := allowed != nil && *allowed
			if allowed == nil {
				// Back to the workspace setting: record what that gives.
				if err := tx.QueryRow(ctx, `SELECT personal_data FROM deskdb.memberships WHERE workspace_id = $1 AND user_id = $2`,
					workspaceID, userID).Scan(&granted); err != nil {
					return fmt.Errorf("permissions: read member: %w", err)
				}
			}
			if err := recordPersonalPermission(ctx, tx, actor, workspaceID, baseID, userID, granted); err != nil {
				return err
			}
			if err := outbox.Add(ctx, tx, outbox.Event{
				WorkspaceID: workspaceID, Topic: outbox.TopicBase, Key: baseID, Name: outbox.EventPermissionsChanged,
			}); err != nil {
				return err
			}
		}
		out, err = read(ctx, tx, workspaceID, baseID)
		return err
	})
	return out, err
}

// recordPersonalPermission writes the audit event of a change of the
// permission. baseID is the zero id for the workspace setting.
func recordPersonalPermission(ctx context.Context, tx pgx.Tx, actor auth.Actor, workspaceID, baseID, userID uuid.UUID, granted bool) error {
	action := audit.PersonalPermissionTake
	if granted {
		action = audit.PersonalPermissionGive
	}
	details := map[string]any{}
	if baseID != uuid.Nil {
		details["baseId"] = baseID
	}
	return audit.Add(ctx, tx, audit.Entry{
		WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: action,
		ObjectType: "user", ObjectID: userID.String(),
		IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx), Details: details,
	})
}
