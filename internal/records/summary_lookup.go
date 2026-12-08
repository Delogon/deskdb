package records

// M7-D14: the aggregate API answers from a summary table of the source when
// the summary can give exactly what the source would. Every condition below
// is a reason to read the source instead; none is an error.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/timeseries"
)

// SourceSummary is the Source of an answer that came from a summary table.
const SourceSummary = "summary"

// SummaryRef describes a summary table that is current: nothing waits to be
// computed, and its last refresh did not fail.
type SummaryRef struct {
	TableID uuid.UUID
	Bucket  string
	// Time, Records are fields of the summary table.
	Time, Records uuid.UUID
	// Series maps a series field of the source to the summary's field.
	Series map[uuid.UUID]uuid.UUID
	// Values maps a number field of the source to the summary's fields by
	// aggregate ("min", "max", "sum", "count", "avg", "first", "last").
	Values map[uuid.UUID]map[string]uuid.UUID
}

// SummaryProvider lists the current summaries of a source table.
type SummaryProvider interface {
	CurrentSummaries(ctx context.Context, tx pgx.Tx, sourceID uuid.UUID) ([]SummaryRef, error)
}

// SetSummaries wires the summary module. It is a setter because the summary
// module is built on tables.
func (s *Service) SetSummaries(p SummaryProvider) { s.summaryTables = p }

// summaryFilter copies a filter with the fields of the summary table. ok is
// false when the filter asks for something a summary cannot answer exactly:
// a field it does not keep, or a condition on the time that is not a whole
// bucket boundary ("from" and "before" are; the rest are not).
func summaryFilter(f *api.Filter, ref SummaryRef, timeField uuid.UUID) (*api.Filter, bool) {
	if f == nil {
		return nil, true
	}
	out := *f
	if f.FieldID != nil {
		id := *f.FieldID
		switch dst, ok := ref.Series[id]; {
		case id == timeField:
			s, isString := f.Value.(string)
			t, err := time.Parse(time.RFC3339Nano, s)
			if !isString || err != nil || (f.Operator != string(fieldtypes.OpGte) && f.Operator != string(fieldtypes.OpLt)) ||
				!timeseries.FloorBucket(ref.Bucket, t).Equal(t.UTC()) {
				return nil, false
			}
			out.FieldID = &ref.Time
		case ok:
			out.FieldID = &dst
		default:
			return nil, false
		}
	}
	if len(f.Args) > 0 {
		out.Args = make([]api.Filter, len(f.Args))
		for i := range f.Args {
			a, ok := summaryFilter(&f.Args[i], ref, timeField)
			if !ok {
				return nil, false
			}
			out.Args[i] = *a
		}
	}
	return &out, true
}

// zoneAligned reports whether the bucket starts of a time zone are bucket
// starts of a summary: always in UTC; in a zone whose offsets are whole hours
// (or minutes) for summaries of hours (or minutes).
func zoneAligned(ctx context.Context, tx pgx.Tx, zone, summaryBucket string) bool {
	if zone == "" || strings.EqualFold(zone, "UTC") || zone == "Etc/UTC" {
		return true
	}
	step := map[string]int{"minute": 60, "hour": 3600}[summaryBucket]
	if step == 0 {
		return false
	}
	var ok bool
	err := tx.QueryRow(ctx, `
		SELECT bool_and(mod(extract(epoch FROM ((d AT TIME ZONE $1) - (d AT TIME ZONE 'UTC')))::bigint, $2::bigint) = 0)
		FROM unnest(ARRAY['1975-01-01', '1975-07-01', '2000-01-01', '2000-07-01', '2026-01-01', '2026-07-01']::timestamptz[]) d`,
		zone, step).Scan(&ok)
	return err == nil && ok
}

// summaryLookup answers an aggregate from a summary table of t. It returns
// false, with no error, whenever the summary cannot give the same answer as
// the source: then the caller reads the source.
func (s *Service) summaryLookup(ctx context.Context, tx pgx.Tx, visible tables.Table, spec AggregateSpec,
	groups []tables.Field, kinds, zones []string, metrics []summary, limit int) (AggregateResult, bool, error) {
	var out AggregateResult
	if s.summaryTables == nil || !visible.IsTimeSeries() || spec.Search != "" || visible.Storage.TimeFieldID == nil {
		return out, false, nil
	}
	timeField := *visible.Storage.TimeFieldID
	bi := -1
	for i := range groups {
		if spec.bucketOf(i).Unit != "" {
			bi = i
		}
	}
	if bi < 0 || groups[bi].ID != timeField {
		return out, false, nil
	}
	unit := spec.bucketOf(bi).Unit
	// Nothing personal is read from a summary: those answers keep their rules
	// (small groups, handling) on the source.
	for _, id := range append(append([]uuid.UUID{}, filterFieldIDs(spec.Filter)...), spec.GroupFields...) {
		if f, ok := visible.Field(id); !ok || f.PersonalData || visible.Access.Handling(id) != "" {
			return out, false, nil
		}
	}
	for _, m := range spec.Metrics {
		if m.Operator == MetricCount {
			continue
		}
		if f, ok := visible.Field(m.FieldID); !ok || f.PersonalData || visible.Access.Handling(m.FieldID) != "" || f.Type != fieldtypes.Number {
			return out, false, nil
		}
	}
	refs, err := s.summaryTables.CurrentSummaries(ctx, tx, visible.ID)
	if err != nil || len(refs) == 0 {
		return out, false, err
	}
	for _, ref := range refs {
		got, ok, err := s.summaryFrom(ctx, tx, visible, ref, spec, groups, kinds, zones, metrics, limit, bi, unit)
		if err != nil || ok {
			return got, ok, err
		}
	}
	return out, false, nil
}

func (s *Service) summaryFrom(ctx context.Context, tx pgx.Tx, visible tables.Table, ref SummaryRef, spec AggregateSpec,
	groups []tables.Field, kinds, zones []string, metrics []summary, limit, bi int, unit string) (AggregateResult, bool, error) {
	var out AggregateResult
	if !slices.Contains(timeseries.BucketsInto(ref.Bucket), unit) || !zoneAligned(ctx, tx, zones[bi], ref.Bucket) {
		return out, false, nil
	}
	st, err := s.tables.Load(ctx, ref.TableID)
	if err != nil {
		return out, false, nil
	}
	st = st.Unrestricted()
	column := func(id uuid.UUID) (string, bool) {
		f, ok := st.Field(id)
		if !ok {
			return "", false
		}
		return sqlbuilder.New().Ident(f.PhysicalName).Text(), true
	}
	// Group columns.
	b := sqlbuilder.New()
	var cols []string
	for i, g := range groups {
		var c string
		if i == bi {
			tc, ok := column(ref.Time)
			if !ok {
				return out, false, nil
			}
			c = bucketExpression(b, tc, kinds[i], spec.bucketOf(i), zones[i])
		} else {
			dst, ok := ref.Series[g.ID]
			if !ok {
				return out, false, nil
			}
			if c, ok = column(dst); !ok {
				return out, false, nil
			}
		}
		cols = append(cols, c)
	}
	rec, ok := column(ref.Records)
	if !ok {
		return out, false, nil
	}
	var exprs []string
	for _, m := range metrics {
		var e string
		switch m.op {
		case "count":
			e = "sum(" + rec + ")::text"
		case "sum", "min", "max":
			c, ok := column(ref.Values[m.field.ID][m.op])
			if !ok {
				return out, false, nil
			}
			fn := m.op
			e = fn + "(" + c + ")::text"
		case "average":
			sc, ok1 := column(ref.Values[m.field.ID][timeseriesSum])
			cc, ok2 := column(ref.Values[m.field.ID][timeseriesCount])
			if !ok1 || !ok2 {
				return out, false, nil
			}
			e = "(sum(" + sc + ")::numeric / nullif(sum(" + cc + "), 0))::text"
		default:
			return out, false, nil
		}
		exprs = append(exprs, e)
	}
	filter, ok := summaryFilter(spec.Filter, ref, *visible.Storage.TimeFieldID)
	if !ok {
		return out, false, nil
	}
	collation, err := s.collationFor(ctx, st)
	if err != nil {
		return out, false, err
	}
	b.WithCollation(collation)
	var sel strings.Builder
	sel.WriteString("SELECT ")
	for _, c := range cols {
		sel.WriteString(c + ", ")
	}
	sel.WriteString("sum(" + rec + ")::bigint")
	for _, e := range exprs {
		sel.WriteString(", " + e)
	}
	b.SQL(sel.String()).SQL(" FROM ").QualIdent(st.SchemaName, st.PhysicalName)
	predicates, err := s.viewPredicates(b, st, Query{Filter: filter, collation: collation})
	if err != nil {
		return out, false, nil // a condition the summary table cannot compile: the source can
	}
	if len(predicates) > 0 {
		b.SQL(" WHERE ").SQL(sqlbuilder.And(predicates))
	}
	joined := strings.Join(cols, ", ")
	b.SQL(" GROUP BY " + joined + " ORDER BY " + joined + ", sum(" + rec + ") DESC")
	b.SQL(fmt.Sprintf(" LIMIT %d", limit+1))
	sql, args := b.Build()
	rows, err := tx.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
	if err != nil {
		return out, false, fmt.Errorf("records: aggregate from summary: %w", err)
	}
	defer rows.Close()
	var instants []time.Time
	for rows.Next() {
		group, at, err := s.readAggregate(rows, visible, groups, metrics)
		if err != nil {
			return AggregateResult{}, false, err
		}
		if len(out.Groups) == limit {
			if limit == maxBucketGroups {
				return AggregateResult{}, false, tooManyBuckets(unit)
			}
			out.Truncated = true
			break
		}
		out.Groups = append(out.Groups, group)
		instants = append(instants, at)
	}
	if err := rows.Err(); err != nil {
		return AggregateResult{}, false, err
	}
	rows.Close()
	if len(groups) == 1 && spec.bucketOf(0).Fill && !out.Truncated {
		if out, err = s.fillBuckets(ctx, tx, out, instants, groups[0], kinds[0], unit, zones[0], len(metrics)); err != nil {
			return AggregateResult{}, false, err
		}
	}
	out.Source = SourceSummary
	return out, true, nil
}

const (
	timeseriesSum   = "sum"
	timeseriesCount = "count"
)
