package auth

import (
	"context"
	"fmt"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
)

// SessionInfo describes the signed-in user and their workspaces.
func (s *Service) SessionInfoFor(ctx context.Context, actor Actor) (api.SessionInfo, error) {
	workspaces, err := authz.New(s.pool).Workspaces(ctx, actor.UserID)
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
