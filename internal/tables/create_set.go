package tables

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
)

// NewTable describes one table of CreateSetTx. The caller chooses the ids, so
// that what refers to them, such as a link of a later table, can be written
// before the tables exist. The first field is marked IsPrimary. A time series
// names its time and series fields in Storage.
type NewTable struct {
	ID      uuid.UUID
	Name    string
	Fields  []NewField
	Storage Storage
}

// CreateSetTx adds tables to a base inside the caller's transaction, for what
// needs the tables and something that uses them or nothing at all (page
// templates, M8-P13). It checks the same right as Create and records each
// table as Create does. After the commit, call CreatedSet.
func (s *Service) CreateSetTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, baseID uuid.UUID, specs []NewTable) ([]Table, error) {
	var workspaceID uuid.UUID
	var schemaName string
	err := tx.QueryRow(ctx,
		`SELECT workspace_id, schema_name FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL`, baseID).
		Scan(&workspaceID, &schemaName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, kernel.NotFound("base")
	}
	if err != nil {
		return nil, fmt.Errorf("tables: read base: %w", err)
	}
	if _, err := s.authorizeBase(ctx, tx, actor, workspaceID, baseID, authz.ActionSchemaEdit, true); err != nil {
		return nil, err
	}
	if err := lockBase(ctx, tx, baseID); err != nil {
		return nil, err
	}
	out := make([]Table, 0, len(specs))
	for _, spec := range specs {
		storage := spec.Storage
		if storage.Kind == "" {
			storage = standardStorage()
		}
		t, err := s.createTableTx(ctx, tx, spec.ID, baseID, workspaceID, schemaName, spec.Name, spec.Fields, true, storage)
		if err != nil {
			return nil, err
		}
		if err := noteNewTable(ctx, tx, actor, t, t.Name, map[string]any{"fields": len(spec.Fields)}); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// CreatedSet does what follows the commit of CreateSetTx.
func (s *Service) CreatedSet(ctx context.Context, list []Table) {
	for _, t := range list {
		s.timeSeriesCommitted(ctx, t)
	}
}
