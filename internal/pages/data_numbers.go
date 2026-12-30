package pages

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/records"
)

// What the blocks that show numbers need beside Table.Aggregate.

// AggregateAnswer is the body of an aggregation, as the aggregate endpoint
// writes it. AggregateResult.Answer gives it.
type AggregateAnswer = records.AggregateAnswer

// AutoBucket picks the time bucket of an automatic chart, as chart views do.
func AutoBucket(span time.Duration) string { return records.AutoBucket(span) }

// DateGranularity says what a field that the viewer sees holds: "date" for a
// day, "moment" for an instant, "" for anything else.
func (t *Table) DateGranularity(id uuid.UUID) string {
	f, ok := t.t.WithReduced().Field(id)
	if !ok {
		return ""
	}
	return records.DateGranularity(f)
}

// WithinDays is the condition that a date field lies within the days from and
// to, both included and written as 2026-01-31. For a date and time the days
// are those of the workspace's time zone. A field that the viewer does not see
// in clear is not available: a condition on it would be left out, and the
// number would be computed over every day.
func (t *Table) WithinDays(ctx context.Context, fieldID uuid.UUID, from, to string) (*api.Filter, error) {
	f, ok := t.Field(fieldID)
	granularity := t.DateGranularity(fieldID)
	if !ok || f.Reduced != "" || granularity == "" {
		return nil, ErrNotAvailable
	}
	if err := t.read.ready(ctx); err != nil {
		return nil, err
	}
	days := map[string]daySpan{}
	for _, day := range []string{from, to} {
		var start, end time.Time
		err := t.read.tx.QueryRow(ctx,
			`SELECT $1::date::timestamp AT TIME ZONE $2, ($1::date + 1)::timestamp AT TIME ZONE $2`,
			day, t.read.snap.zone).Scan(&start, &end)
		if err != nil {
			return nil, fmt.Errorf("pages: read the days: %w", err)
		}
		days[day] = daySpan{start: start.UTC().Format(time.RFC3339Nano), end: end.UTC().Format(time.RFC3339Nano)}
	}
	condition := api.Filter{Operator: string(fieldtypes.OpEq), FieldID: &fieldID}
	return binder{days: days}.within(condition, dateRange{From: from, To: to}, granularity), nil
}
