package tablehealth

import (
	"context"

	"github.com/Delogon/deskdb/internal/tables"
)

// RowEstimate is the catalogue's estimate of a table's records (cached for a
// short while) and its size class, from one read. Large-table mode (M7-D08)
// asks it on every list request: it never counts the table.
func (s *Service) RowEstimate(ctx context.Context, t tables.Table) (rows int64, class SizeClass) {
	rows = s.rowEstimate(ctx, t.ID)
	return rows, s.classFor(t.ID, rows, s.largeRows(ctx))
}
