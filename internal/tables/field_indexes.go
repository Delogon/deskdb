package tables

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// FieldIndexes drops the indexes that DeskDB manages for a field (M7-D02). It
// runs inside the transaction that deletes the field, converts its type or
// swaps its column, before the column changes, so that no managed index is
// left half-valid or listed for a column it no longer covers.
type FieldIndexes interface {
	DropForField(ctx context.Context, tx pgx.Tx, fieldID uuid.UUID) error
}

// SetFieldIndexes wires the managed indexes. Nil: there are none to drop. It
// is a setter because the advisor is built on tables.
func (s *Service) SetFieldIndexes(f FieldIndexes) { s.indexes = f }

func (s *Service) dropFieldIndexes(ctx context.Context, tx pgx.Tx, fieldID uuid.UUID) error {
	if s.indexes == nil {
		return nil
	}
	return s.indexes.DropForField(ctx, tx, fieldID)
}
