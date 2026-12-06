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
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// Dry run (M6-A02): the real write runs in its transaction, so validation,
// permission and field-rule checks, unique checks and computed values are
// those of the real request by construction, and the transaction is rolled
// back at the end. Everything the write does lives in that transaction:
// history, the outbox (realtime messages, webhook deliveries), jobs
// (automation runs), audit and notification rows. The history entries it
// computed are the answer.

// maxDryRunSample is how many per-record diffs a dry run answers with.
const maxDryRunSample = 20

// DryRunCreate answers what Create would do, and writes nothing.
func (s *Service) DryRunCreate(ctx context.Context, actor auth.Actor, tableID uuid.UUID, inputs []api.RecordInput) (api.DryRunResult, error) {
	// A field the caller may set on create but not see (personal data) is not
	// dry-run: a unique one would answer, without a trace, whether a value
	// exists (M6-A19).
	t, err := s.tables.Get(ctx, actor, tableID, authz.ActionRead)
	if err != nil {
		return api.DryRunResult{}, err
	}
	for _, in := range inputs {
		for key := range in.Values {
			for _, f := range t.HiddenFieldsForCreate() {
				if key == f.ID.String() || key == f.Name {
					return api.DryRunResult{}, kernel.Invalid("A dry run cannot set fields you may not see. Leave them out of the dry run, or create the records for real.")
				}
			}
		}
	}
	return s.dryRun(ctx, actor, tableID, nil, func(ctx context.Context) error {
		_, err := s.createRecords(ctx, actor, tableID, inputs, nil, nil)
		return err
	})
}

// DryRunUpdate answers what Update would do, and writes nothing.
func (s *Service) DryRunUpdate(ctx context.Context, actor auth.Actor, tableID uuid.UUID, patches []api.RecordPatch) (api.DryRunResult, error) {
	ids := make([]uuid.UUID, len(patches))
	for i, p := range patches {
		ids[i] = p.ID
	}
	return s.dryRun(ctx, actor, tableID, ids, func(ctx context.Context) error {
		_, err := s.Update(ctx, actor, tableID, patches)
		return err
	})
}

// DryRunDelete answers what Delete would do, and writes nothing.
func (s *Service) DryRunDelete(ctx context.Context, actor auth.Actor, tableID uuid.UUID, ids []uuid.UUID) (api.DryRunResult, error) {
	return s.dryRun(ctx, actor, tableID, ids, func(ctx context.Context) error {
		_, err := s.Delete(ctx, actor, tableID, ids)
		return err
	})
}

// dryRun runs write as a dry run and builds the answer. existing are the
// records the request names that must exist; the ones that do not are
// problems, because the real write skips them.
func (s *Service) dryRun(ctx context.Context, actor auth.Actor, tableID uuid.UUID, existing []uuid.UUID, write func(context.Context) error) (api.DryRunResult, error) {
	result := api.DryRunResult{Sample: []api.ChangeDiff{}, Problems: []string{}}
	// The dry run is a change of its own that is never written.
	ctx, _ = history.NewChange(ctx, "", tableID)
	ctx, collected := history.WithDryRun(ctx)
	if err := write(ctx); err != nil {
		return result, err
	}
	var sources []diffSource
	for _, item := range collected.Items() {
		e, ok := item.(dryEntry)
		if !ok {
			continue
		}
		sources = append(sources, diffSource{table: e.table, record: e.record, action: e.action, changes: e.changes})
	}
	result.WouldChange = len(sources)
	sample := sources[:min(len(sources), maxDryRunSample)]
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		diffs, err := s.renderDiffs(ctx, tx, actor, sample)
		if err != nil {
			return err
		}
		for _, d := range diffs {
			if d != nil {
				result.Sample = append(result.Sample, *d)
			}
		}
		if len(existing) == 0 {
			return nil
		}
		t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRead)
		if err != nil {
			return err
		}
		missing, err := s.missingRecords(ctx, tx, t, existing)
		if err != nil {
			return err
		}
		for _, id := range missing {
			result.Problems = append(result.Problems, fmt.Sprintf("The record %s does not exist and would be skipped.", id))
		}
		return nil
	})
	return result, err
}

// missingRecords returns the ids that name no record of the table.
func (s *Service) missingRecords(ctx context.Context, tx pgx.Tx, t tables.Table, ids []uuid.UUID) ([]uuid.UUID, error) {
	sql, args := sqlbuilder.New().SQL("SELECT ").SQL(column(t, colID)).
		SQL(" FROM ").QualIdent(t.SchemaName, t.PhysicalName).
		SQL(" WHERE ").SQL(column(t, colID)).SQL(" = ANY(").Param(ids).SQL(")").Build()
	rows, err := tx.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("records: dry run: %w", err)
	}
	present, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("records: dry run: %w", err)
	}
	have := make(map[uuid.UUID]bool, len(present))
	for _, id := range present {
		have[id] = true
	}
	var missing []uuid.UUID
	for _, id := range ids {
		if !have[id] {
			missing = append(missing, id)
		}
	}
	return missing, nil
}
