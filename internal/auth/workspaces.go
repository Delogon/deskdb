package auth

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
)

// ListWorkspaces returns the workspaces the user belongs to, by name, as far
// as the request may see them.
func ListWorkspaces(ctx context.Context, pool *pgxpool.Pool, userID uuid.UUID) ([]api.WorkspaceInfo, error) {
	rows, err := pool.Query(ctx, `
		SELECT w.id, w.name, m.role, w.require_two_factor, w.time_zone, m.personal_data
		FROM deskdb.workspaces w
		JOIN deskdb.memberships m ON m.workspace_id = w.id
		WHERE m.user_id = $1
		ORDER BY w.name`, userID)
	if err != nil {
		return nil, fmt.Errorf("auth: list workspaces: %w", err)
	}
	defer rows.Close()

	out := make([]api.WorkspaceInfo, 0, 4)
	for rows.Next() {
		var w api.WorkspaceInfo
		if err := rows.Scan(&w.ID, &w.Name, &w.Role, &w.RequireTwoFactor, &w.TimeZone, &w.PersonalData); err != nil {
			return nil, fmt.Errorf("auth: list workspaces: %w", err)
		}
		// A request with an API token sees only the workspaces its scopes
		// name, and in each only what the scope allows.
		if !authz.Visible(ctx, w.ID) {
			continue
		}
		w.Capabilities = authz.CapabilitiesIn(ctx, w.ID, authz.Role(w.Role))
		// Owners and admins always have the permission (M6-A19).
		w.PersonalData = w.PersonalData || !authz.Role(w.Role).Restricted()
		out = append(out, w)
	}
	return out, rows.Err()
}

// SessionInfo describes the signed-in user and their workspaces.
func (s *Service) SessionInfoFor(ctx context.Context, actor Actor) (api.SessionInfo, error) {
	workspaces, err := ListWorkspaces(ctx, s.pool, actor.UserID)
	if err != nil {
		return api.SessionInfo{}, err
	}
	security, err := s.securityOf(ctx, s.pool, actor)
	if err != nil {
		return api.SessionInfo{}, err
	}
	var locale string
	if err := s.pool.QueryRow(ctx, `SELECT locale FROM deskdb.users WHERE id = $1`, actor.UserID).Scan(&locale); err != nil {
		return api.SessionInfo{}, fmt.Errorf("auth: read locale: %w", err)
	}
	return api.SessionInfo{
		User: api.UserInfo{
			Locale:  locale,
			ID:      actor.UserID,
			Email:   actor.Email,
			Name:    actor.Name,
			IsAdmin: actor.IsAdmin,
		},
		Workspaces: workspaces,
		Security:   security,
	}, nil
}
