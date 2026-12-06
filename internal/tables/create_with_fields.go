package tables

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

// CreateWithFields adds a table to a base with the given fields instead of
// the fields a new table starts with (M6-A16). Table and fields are made in
// one transaction: if one field is refused, no table exists afterwards. The
// first field must be marked IsPrimary by the caller. It checks the same
// right as Create, and every field goes through the same rules as AddField.
func (s *Service) CreateWithFields(ctx context.Context, actor auth.Actor, baseID uuid.UUID, rawName string, fields []NewField) (api.Table, error) {
	if len(fields) == 0 {
		return api.Table{}, kernel.Invalid("A table needs at least one field.")
	}
	var out Table
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			schemaName  string
			workspaceID uuid.UUID
		)
		err := tx.QueryRow(ctx,
			`SELECT workspace_id, schema_name FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL`, baseID).
			Scan(&workspaceID, &schemaName)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.NotFound("base")
		}
		if err != nil {
			return fmt.Errorf("tables: read base: %w", err)
		}
		if _, err := s.authorizeBase(ctx, tx, actor, workspaceID, baseID, authz.ActionSchemaEdit, true); err != nil {
			return err
		}
		tableID := kernel.NewID()
		out, err = s.createWithFieldsTx(ctx, tx, tableID, baseID, workspaceID, schemaName, rawName, fields)
		if err != nil {
			return err
		}
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: audit.TableCreate,
			ObjectType: "table", ObjectID: tableID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{"name": rawName, "baseId": baseID.String(), "fields": len(fields)},
		}); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: workspaceID, Topic: outbox.TopicBase, Key: baseID, Name: outbox.EventBaseChanged,
		})
	})
	if err != nil {
		return api.Table{}, err
	}
	return s.fullAPI(ctx, out, actor.UserID)
}
