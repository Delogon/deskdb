package tables

// The storage kind of a table, and what depends on it: the system columns of
// its PostgreSQL table, how that table is created, and the storage columns of
// deskdb.tables. Every package that creates a table or changes its kind (a
// new table, a duplicate, a conversion) goes through here.

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
)

// StorageKind is how a table keeps its records (M7, contracts.md section 1).
// It is fixed at creation; only a conversion job (M7-D15) changes it.
type StorageKind string

// The storage kinds.
const (
	// StorageStandard is an ordinary table.
	StorageStandard StorageKind = "standard"
	// StorageTimeSeries is a table partitioned by the time of its records,
	// whose ids are made from that time (M7-D07).
	StorageTimeSeries StorageKind = "time_series"
	// StorageSummary is a read-only table that DeskDB maintains from another
	// one (M7-D14).
	StorageSummary StorageKind = "summary"
)

// Storage is a table's storage kind and the settings that go with it. A
// standard table has Kind StorageStandard and nothing else.
type Storage struct {
	Kind StorageKind
	// TimeFieldID is the time field of a time series or summary; it never
	// changes.
	TimeFieldID *uuid.UUID
	// SeriesFieldIDs are what a record of a time series is a reading of.
	SeriesFieldIDs []uuid.UUID
	// PartitionWidth is "day", "week", "month" or "year".
	PartitionWidth string
	// HistoryPerRecord is false by default on a time series.
	HistoryPerRecord bool
	// Dedupe gives one record per time and series (the id is made from both).
	Dedupe bool
	// RetentionDays is nil to keep records forever (M7-D14).
	RetentionDays *int
	// SummaryOf is the source table of a summary (M7-D14).
	SummaryOf *uuid.UUID
}

// standardStorage is the storage of every table until M7-D07 stores others.
func standardStorage() Storage { return Storage{Kind: StorageStandard} }

// IsTimeSeries reports whether the table is a time series.
func (t Table) IsTimeSeries() bool { return t.Storage.Kind == StorageTimeSeries }

// The system columns that every table has, next to its fields.
const (
	ColID        = "id"
	ColCreatedAt = "created_at"
	ColCreatedBy = "created_by"
	ColUpdatedAt = "updated_at"
	ColUpdatedBy = "updated_by"
)

// SystemColumns lists the system columns in the order of the table.
var SystemColumns = []string{ColID, ColCreatedAt, ColCreatedBy, ColUpdatedAt, ColUpdatedBy}

// systemColumnsDDL is the fixed part of a table of the kind. A time series
// has no default id: the id of a reading is always made from its time by the
// write path (and a conversion brings every id).
func systemColumnsDDL(kind StorageKind) string {
	id := `"id" uuid PRIMARY KEY DEFAULT uuidv7()`
	if kind == StorageTimeSeries {
		id = `"id" uuid PRIMARY KEY`
	}
	return id + `,
	"created_at" timestamptz NOT NULL DEFAULT now(),
	"created_by" uuid,
	"updated_at" timestamptz NOT NULL DEFAULT now(),
	"updated_by" uuid`
}

// CreatePhysicalTx creates the PostgreSQL table of t, named t.PhysicalName:
// a partitioned parent for a time series, a plain table otherwise, with the
// system columns of its kind followed by extraColumnsDDL (which may be
// empty). The table belongs to deskdb_bases (M5-S09). It has no touch trigger
// yet: see TouchTriggerSQL.
func (s *Service) CreatePhysicalTx(ctx context.Context, tx pgx.Tx, t Table, extraColumnsDDL string) error {
	ddl := systemColumnsDDL(t.Storage.Kind)
	if extraColumnsDDL != "" {
		ddl += ",\n\t" + extraColumnsDDL
	}
	if t.IsTimeSeries() {
		if s.storage == nil {
			return kernel.Invalid("Time series tables are not available on this server.")
		}
		return s.storage.CreateParentTx(ctx, tx, t, ddl)
	}
	create := sqlbuilder.New().
		SQL("CREATE TABLE ").QualIdent(t.SchemaName, t.PhysicalName).
		SQL(" (" + ddl + ")").Text()
	if err := db.ExecAsBases(ctx, tx, create); err != nil {
		return fmt.Errorf("tables: create table: %w", err)
	}
	return nil
}

// TouchTriggerSQL is the statement that keeps updated_at right for every
// write to a base table, whatever path it takes. A table gets it once its
// rows are in place: a copy of rows is not a change of them.
func TouchTriggerSQL(schemaName, physical string) string {
	return sqlbuilder.New().
		SQL("CREATE TRIGGER touch_updated BEFORE UPDATE ON ").QualIdent(schemaName, physical).
		SQL(" FOR EACH ROW EXECUTE FUNCTION deskdb.touch_updated()").Text()
}

func addTouchTrigger(ctx context.Context, tx pgx.Tx, schemaName, physical string) error {
	if _, err := tx.Exec(ctx, TouchTriggerSQL(schemaName, physical)); err != nil {
		return fmt.Errorf("tables: add trigger: %w", err)
	}
	return nil
}

// StoreStorageTx stores the storage a table is created or converted with:
// every storage column of deskdb.tables (retention is changed later on its
// own, by the retention setting). Only a time series keeps a partition width
// and dedupe, and only a time series may turn off the history of single
// records.
func StoreStorageTx(ctx context.Context, tx pgx.Tx, tableID uuid.UUID, st Storage) error {
	series := st.SeriesFieldIDs
	if series == nil {
		series = []uuid.UUID{}
	}
	var width *string
	history, dedupe := true, false
	if st.Kind == StorageTimeSeries {
		width = &st.PartitionWidth
		history, dedupe = st.HistoryPerRecord, st.Dedupe
	}
	if _, err := tx.Exec(ctx, `
		UPDATE deskdb.tables SET storage_kind = $2, time_field_id = $3, series_field_ids = $4, partition_width = $5,
			history_per_record = $6, dedupe = $7, retention_days = $8, summary_of = $9
		WHERE id = $1`, tableID, string(st.Kind), st.TimeFieldID, series, width,
		history, dedupe, st.RetentionDays, st.SummaryOf); err != nil {
		return fmt.Errorf("tables: store storage: %w", err)
	}
	return nil
}

// storageKindOf reads the stored storage kind of a table.
func storageKindOf(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, tableID uuid.UUID) (StorageKind, error) {
	var kind string
	if err := q.QueryRow(ctx, `SELECT storage_kind FROM deskdb.tables WHERE id = $1`, tableID).Scan(&kind); err != nil {
		return "", err
	}
	return StorageKind(kind), nil
}
