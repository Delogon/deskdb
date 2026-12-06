package tables

import "github.com/google/uuid"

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
