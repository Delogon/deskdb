package records

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/tables"
)

// LoadForSystem returns a live table with its fields and those of the given
// records that exist, in the order of ids. It checks nothing about who asks:
// it serves background work such as webhooks, which decide themselves what a
// reader may see.
func (s *Service) LoadForSystem(ctx context.Context, tableID uuid.UUID, ids []uuid.UUID) (tables.Table, []api.Record, error) {
	var t tables.Table
	var out []api.Record
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if t, err = s.tables.LoadWithSchemaLock(ctx, tx, tableID); err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		out, err = s.load(ctx, tx, t, ids)
		return err
	})
	return t, out, err
}
