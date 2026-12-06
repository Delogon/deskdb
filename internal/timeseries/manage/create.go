package manage

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/advisor"
	"github.com/Delogon/deskdb/internal/tables"
)

// IndexReason is the reason the managed index of a series field carries.
const IndexReason = "time series"

// UseAdvisor lets new time series ask for the indexes of their series fields.
func (s *Service) UseAdvisor(a *advisor.Service) { s.advisor = a }

// CreateParentTx creates the partitioned parent of a new time series
// (tables.TimeSeriesHook): range partitions on the id.
func (s *Service) CreateParentTx(ctx context.Context, tx pgx.Tx, t tables.Table, columnsDDL string) error {
	if err := s.engine.CreateParent(ctx, tx, SpecOf(t), columnsDDL); err != nil {
		return fmt.Errorf("timeseries: %w", err)
	}
	return nil
}

// TimeSeriesCreatedTx gives each series field of a new time series a managed
// index on (series field, id), so that the readings of one series in a time
// range are an index range scan. The table is empty, so the index is built in
// the creating transaction, on the parent; every partition gets it.
func (s *Service) TimeSeriesCreatedTx(ctx context.Context, tx pgx.Tx, t tables.Table) error {
	if s.advisor == nil {
		return nil
	}
	all := t.Unrestricted()
	for _, id := range t.Storage.SeriesFieldIDs {
		spec := advisor.IndexSpec{Table: all, Kind: advisor.KindBTree, FieldIDs: []uuid.UUID{id}, WithID: true, Reason: IndexReason}
		if _, err := s.advisor.CreateOnEmptyTx(ctx, tx, spec); err != nil {
			return err
		}
	}
	return nil
}

// TimeSeriesCommitted makes the first partitions of a new time series: from
// one width before now to Premake widths ahead.
func (s *Service) TimeSeriesCommitted(ctx context.Context, t tables.Table) error {
	return s.EnsureAround(ctx, t)
}
