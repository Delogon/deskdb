package tables

// M7-D15: the conversion of a table replaces its physical table in one
// transaction, so the objects outside DeskDB's metadata that read it (the SQL
// views of M6-A15) must step aside first, as for any other storage change.

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// BeforeStorageChange runs the storage hooks of a base (OnStorageChange) in
// tx, for a module outside this package that replaces or drops a table of the
// base.
func (s *Service) BeforeStorageChange(ctx context.Context, tx pgx.Tx, baseID uuid.UUID) error {
	return s.beforeStorageChange(ctx, tx, baseID)
}
