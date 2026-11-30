// Package authz answers one question: may this user act on this workspace?
//
// Every endpoint that touches stored data reaches a workspace in the end, so
// one check covers all of them. A user who is not a member receives the same
// answer as for a workspace that does not exist.
package authz

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"datenbank/internal/kernel"
)

// Role is what a member may do in a workspace. The first version only creates
// owners; the other roles arrive with milestone M3.
type Role string

const (
	RoleOwner  Role = "owner"
	RoleAdmin  Role = "admin"
	RoleEditor Role = "editor"
	RoleViewer Role = "viewer"
)

// Membership is one user's role in one workspace.
type Membership struct {
	WorkspaceID uuid.UUID
	UserID      uuid.UUID
	Role        Role
}

// Service checks membership.
type Service struct {
	pool *pgxpool.Pool
}

// New creates the service.
func New(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// Membership returns the user's membership of the workspace. A user who is
// not a member gets a NotFound, the same as for a workspace that does not exist.
func (s *Service) Membership(ctx context.Context, userID, workspaceID uuid.UUID) (Membership, error) {
	var m Membership
	err := s.pool.QueryRow(ctx, `
		SELECT workspace_id, user_id, role
		FROM datenbank.memberships
		WHERE user_id = $1 AND workspace_id = $2`, userID, workspaceID).
		Scan(&m.WorkspaceID, &m.UserID, &m.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return Membership{}, kernel.NotFound("workspace")
	}
	if err != nil {
		return Membership{}, fmt.Errorf("authz: read membership: %w", err)
	}
	return m, nil
}

// RequireWorkspace returns an error unless the user is a member of the
// workspace with one of the given roles. No roles means any role.
func (s *Service) RequireWorkspace(ctx context.Context, userID, workspaceID uuid.UUID, roles ...Role) error {
	m, err := s.Membership(ctx, userID, workspaceID)
	if err != nil {
		return err
	}
	if len(roles) == 0 {
		return nil
	}
	for _, r := range roles {
		if m.Role == r {
			return nil
		}
	}
	return kernel.NotFound("workspace")
}

// Members returns which of the given user and workspace pairs are members. One
// query answers many pairs, for a check that is repeated over many objects.
func (s *Service) Members(ctx context.Context, pairs []Membership) (map[Membership]bool, error) {
	out := make(map[Membership]bool, len(pairs))
	if len(pairs) == 0 {
		return out, nil
	}
	users := make([]uuid.UUID, len(pairs))
	workspaces := make([]uuid.UUID, len(pairs))
	for i, p := range pairs {
		users[i], workspaces[i] = p.UserID, p.WorkspaceID
	}
	rows, err := s.pool.Query(ctx, `
		SELECT user_id, workspace_id FROM datenbank.memberships
		WHERE (user_id, workspace_id) IN (SELECT * FROM unnest($1::uuid[], $2::uuid[]))`,
		users, workspaces)
	if err != nil {
		return nil, fmt.Errorf("authz: read memberships: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var m Membership
		if err := rows.Scan(&m.UserID, &m.WorkspaceID); err != nil {
			return nil, fmt.Errorf("authz: read memberships: %w", err)
		}
		out[m] = true
	}
	return out, rows.Err()
}
