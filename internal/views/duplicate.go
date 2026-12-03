package views

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// DuplicateTx copies the views of a table onto a duplicate of it.
//
// It copies the views shared with the workspace and the personal views of the
// user who asks, and nobody else's: a personal view stays as private after the
// copy as it was before. Every copy gets a new id, keeps the kind, name, locked
// flag and owner of its source, and is appended to its own section in order.
//
// The configuration is remapped through ids, field by field. Every reference
// a view can hold is a field id written as a string, wherever it sits, so the
// same walk serves the columns of a grid, filters, sorts, groups, summaries,
// colour rules, cover fields and form settings, and it will serve the
// references a link, lookup, rollup or formula field adds later.
func (s *Service) DuplicateTx(
	ctx context.Context, tx pgx.Tx, sourceTableID, tableID uuid.UUID,
	ids tables.CopyIDs, viewerID uuid.UUID,
) error {
	rows, err := tx.Query(ctx, `
		SELECT `+viewColumns+` FROM deskdb.views
		WHERE table_id = $1 AND deleted_at IS NULL
		  AND (owner_user_id IS NULL OR owner_user_id = $2)
		ORDER BY owner_user_id IS NOT NULL, ordinal, created_at, id`, sourceTableID, viewerID)
	if err != nil {
		return fmt.Errorf("views: duplicate: read views: %w", err)
	}
	sources := make([]view, 0, 4)
	for rows.Next() {
		v, err := scanView(rows)
		if err != nil {
			rows.Close()
			return err
		}
		sources = append(sources, v)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return fmt.Errorf("views: duplicate: read views: %w", err)
	}

	// Each section, shared and personal, numbers its views from zero.
	ordinals := map[uuid.UUID]int{}
	for _, source := range sources {
		section := uuid.Nil
		if source.Owner != nil {
			section = *source.Owner
		}
		config, err := remapConfig(source.Config, ids)
		if err != nil {
			return err
		}
		ordinal := ordinals[section]
		ordinals[section] = ordinal + 1
		_, err = tx.Exec(ctx, `
			INSERT INTO deskdb.views (id, table_id, name, kind, owner_user_id, locked, config, ordinal)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			kernel.NewID(), tableID, source.Name, source.Kind, source.Owner, source.Locked, config, ordinal)
		if err != nil {
			return fmt.Errorf("views: duplicate: insert view: %w", err)
		}
	}
	if len(sources) == 0 {
		// A table without views still needs one to be useful.
		return s.CreateDefaultTx(ctx, tx, tableID)
	}
	return nil
}

// remapConfig rewrites the field ids a saved view configuration refers to.
// A configuration is always an object: none at all becomes an empty one.
// References the copy has no counterpart for are left alone, so a stale one
// does not make the whole view unusable.
func remapConfig(raw json.RawMessage, ids tables.CopyIDs) (json.RawMessage, error) {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "{}" {
		return json.RawMessage("{}"), nil
	}
	remapped, err := ids.Remap(raw)
	if err != nil {
		return nil, fmt.Errorf("views: duplicate: configuration: %w", err)
	}
	return remapped, nil
}
