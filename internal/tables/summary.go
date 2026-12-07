package tables

// M7-D14: summary tables. A table of kind "summary" is made and kept by
// DeskDB (internal/timeseries/manage) from a time-series table: nobody writes
// to it, and its fields are not changed by hand. This file holds what the
// tables package has to know about them: how one is created, the refusal of
// writes, the hooks that tell the summary module when a source table or one of
// its fields goes away, and the removal of a summary's columns.

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
)

type summaryWriterKey struct{}

// WithSummaryWriter marks ctx as the context of the summary module: it may
// change the fields of a summary table and move one to the trash, which
// CheckWritable refuses everyone else.
func WithSummaryWriter(ctx context.Context) context.Context {
	return context.WithValue(ctx, summaryWriterKey{}, true)
}

// isSummaryWriter reports a context made by WithSummaryWriter.
func isSummaryWriter(ctx context.Context) bool {
	v, _ := ctx.Value(summaryWriterKey{}).(bool)
	return v
}

// IsSummary reports whether the table is a summary table.
func (t Table) IsSummary() bool { return t.Storage.Kind == StorageSummary }

// SummaryHook is the summary module as the tables package calls it, in the
// transaction of the change.
type SummaryHook interface {
	// SourceTrashedTx runs when a table is moved to the trash. It refuses
	// while summary tables are made from it.
	SourceTrashedTx(ctx context.Context, tx pgx.Tx, t Table) error
	// SourceFieldTrashedTx runs when a field is moved to the trash: the
	// columns of the summary tables made from it go away.
	SourceFieldTrashedTx(ctx context.Context, tx pgx.Tx, t Table, f Field) error
}

// SetSummaryHook wires the summary module.
func (s *Service) SetSummaryHook(h SummaryHook) { s.summaryHook = h }

func (s *Service) sourceTrashed(ctx context.Context, tx pgx.Tx, t Table) error {
	if s.summaryHook == nil {
		return nil
	}
	return s.summaryHook.SourceTrashedTx(ctx, tx, t)
}

func (s *Service) sourceFieldTrashed(ctx context.Context, tx pgx.Tx, t Table, f Field) error {
	if s.summaryHook == nil {
		return nil
	}
	return s.summaryHook.SourceFieldTrashedTx(ctx, tx, t, f)
}

// CreateSummaryTable makes the table of a summary and its fields in one
// transaction, with the audit entry and the event of any new table. storage
// has kind summary, the time field and the series fields among fields (by
// id) and the source in SummaryOf. after runs in the same transaction once the
// table exists: the summary module stores its definition there.
func (s *Service) CreateSummaryTable(ctx context.Context, actor auth.Actor, baseID uuid.UUID, name string, storage Storage, fields []NewField,
	after func(ctx context.Context, tx pgx.Tx, t Table) error) (Table, error) {
	if storage.Kind != StorageSummary || storage.TimeFieldID == nil || storage.SummaryOf == nil {
		return Table{}, kernel.Invalid("A summary names its source and its time field.")
	}
	var created Table
	_, err := s.createTable(ctx, actor, baseID, name, map[string]any{"summaryOf": storage.SummaryOf.String()},
		func(tx pgx.Tx, tableID, workspaceID uuid.UUID, schemaName string) (Table, error) {
			t, err := s.createTableTx(ctx, tx, tableID, baseID, workspaceID, schemaName, name, fields, true, storage)
			if err != nil {
				return Table{}, err
			}
			if t.Fields, err = loadFields(ctx, tx, t.ID); err != nil {
				return Table{}, err
			}
			series := storage.SeriesFieldIDs
			if series == nil {
				series = []uuid.UUID{}
			}
			if _, err := tx.Exec(ctx, `
				UPDATE deskdb.tables SET storage_kind = 'summary', time_field_id = $2, series_field_ids = $3, summary_of = $4
				WHERE id = $1`, t.ID, storage.TimeFieldID, series, storage.SummaryOf); err != nil {
				return Table{}, fmt.Errorf("tables: store summary storage: %w", err)
			}
			if after != nil {
				if err := after(ctx, tx, t); err != nil {
					return Table{}, err
				}
			}
			created = t
			return t, nil
		})
	if err != nil {
		return Table{}, err
	}
	return s.Load(ctx, created.ID)
}

// TrashSummaryTable moves a summary table to the trash, as the summary module
// does when a person deletes a summary.
func (s *Service) TrashSummaryTable(ctx context.Context, actor auth.Actor, tableID uuid.UUID) error {
	return s.Trash(WithSummaryWriter(ctx), actor, tableID)
}

// RemoveSummaryFieldsTx drops columns of a summary table for good: the table
// is derived data, so they need no trash entry. The summary module calls it
// in the transaction that removes them from its definition.
func (s *Service) RemoveSummaryFieldsTx(ctx context.Context, tx pgx.Tx, t Table, fieldIDs []uuid.UUID) error {
	if !t.IsSummary() {
		return kernel.Invalid("Only the columns of a summary table are removed this way.")
	}
	for _, id := range fieldIDs {
		f, ok := t.Unrestricted().Field(id)
		if !ok {
			continue
		}
		if f.PhysicalName != "" && !isSystemColumn(f.PhysicalName) {
			if err := s.beforeStorageChange(ctx, tx, t.BaseID); err != nil {
				return err
			}
			stmt := sqlbuilder.New().SQL("ALTER TABLE ").QualIdent(t.SchemaName, t.PhysicalName).
				SQL(" DROP COLUMN ").Ident(f.PhysicalName).Text()
			if err := db.ExecAsBases(ctx, tx, stmt); err != nil {
				return fmt.Errorf("tables: drop summary column: %w", err)
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.fields WHERE id = $1`, id); err != nil {
			return fmt.Errorf("tables: remove summary field: %w", err)
		}
	}
	if err := outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: t.WorkspaceID, Topic: outbox.TopicTable, Key: t.ID, Name: outbox.EventSchemaChanged,
	}); err != nil {
		return err
	}
	return outbox.InvalidateTableData(ctx, tx, t.WorkspaceID, t.BaseID, t.ID)
}

// summaryRefusal is the refusal of a write to a summary table.
func summaryRefusal() error {
	return kernel.Conflict("This is a summary table: DeskDB keeps it current from its source table, so its records and fields cannot be changed. " +
		"Change the source or delete the summary instead.")
}
