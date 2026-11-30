// Package workspaces manages workspaces: the container that groups bases and
// the people who may see them.
package workspaces

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"datenbank/internal/api"
	"datenbank/internal/audit"
	"datenbank/internal/auth"
	"datenbank/internal/authz"
	"datenbank/internal/kernel"
	"datenbank/internal/naming"
	"datenbank/internal/outbox"
)

// Service manages workspaces.
type Service struct {
	pool  *pgxpool.Pool
	authz *authz.Service
}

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
		if _, err := tx.Exec(ctx,
			`INSERT INTO datenbank.workspaces (id, name) VALUES ($1, $2)`, id, name); err != nil {
			return fmt.Errorf("workspaces: create: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO datenbank.memberships (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`,
			id, actor.UserID); err != nil {
			return fmt.Errorf("workspaces: add owner: %w", err)
		}
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &id, ActorID: &actor.UserID, Action: "workspace.create",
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
	return api.WorkspaceInfo{ID: id, Name: name, Role: string(authz.RoleOwner)}, nil
}

// List returns the workspaces the actor belongs to, by name.
func (s *Service) List(ctx context.Context, actor auth.Actor) ([]api.WorkspaceInfo, error) {
	return auth.ListWorkspaces(ctx, s.pool, actor.UserID)
}

// Rename gives a workspace a new name.
func (s *Service) Rename(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID, rawName string) (api.WorkspaceInfo, error) {
	name, err := naming.Clean(rawName)
	if err != nil {
		return api.WorkspaceInfo{}, err
	}
	m, err := s.authz.Membership(ctx, actor.UserID, workspaceID)
	if err != nil {
		return api.WorkspaceInfo{}, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`UPDATE datenbank.workspaces SET name = $2, updated_at = now() WHERE id = $1`,
			workspaceID, name); err != nil {
			return fmt.Errorf("workspaces: rename: %w", err)
		}
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: "workspace.rename",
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
	return api.WorkspaceInfo{ID: workspaceID, Name: name, Role: string(m.Role)}, nil
}
