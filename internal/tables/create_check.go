package tables

import (
	"context"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
)

// CanCreateTimeSeries reports whether actor may add a time-series table to
// the base and this server can make one (M7-D17: the import proposes a time
// series only to someone who could create it). It reads no table data.
func (s *Service) CanCreateTimeSeries(ctx context.Context, actor auth.Actor, baseID uuid.UUID) bool {
	if s.storage == nil {
		return false
	}
	workspaceID := mustWorkspace(ctx, s.pool, baseID)
	if workspaceID == uuid.Nil {
		return false
	}
	_, err := s.authorizeBase(ctx, s.pool, actor, workspaceID, baseID, authz.ActionSchemaEdit, true)
	return err == nil
}
