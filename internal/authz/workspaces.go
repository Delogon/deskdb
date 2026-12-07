package authz

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

// Workspaces returns the workspaces the user belongs to, by name, with their
// role and capabilities, as far as the request may see them: a request with an
// API token sees only the workspaces its grant names, and in each only what
// the grant allows.
func (s *Service) Workspaces(ctx context.Context, userID uuid.UUID) ([]api.WorkspaceInfo, error) {
	rows, err := s.q.Query(ctx, `
		SELECT w.id, w.name, m.role, w.require_two_factor, w.time_zone, m.personal_data
		FROM deskdb.workspaces w
		JOIN deskdb.memberships m ON m.workspace_id = w.id
		WHERE m.user_id = $1
		ORDER BY w.name`, userID)
	if err != nil {
		return nil, fmt.Errorf("authz: list workspaces: %w", err)
	}
	defer rows.Close()

	out := make([]api.WorkspaceInfo, 0, 4)
	for rows.Next() {
		var w api.WorkspaceInfo
		if err := rows.Scan(&w.ID, &w.Name, &w.Role, &w.RequireTwoFactor, &w.TimeZone, &w.PersonalData); err != nil {
			return nil, fmt.Errorf("authz: list workspaces: %w", err)
		}
		if !Visible(ctx, w.ID) {
			continue
		}
		role := Role(w.Role)
		w.Capabilities = CapabilitiesIn(ctx, w.ID, role)
		w.PersonalData = role.SeesPersonal(w.PersonalData)
		out = append(out, w)
	}
	return out, rows.Err()
}
