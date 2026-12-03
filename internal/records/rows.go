package records

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/tables"
)

// RowsTx returns every record of a table inside tx, in the order the pages of
// a query without sorts have, decoded as a query decodes them. It is for a
// module that reads several tables of one base in a transaction and has
// checked access itself, as the template export does. The table is read
// page by page, because a page is bounded, and the whole table is read in
// one snapshot, as the caller's transaction sees it.
func (s *Service) RowsTx(ctx context.Context, tx pgx.Tx, t tables.Table) ([]api.Record, error) {
	var out []api.Record
	cursor := ""
	for {
		page, err := s.PageIn(ctx, tx, t, Query{Limit: maxPage, Cursor: cursor})
		if err != nil {
			return nil, err
		}
		out = append(out, page.Records...)
		if page.NextCursor == "" {
			return out, nil
		}
		cursor = page.NextCursor
	}
}
