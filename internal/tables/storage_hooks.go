package tables

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// M6-A15: objects outside DeskDB's own metadata can depend on the columns
// and tables of a base. The SQL views of read-only SQL for agents
// (internal/sqlaccess) are such objects: PostgreSQL refuses to drop or retype
// a column, or to drop a table, that a view reads. A StorageHook runs in the
// transaction of such a change, before it, so that the module can take its
// objects out of the way; it builds them again when it next needs them.

// StorageHook runs before a column of a base is dropped or changes its type,
// or a table of the base is dropped, in that transaction.
type StorageHook func(ctx context.Context, tx pgx.Tx, baseID uuid.UUID) error

// OnStorageChange adds a hook. Register before the server starts.
func (s *Service) OnStorageChange(h StorageHook) { s.storageHooks = append(s.storageHooks, h) }

// beforeStorageChange runs the hooks for a base.
func (s *Service) beforeStorageChange(ctx context.Context, tx pgx.Tx, baseID uuid.UUID) error {
	for _, h := range s.storageHooks {
		if err := h(ctx, tx, baseID); err != nil {
			return err
		}
	}
	return nil
}
