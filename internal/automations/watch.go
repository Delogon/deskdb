package automations

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// WatchesTable reports whether an enabled automation is triggered by writes to
// the table. The records module asks before it builds the description of a
// write for OnRecordWrites, which an import of many rows would otherwise build
// for nobody.
func (s *Service) WatchesTable(ctx context.Context, tx pgx.Tx, tableID uuid.UUID) (bool, error) {
	var watched bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.automations WHERE trigger_table_id = $1 AND enabled)`,
		tableID).Scan(&watched)
	return watched, err
}
