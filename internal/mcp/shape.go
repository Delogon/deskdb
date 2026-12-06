package mcp

// M7-D18: what an agent needs to know about the shape of the data it reads:
// how big a table is, how its records are stored, what its counts mean and
// whether its health has findings. The numbers come from the table health
// service (catalogue statistics, never values) and from the table's own
// settings.

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
)

// sizeOf is the catalogue's estimate of the records of a table and its size
// class. Without a health service every table is small and its size unknown.
func (e *Env) sizeOf(ctx context.Context, t tables.Table) (rows int64, class tablehealth.SizeClass, known bool) {
	if e.Health == nil {
		return 0, tablehealth.Small, false
	}
	rows, class = e.Health.RowEstimate(ctx, t)
	return rows, class, true
}

// aboutRecords says "about 80 million records" for an estimate.
func aboutRecords(n int64) string {
	switch {
	case n >= 10_000_000:
		return fmt.Sprintf("about %d million records", (n+500_000)/1_000_000)
	case n >= 1_000_000:
		return fmt.Sprintf("about %.1f million records", float64(n)/1_000_000)
	case n >= 10_000:
		return fmt.Sprintf("about %d thousand records", (n+500)/1000)
	default:
		return fmt.Sprintf("about %d records", n)
	}
}

// countsOf says which kind of count to expect from a list of the table.
func countsOf(class tablehealth.SizeClass, t tables.Table) string {
	switch {
	case class == tablehealth.Large:
		return fmt.Sprintf("estimate without a filter, at least %d with one (capped); deskdb_aggregate counts exactly", records.CountCap)
	case t.IsTimeSeries():
		return "exact"
	}
	return ""
}

// timeSeriesLine is what an agent needs to read a time series: its time
// field, what a reading is of, and the settings that change how it behaves.
type timeSeriesLine struct {
	TimeField      string   `json:"timeField"`
	SeriesFields   []string `json:"seriesFields,omitempty"`
	RetentionDays  *int     `json:"retentionDays,omitempty"`
	PartitionWidth string   `json:"partitionWidth,omitempty"`
	Dedupe         bool     `json:"dedupe,omitempty"`
	HistoryPerRead bool     `json:"historyPerRecord,omitempty"`
}

// storageLine describes the storage of a time series or summary table.
func storageLine(t tables.Table, full bool, names map[uuid.UUID]string) (*timeSeriesLine, string) {
	st := t.Storage
	switch st.Kind {
	case tables.StorageTimeSeries:
		line := &timeSeriesLine{RetentionDays: st.RetentionDays}
		if f, ok := t.TimeField(); ok {
			line.TimeField = f.Name
		}
		for _, id := range st.SeriesFieldIDs {
			if f, ok := t.Field(id); ok {
				line.SeriesFields = append(line.SeriesFields, f.Name)
			}
		}
		if full {
			line.PartitionWidth, line.Dedupe, line.HistoryPerRead = st.PartitionWidth, st.Dedupe, st.HistoryPerRecord
		}
		return line, ""
	case tables.StorageSummary:
		of := ""
		if st.SummaryOf != nil {
			of = names[*st.SummaryOf]
		}
		// "Current up to" of a summary is the lead's line (M7-D14).
		line := &timeSeriesLine{RetentionDays: st.RetentionDays}
		if f, ok := t.TimeField(); ok {
			line.TimeField = f.Name
		}
		for _, id := range st.SeriesFieldIDs {
			if f, ok := t.Field(id); ok {
				line.SeriesFields = append(line.SeriesFields, f.Name)
			}
		}
		return line, of
	}
	return nil, ""
}

// hierarchyFields names the hierarchy fields of a table.
func hierarchyFields(t tables.Table) []string {
	var out []string
	for _, f := range t.Fields {
		if f.Type == fieldtypes.Link && fieldtypes.IsHierarchy(f.Options) {
			out = append(out, f.Name)
		}
	}
	return out
}

// healthLines counts the findings of every table of a base the caller may
// see, as "2 findings". Details stay in the app: the line only says that
// there is something to look at. A failure to read the health says nothing.
func (e *Env) healthLines(ctx context.Context, baseID uuid.UUID) map[uuid.UUID]string {
	if e.Health == nil {
		return nil
	}
	h, err := e.Health.BaseHealth(ctx, e.Actor, baseID)
	if err != nil {
		return nil
	}
	out := map[uuid.UUID]string{}
	for _, t := range h.Tables {
		n := 0
		for _, f := range t.Findings {
			if !f.Dismissed {
				n++
			}
		}
		switch n {
		case 0:
		case 1:
			out[t.TableID] = "1 finding"
		default:
			out[t.TableID] = fmt.Sprintf("%d findings", n)
		}
	}
	return out
}

// referenceTarget names the table a reference field points at.
func referenceTarget(f tables.Field) (uuid.UUID, bool) {
	if f.Type != fieldtypes.Reference {
		return uuid.Nil, false
	}
	return fieldtypes.ReferenceTarget(f.Options)
}

// conditionOn reports whether a filter has a condition on the field.
func conditionOn(f *api.Filter, id uuid.UUID) bool {
	if f == nil {
		return false
	}
	if f.FieldID != nil && *f.FieldID == id {
		return true
	}
	for i := range f.Args {
		if conditionOn(&f.Args[i], id) {
			return true
		}
	}
	return false
}

// timeSeriesNote is added to a query on a time series that has no condition
// on its time field: the answer is the newest records, and a trend is a
// question for deskdb_aggregate.
func timeSeriesNote(t tables.Table, q records.Query) string {
	if !t.IsTimeSeries() || t.Storage.TimeFieldID == nil || conditionOn(q.Filter, *t.Storage.TimeFieldID) {
		return ""
	}
	name := "the time field"
	if f, ok := t.TimeField(); ok {
		name = "'" + f.Name + "'"
	}
	return fmt.Sprintf("This is a time series and the query has no condition on %s, so the newest records come first. "+
		"Add a time condition (for example %s gte a date) to read a period, or use deskdb_aggregate with a bucket to see a trend.", name, name)
}

// largeNote says what to do on a large table.
func largeNote(rows int64, t tables.Table) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "This table has %s: counts are estimates or capped, so filter before paging", aboutRecords(rows))
	if t.IsTimeSeries() {
		sb.WriteString(" (by time first), or use deskdb_aggregate with a bucket")
	} else {
		sb.WriteString(", or use deskdb_aggregate to count and total")
	}
	sb.WriteString(".")
	return sb.String()
}
