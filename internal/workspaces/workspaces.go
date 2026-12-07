// Package workspaces manages workspaces: the container that groups bases and
// the people who may see them.
package workspaces

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/collation"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/naming"
	"github.com/Delogon/deskdb/internal/outbox"
)

// Service manages workspaces.
type Service struct {
	pool   *pgxpool.Pool
	authz  *authz.Service
	limits WorkspaceLimiter
	// collations validates sort locales (M5-S10).
	collations *collation.Resolver
}

// WorkspaceLimiter refuses a new workspace when its owner has reached the
// instance limit (quota.workspaces_per_user). internal/quota implements it.
type WorkspaceLimiter interface {
	CheckNewWorkspace(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error
}

// SetLimiter wires the limit on the workspaces a person owns.
func (s *Service) SetLimiter(l WorkspaceLimiter) { s.limits = l }

// New creates the service.
func New(pool *pgxpool.Pool, authzSvc *authz.Service) *Service {
	return &Service{pool: pool, authz: authzSvc}
}

// Create makes a workspace with the actor as its owner.
func (s *Service) Create(ctx context.Context, actor auth.Actor, rawName string) (api.WorkspaceInfo, error) {
	name, err := naming.Clean(rawName)
	if err != nil {
		return api.WorkspaceInfo{}, err
	}
	id := kernel.NewID()

	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if s.limits != nil {
			if err := s.limits.CheckNewWorkspace(ctx, tx, actor.UserID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO deskdb.workspaces (id, name) VALUES ($1, $2)`, id, name); err != nil {
			return fmt.Errorf("workspaces: create: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO deskdb.memberships (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`,
			id, actor.UserID); err != nil {
			return fmt.Errorf("workspaces: add owner: %w", err)
		}
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &id, ActorID: &actor.UserID, Action: audit.WorkspaceCreate,
			ObjectType: "workspace", ObjectID: id.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
		}); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: id, Topic: outbox.TopicWorkspace, Key: id, Name: outbox.EventWorkspaceChanged,
		})
	})
	if err != nil {
		return api.WorkspaceInfo{}, err
	}
	return api.WorkspaceInfo{ID: id, Name: name, Role: string(authz.RoleOwner), Capabilities: authz.Capabilities(authz.RoleOwner), PersonalData: true, TimeZone: "UTC"}, nil
}

// List returns the workspaces the actor belongs to, by name.
func (s *Service) List(ctx context.Context, actor auth.Actor) ([]api.WorkspaceInfo, error) {
	return auth.ListWorkspaces(ctx, s.pool, actor.UserID)
}

// Members returns the active members of a workspace, ordered by display name.
func (s *Service) Members(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID) ([]api.WorkspaceMember, error) {
	if err := s.authz.Check(ctx, actor.UserID, workspaceID, authz.ActionRead); err != nil {
		return nil, err
	}
	return s.MembersOf(ctx, workspaceID)
}

// MembersOf lists the active members of a workspace without checking who
// asks. A caller that has already authorized a request for something in the
// workspace uses it to name people in values (collaborator fields); the
// members endpoint itself uses Members.
func (s *Service) MembersOf(ctx context.Context, workspaceID uuid.UUID) ([]api.WorkspaceMember, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT u.id, u.name, u.email, m.role, m.personal_data
		FROM deskdb.memberships m
		JOIN deskdb.users u ON u.id = m.user_id
		WHERE m.workspace_id = $1 AND u.disabled_at IS NULL
		ORDER BY lower(u.name), u.id`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("workspaces: list members: %w", err)
	}
	defer rows.Close()

	out := make([]api.WorkspaceMember, 0, 8)
	for rows.Next() {
		var item api.WorkspaceMember
		if err := rows.Scan(&item.ID, &item.Name, &item.Email, &item.Role, &item.PersonalData); err != nil {
			return nil, fmt.Errorf("workspaces: scan member: %w", err)
		}
		if !authz.Role(item.Role).Restricted() {
			item.PersonalData = true
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// Get returns a workspace with the actor's role in it.
func (s *Service) Get(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID) (api.WorkspaceInfo, error) {
	// The workspace shell: a token limited to some bases may read this much.
	m, err := s.authz.RequireShell(ctx, actor.UserID, workspaceID)
	if err != nil {
		return api.WorkspaceInfo{}, err
	}
	var name string
	if err := s.pool.QueryRow(ctx, `SELECT name FROM deskdb.workspaces WHERE id = $1`, workspaceID).Scan(&name); err != nil {
		return api.WorkspaceInfo{}, fmt.Errorf("workspaces: read: %w", err)
	}
	out := s.info(ctx, workspaceID, name, m)
	if authz.BaseLimited(ctx, workspaceID) {
		out.RequireTwoFactor = false
	}
	return out, nil
}

// info describes a workspace to a member.
func (s *Service) info(ctx context.Context, workspaceID uuid.UUID, name string, m authz.Membership) api.WorkspaceInfo {
	var zone string
	if err := s.pool.QueryRow(ctx, `SELECT time_zone FROM deskdb.workspaces WHERE id = $1`, workspaceID).Scan(&zone); err != nil {
		zone = "UTC"
	}
	return api.WorkspaceInfo{TimeZone: zone,
		ID: workspaceID, Name: name, Role: string(m.Role),
		Capabilities:     authz.CapabilitiesIn(ctx, workspaceID, m.Role),
		RequireTwoFactor: m.RequireTwoFactor,
		PersonalData:     m.PersonalData,
	}
}

// UpdateSecurity changes how members must sign in to act in the workspace.
// Only an owner may. An owner who requires two-factor authentication must be
// signed in with it, so the change cannot lock them out.
func (s *Service) UpdateSecurity(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID, in api.WorkspaceSecurity) (api.WorkspaceInfo, error) {
	if err := auth.RequireRecent(actor); err != nil {
		return api.WorkspaceInfo{}, err
	}
	m, err := s.authz.Require(ctx, actor.UserID, workspaceID, authz.ActionSecurityManage)
	if err != nil {
		return api.WorkspaceInfo{}, err
	}
	if twoFactor, marked := authz.TwoFactorFrom(ctx); in.RequireTwoFactor && marked && !twoFactor {
		return api.WorkspaceInfo{}, kernel.Conflict("Sign in with a second factor yourself before you require it of the members. " +
			"Set up an authenticator app or a passkey in your account first.")
	}
	var name string
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var before bool
		if err := tx.QueryRow(ctx, `
			SELECT name, require_two_factor FROM deskdb.workspaces WHERE id = $1 FOR UPDATE`, workspaceID).
			Scan(&name, &before); err != nil {
			return fmt.Errorf("workspaces: read security: %w", err)
		}
		// The setting is recorded even when it does not change: an owner
		// confirmed it, and the log shows who and when.
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.workspaces SET require_two_factor = $2, updated_at = now() WHERE id = $1`,
			workspaceID, in.RequireTwoFactor); err != nil {
			return fmt.Errorf("workspaces: update security: %w", err)
		}
		if err := audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: audit.WorkspaceSecurityUpdate,
			ObjectType: "workspace", ObjectID: workspaceID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{"requireTwoFactor": in.RequireTwoFactor, "changed": before != in.RequireTwoFactor},
		}); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: workspaceID, Topic: outbox.TopicWorkspace, Key: workspaceID,
			Name: outbox.EventWorkspaceChanged,
		})
	})
	if err != nil {
		return api.WorkspaceInfo{}, err
	}
	m.RequireTwoFactor = in.RequireTwoFactor
	return s.info(ctx, workspaceID, name, m), nil
}

// Rename gives a workspace a new name.
func (s *Service) Rename(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID, rawName string) (api.WorkspaceInfo, error) {
	name, err := naming.Clean(rawName)
	if err != nil {
		return api.WorkspaceInfo{}, err
	}
	m, err := s.authz.Require(ctx, actor.UserID, workspaceID, authz.ActionWorkspaceUpdate)
	if err != nil {
		return api.WorkspaceInfo{}, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`UPDATE deskdb.workspaces SET name = $2, updated_at = now() WHERE id = $1`,
			workspaceID, name); err != nil {
			return fmt.Errorf("workspaces: rename: %w", err)
		}
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: audit.WorkspaceRename,
			ObjectType: "workspace", ObjectID: workspaceID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{"name": name},
		}); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: workspaceID, Topic: outbox.TopicWorkspace, Key: workspaceID,
			Name: outbox.EventWorkspaceChanged,
		})
	})
	if err != nil {
		return api.WorkspaceInfo{}, err
	}
	return s.info(ctx, workspaceID, name, m), nil
}
