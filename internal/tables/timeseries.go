package tables

// M7-D07: time series tables. What a table of this kind is made of when it is
// created, and what it refuses afterwards (contracts section 1).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/timeseries"
)

// TimeSeriesHook does the work of a time series table that lives outside this
// package: the partitioned parent, its managed indexes and its partitions
// (internal/timeseries). Without one, time series tables cannot be created.
type TimeSeriesHook interface {
	// CreateParentTx creates the partitioned parent of t in tx with the
	// columns of columnsDDL.
	CreateParentTx(ctx context.Context, tx pgx.Tx, t Table, columnsDDL string) error
	// TimeSeriesCreatedTx runs in the creating transaction once the fields
	// exist and the storage is stored: the indexes of the series fields.
	TimeSeriesCreatedTx(ctx context.Context, tx pgx.Tx, t Table) error
	// TimeSeriesCommitted runs after the creating transaction committed: the
	// first partitions. An error leaves the table as it is; the first write
	// makes what it needs.
	TimeSeriesCommitted(ctx context.Context, t Table) error
	// EnsureTx makes the partitions of [from, to] inside tx (a copy of
	// records into a time series created in tx).
	EnsureTx(ctx context.Context, tx pgx.Tx, t Table, from, to time.Time) error
}

// SetStorageHook wires the time series module.
func (s *Service) SetStorageHook(h TimeSeriesHook) { s.storage = h }

// timeSeriesColumnsDDL is systemColumnsDDL without a default id: the id of a
// reading is always made from its time by the write path.
const timeSeriesColumnsDDL = `"id" uuid PRIMARY KEY,
	"created_at" timestamptz NOT NULL DEFAULT now(),
	"created_by" uuid,
	"updated_at" timestamptz NOT NULL DEFAULT now(),
	"updated_by" uuid`

// Partition widths of a time series.
var partitionWidths = []string{"day", "week", "month", "year"}

// IsSeriesType reports a field type a series field may have: text, single
// select, whole number or reference.
func IsSeriesType(f Field) bool {
	switch f.Type {
	case fieldtypes.Text, fieldtypes.SingleSelect, fieldtypes.Reference:
		return true
	case fieldtypes.Number:
		return numberFormat(f.Options) == fieldtypes.FormatInteger
	}
	return false
}

// timeSeriesFields turns the storage asked for at creation into the first
// fields of the table and its storage: the time field (primary, required),
// the series fields, and a number field for the value.
func (s *Service) timeSeriesFields(in api.NewTableStorage) ([]NewField, Storage, error) {
	width := in.PartitionWidth
	if width == "" {
		width = "month"
	}
	valid := false
	for _, w := range partitionWidths {
		valid = valid || w == width
	}
	if !valid {
		return nil, Storage{}, kernel.Invalid("A partition covers a day, a week, a month or a year.")
	}
	timeName := strings.TrimSpace(in.TimeFieldName)
	if timeName == "" {
		timeName = "Time"
	}
	if len(in.SeriesFields) > 8 {
		return nil, Storage{}, kernel.Invalid("A time series has at most 8 series fields.")
	}
	timeID := kernel.NewID()
	fields := []NewField{{ID: timeID, Name: timeName, Type: fieldtypes.DateTime, IsPrimary: true, Required: true}}
	st := Storage{
		Kind: StorageTimeSeries, TimeFieldID: &timeID, SeriesFieldIDs: []uuid.UUID{},
		PartitionWidth: width, HistoryPerRecord: in.HistoryPerRecord, Dedupe: in.Dedupe,
	}
	for _, sf := range in.SeriesFields {
		typ := fieldtypes.ID(sf.Type)
		options := json.RawMessage(`{}`)
		if sf.Options != nil {
			raw, err := json.Marshal(sf.Options)
			if err != nil {
				return nil, Storage{}, kernel.Invalid("The options of a series field are not valid.")
			}
			options = raw
		}
		if typ == fieldtypes.Number {
			// A series is a whole number: a decimal reading is a value, not
			// what the reading is of.
			options = json.RawMessage(`{"format":"integer"}`)
		}
		switch typ {
		case fieldtypes.Text, fieldtypes.SingleSelect, fieldtypes.Number, fieldtypes.Reference:
		default:
			return nil, Storage{}, kernel.Invalid("A series field is text, a single select, a whole number or a reference.")
		}
		id := kernel.NewID()
		fields = append(fields, NewField{ID: id, Name: sf.Name, Type: typ, Options: options})
		st.SeriesFieldIDs = append(st.SeriesFieldIDs, id)
	}
	valueName := "Value"
	for _, f := range fields {
		if strings.EqualFold(strings.TrimSpace(f.Name), valueName) {
			valueName = "Reading"
		}
	}
	fields = append(fields, NewField{ID: kernel.NewID(), Name: valueName, Type: fieldtypes.Number, Options: json.RawMessage(`{"format":"decimal"}`)})
	return fields, st, nil
}

// createParentTx creates the table's own PostgreSQL table: a partitioned
// parent for a time series, a plain table otherwise.
func (s *Service) createParentTx(ctx context.Context, tx pgx.Tx, t Table) error {
	if t.Storage.Kind != StorageTimeSeries {
		return errors.New("tables: only a time series has a partitioned parent")
	}
	if s.storage == nil {
		return kernel.Invalid("Time series tables are not available on this server.")
	}
	return s.storage.CreateParentTx(ctx, tx, t, timeSeriesColumnsDDL)
}

// finishTimeSeriesTx checks the fields of a new time series against its
// storage, stores the storage and runs the hook. t holds its fields.
func (s *Service) finishTimeSeriesTx(ctx context.Context, tx pgx.Tx, t Table) error {
	st := t.Storage
	if st.TimeFieldID == nil {
		return kernel.Invalid("A time series needs a time field.")
	}
	tf, ok := t.Field(*st.TimeFieldID)
	if !ok || tf.Type != fieldtypes.DateTime {
		return kernel.Invalid("The time field of a time series is a date and time field of the table.")
	}
	if !tf.Required {
		if _, err := tx.Exec(ctx, `UPDATE deskdb.fields SET is_required = true WHERE id = $1`, tf.ID); err != nil {
			return fmt.Errorf("tables: time field: %w", err)
		}
	}
	seen := map[uuid.UUID]bool{}
	for _, id := range st.SeriesFieldIDs {
		f, ok := t.Field(id)
		if !ok || seen[id] || id == tf.ID || !IsSeriesType(f) {
			return kernel.Invalid("A series field is text, a single select, a whole number or a reference of the table, named once.")
		}
		seen[id] = true
	}
	for _, f := range t.Fields {
		if err := refuseOnTimeSeries(f.Type, f.Unique); err != nil {
			return err
		}
	}
	if st.SeriesFieldIDs == nil {
		st.SeriesFieldIDs = []uuid.UUID{}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE deskdb.tables SET storage_kind = $2, time_field_id = $3, series_field_ids = $4, partition_width = $5,
			history_per_record = $6, dedupe = $7
		WHERE id = $1`, t.ID, string(st.Kind), st.TimeFieldID, st.SeriesFieldIDs, st.PartitionWidth,
		st.HistoryPerRecord, st.Dedupe); err != nil {
		return fmt.Errorf("tables: store storage: %w", err)
	}
	return s.storage.TimeSeriesCreatedTx(ctx, tx, t)
}

// timeSeriesCommitted runs the hook's work after the commit, ignoring its
// failure: the first write makes the partitions it needs.
func (s *Service) timeSeriesCommitted(ctx context.Context, t Table) {
	if t.IsTimeSeries() && s.storage != nil {
		_ = s.storage.TimeSeriesCommitted(ctx, t)
	}
}

// refuseOnTimeSeries refuses what a time series cannot have, saying what to
// use instead.
func refuseOnTimeSeries(typ fieldtypes.ID, unique bool) error {
	switch typ {
	case fieldtypes.Link:
		return kernel.Invalid("A time series table cannot have link fields. Use a reference field to point at a record of another table.")
	case fieldtypes.Lookup, fieldtypes.Rollup:
		return kernel.Invalid("A time series table cannot have lookup or rollup fields, since it has no links. Use a formula on the record's own values, or a reference field.")
	case fieldtypes.AutoNumber:
		return kernel.Invalid("A time series table cannot have an auto number field. Each reading is numbered by its time; sort by the time field instead.")
	}
	if unique {
		return kernel.Invalid("A field of a time series table cannot require unique values. Turn on one record per time and series (dedupe) for the table instead.")
	}
	return nil
}

// checkNewFieldStorage refuses a new field that the table's storage does not
// allow, and a field that points at a table that cannot be pointed at.
func (s *Service) checkNewFieldStorage(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, t Table, typ fieldtypes.ID, unique bool, options json.RawMessage) error {
	if t.IsTimeSeries() {
		if err := refuseOnTimeSeries(typ, unique); err != nil {
			return err
		}
	}
	switch typ {
	case fieldtypes.Link:
		var cfg api.LinkFieldOptions
		if err := kernel.Unmarshal(options, &cfg); err != nil {
			return nil // validateLinkReferences says what is wrong
		}
		var kind string
		err := q.QueryRow(ctx, `SELECT storage_kind FROM deskdb.tables WHERE id = $1`, cfg.TargetTableID).Scan(&kind)
		if err == nil && kind == string(StorageTimeSeries) {
			return kernel.Invalid("The records of a time series table cannot be linked to. Add a reference field to the time series instead: it points from each reading at a record of this table.")
		}
	case fieldtypes.Reference:
		if !t.IsTimeSeries() && !t.IsSummary() { // M7-D14: a summary keeps the series fields of its source
			return kernel.Invalid("A reference field is only available in time series tables. Use a link field to connect records of standard tables.")
		}
		var cfg fieldtypes.ReferenceOptions
		if err := kernel.Unmarshal(options, &cfg); err != nil || cfg.TableID == uuid.Nil {
			return kernel.Invalid("Choose the table a reference field points at.")
		}
		var baseID uuid.UUID
		var kind string
		var trashed bool
		err := q.QueryRow(ctx, `
			SELECT t.base_id, t.storage_kind, t.deleted_at IS NOT NULL
			FROM deskdb.tables t WHERE t.id = $1`, cfg.TableID).Scan(&baseID, &kind, &trashed)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return kernel.Invalid("The table this field points at does not exist.")
		case err != nil:
			return fmt.Errorf("tables: read referenced table: %w", err)
		case baseID != t.BaseID:
			return kernel.Invalid("A reference field can only point at a table in the same base.")
		case kind != string(StorageStandard):
			return kernel.Invalid("A reference field points at a record of a standard table, not of a time series.")
		case trashed:
			return kernel.Invalid("The table this field points at is in the trash. Restore it first.")
		}
	}
	return nil
}

// checkFieldChangeStorage refuses a change of a field that a time series
// does not allow: the time field keeps its type and stays required, a series
// field keeps a series type, and nothing becomes unique.
func checkFieldChangeStorage(t Table, field Field, changes FieldChanges) error {
	if !t.IsTimeSeries() {
		return nil
	}
	if changes.Unique != nil && *changes.Unique {
		return refuseOnTimeSeries(field.Type, true)
	}
	if isTimeField(t, field.ID) {
		if changes.Type != nil && *changes.Type != field.Type {
			return errTimeFieldFixed
		}
		if changes.Required != nil && !*changes.Required {
			return kernel.Invalid("The time field of a time series table is required on every record.")
		}
	}
	if changes.Type != nil && *changes.Type != field.Type {
		if err := refuseOnTimeSeries(*changes.Type, false); err != nil {
			return err
		}
		for _, id := range t.Storage.SeriesFieldIDs {
			if id == field.ID {
				return kernel.Invalid("A series field of a time series table keeps its type: the records are found by it.")
			}
		}
	}
	return nil
}

var errTimeFieldFixed = kernel.Invalid("The time field of a time series table cannot be converted or deleted: every record's id is made from it. Add another date and time field if you need one.")

// refuseStorageField refuses to convert or delete the time field or a
// series field of a time series.
func refuseStorageField(t Table, fieldID uuid.UUID) error {
	if isTimeField(t, fieldID) {
		return errTimeFieldFixed
	}
	if t.IsTimeSeries() {
		for _, id := range t.Storage.SeriesFieldIDs {
			if id == fieldID {
				return kernel.Invalid("A series field of a time series table cannot be converted or deleted: the records are found by it.")
			}
		}
	}
	return nil
}

func isTimeField(t Table, fieldID uuid.UUID) bool {
	return t.IsTimeSeries() && t.Storage.TimeFieldID != nil && *t.Storage.TimeFieldID == fieldID
}

// IsTimeField reports the time field of a time series.
func (t Table) IsTimeField(fieldID uuid.UUID) bool { return isTimeField(t, fieldID) }

// TimeField returns the time field of a time series, as every field of the
// table, whoever loaded it.
func (t Table) TimeField() (Field, bool) {
	if !t.IsTimeSeries() || t.Storage.TimeFieldID == nil {
		return Field{}, false
	}
	return t.Unrestricted().Field(*t.Storage.TimeFieldID)
}

// storageToAPI is the wire form of a table's storage.
func storageToAPI(st Storage) api.TableStorage {
	out := api.TableStorage{Kind: string(st.Kind)}
	if st.Kind == "" {
		out.Kind = string(StorageStandard)
	}
	if st.Kind == StorageStandard || st.Kind == "" {
		out.HistoryPerRecord = true
		return out
	}
	out.TimeFieldID = st.TimeFieldID
	out.SeriesFieldIDs = st.SeriesFieldIDs
	out.PartitionWidth = st.PartitionWidth
	out.HistoryPerRecord = st.HistoryPerRecord
	out.Dedupe = st.Dedupe
	out.RetentionDays = st.RetentionDays
	out.SummaryOf = st.SummaryOf // M7-D14
	return out
}

// storageComplete reports whether t holds every field its storage names, so
// that the storage can be checked and stored. A template stores some fields
// of a table after the table (references to tables made later).
func storageComplete(t Table) bool {
	if !t.IsTimeSeries() || t.Storage.TimeFieldID == nil {
		return true
	}
	if _, ok := t.Field(*t.Storage.TimeFieldID); !ok {
		return false
	}
	for _, id := range t.Storage.SeriesFieldIDs {
		if _, ok := t.Field(id); !ok {
			return false
		}
	}
	return true
}

// remapStorage is a storage whose field ids are replaced through ids, for a
// copy of a table. A field the copy does not have makes it fail.
func remapStorage(st Storage, fields map[uuid.UUID]uuid.UUID) (Storage, error) {
	if st.Kind != StorageTimeSeries {
		return st, nil
	}
	out := st
	if st.TimeFieldID != nil {
		id, ok := fields[*st.TimeFieldID]
		if !ok {
			return Storage{}, kernel.Invalid("The time field of the time series is missing.")
		}
		out.TimeFieldID = &id
	}
	out.SeriesFieldIDs = make([]uuid.UUID, 0, len(st.SeriesFieldIDs))
	for _, sid := range st.SeriesFieldIDs {
		id, ok := fields[sid]
		if !ok {
			return Storage{}, kernel.Invalid("A series field of the time series is missing.")
		}
		out.SeriesFieldIDs = append(out.SeriesFieldIDs, id)
	}
	out.RetentionDays, out.SummaryOf = nil, nil
	return out, nil
}

// storageFromAPI is the storage a template document describes.
func storageFromAPI(st *api.TableStorage) Storage {
	if st == nil || st.Kind != string(StorageTimeSeries) {
		return standardStorage()
	}
	width := st.PartitionWidth
	if width == "" {
		width = "month"
	}
	return Storage{
		Kind: StorageTimeSeries, TimeFieldID: st.TimeFieldID, SeriesFieldIDs: st.SeriesFieldIDs,
		PartitionWidth: width, HistoryPerRecord: st.HistoryPerRecord, Dedupe: st.Dedupe,
	}
}

// storageFinished reports whether the storage of a table was stored.
func storageFinished(ctx context.Context, tx pgx.Tx, tableID uuid.UUID) bool {
	var kind string
	_ = tx.QueryRow(ctx, `SELECT storage_kind FROM deskdb.tables WHERE id = $1`, tableID).Scan(&kind)
	return kind == string(StorageTimeSeries)
}

// timeOfID is the millisecond of a UUIDv7.
func timeOfID(u uuid.UUID) time.Time { return timeseries.TimeOf(u) }
