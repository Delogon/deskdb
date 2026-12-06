package tables

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/kernel"
)

// CreateWithFields adds a table to a base with the given fields instead of
// the fields a new table starts with (M6-A16). Table and fields are made in
// one transaction: if one field is refused, no table exists afterwards. The
// first field must be marked IsPrimary by the caller. It checks the same
// right as Create, and every field goes through the same rules as AddField.
func (s *Service) CreateWithFields(ctx context.Context, actor auth.Actor, baseID uuid.UUID, rawName string, fields []NewField) (api.Table, error) {
	if len(fields) == 0 {
		return api.Table{}, kernel.Invalid("A table needs at least one field.")
	}
	return s.createTable(ctx, actor, baseID, rawName, map[string]any{"fields": len(fields)},
		func(tx pgx.Tx, tableID, workspaceID uuid.UUID, schemaName string) (Table, error) {
			return s.createWithFieldsTx(ctx, tx, tableID, baseID, workspaceID, schemaName, rawName, fields)
		})
}
