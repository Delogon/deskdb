package records

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// CheckValues validates the values of one record as a create or update would,
// without writing anything: every key a field of the table that can be set,
// every value valid for its field. Collaborators are not checked for
// membership, which a write does.
func (s *Service) CheckValues(t tables.Table, values map[string]any) error {
	_, _, _, err := s.prepare(t, values)
	return err
}

// GetMatching returns one record, read as the actor, and whether it matches
// the filter. A nil filter matches every record. The filter is the one saved
// views use and is compiled the same way.
func (s *Service) GetMatching(ctx context.Context, actor auth.Actor, tableID, recordID uuid.UUID, filter *api.Filter) (api.Record, bool, error) {
	var record api.Record
	matches := true
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRead)
		if err != nil {
			return err
		}
		found, err := s.load(ctx, tx, t, []uuid.UUID{recordID})
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return kernel.NotFound("record")
		}
		record = found[0]
		if filter == nil {
			return nil
		}
		b := sqlbuilder.New().SQL("SELECT EXISTS (SELECT 1 FROM ").QualIdent(t.SchemaName, t.PhysicalName).
			SQL(" WHERE ").SQL(column(t, colID)).SQL(" = ").Param(recordID).SQL(" AND ")
		predicate, err := s.filterPredicate(b, t, *filter, 0)
		if err != nil {
			return err
		}
		b.SQL(predicate).SQL(")")
		sql, args := b.Build()
		if err := tx.QueryRow(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...).Scan(&matches); err != nil {
			return fmt.Errorf("records: match filter: %w", err)
		}
		return nil
	})
	if err != nil {
		return api.Record{}, false, err
	}
	return record, matches, nil
}
