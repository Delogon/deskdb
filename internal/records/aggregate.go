package records

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// Bounds of an aggregation.
const (
	maxAggregateGroupFields = 2
	maxAggregateMetrics     = 10
	maxAggregateGroups      = 1000
	// maxBucketGroups is the most groups an answer with a time bucket holds.
	// Beyond it the answer is a refusal that names the next coarser bucket.
	maxBucketGroups = 2000
)

// Time buckets of a group-by entry, finest first.
const (
	BucketMinute  = "minute"
	BucketHour    = "hour"
	BucketDay     = "day"
	BucketWeek    = "week"
	BucketMonth   = "month"
	BucketQuarter = "quarter"
	BucketYear    = "year"
)

// bucketUnits lists the buckets finest first; the next entry is the next
// coarser bucket.
var bucketUnits = []string{BucketMinute, BucketHour, BucketDay, BucketWeek, BucketMonth, BucketQuarter, BucketYear}

// bucketInterval is the PostgreSQL interval of one bucket.
var bucketInterval = map[string]string{
	BucketMinute: "1 minute", BucketHour: "1 hour", BucketDay: "1 day", BucketWeek: "1 week",
	BucketMonth: "1 month", BucketQuarter: "3 months", BucketYear: "1 year",
}

// ValidBucket reports whether a name is one of the buckets.
func ValidBucket(unit string) bool {
	_, ok := bucketInterval[unit]
	return ok
}

// DefaultBucketTimeZone is the zone of a workspace that has not set one. A
// bucket that names no time zone uses the workspace's zone (C7).
const DefaultBucketTimeZone = "UTC"

// zoneReader is what WorkspaceTimeZone reads with: a pool or a transaction.
type zoneReader interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// WorkspaceTimeZone is the time zone the workspace's days begin and end in:
// the default of a bucket that names none. A workspace that cannot be read
// gives UTC.
func WorkspaceTimeZone(ctx context.Context, q zoneReader, workspaceID uuid.UUID) string {
	var zone string
	if err := q.QueryRow(ctx, `SELECT time_zone FROM deskdb.workspaces WHERE id = $1`, workspaceID).Scan(&zone); err != nil || zone == "" {
		return DefaultBucketTimeZone
	}
	return zone
}

// GroupBucket turns a date or time group field into buckets: one group per
// minute, hour, day, week (starting Monday), month, quarter or year of the
// time zone. Fill adds the empty buckets between the first and the last
// bucket that holds records, with a count of zero and empty metrics. The
// zero value means the field is grouped by its values.
type GroupBucket struct {
	Unit     string
	TimeZone string
	Fill     bool
}

// Metric operators of an aggregation.
const (
	MetricCount   = "count"
	MetricSum     = "sum"
	MetricAverage = "average"
	MetricMin     = "min"
	MetricMax     = "max"
	// MetricDistinct counts the distinct values of a field (M6-A20): the
	// way to count people in a field that holds pseudonyms.
	MetricDistinct = "distinct"
)

// AggregateMetric is one number computed for every group. Count needs no
// field and counts records; the others read one field. Minimum and maximum
// also work on date fields.
type AggregateMetric struct {
	Operator string
	FieldID  uuid.UUID
}

// AggregateSpec asks for records to be counted or summed in groups of up to
// two fields. Without group fields the whole matching set is one group.
type AggregateSpec struct {
	GroupFields []uuid.UUID
	// Buckets is parallel to GroupFields; a missing or empty entry groups by
	// value. Answers with a bucket are in time order, not biggest first.
	Buckets []GroupBucket
	Metrics []AggregateMetric
	Filter  *api.Filter
	Search  string
	// Limit is the number of groups to return, at most maxAggregateGroups.
	Limit int
}

// AggregateGroup is one group: the values of the group fields, how many
// records it holds, and the metrics in the order they were asked for. A
// metric over no value is nil.
type AggregateGroup struct {
	Values  []any
	Count   int64
	Metrics []any
	// CountHidden is set, with no count and no metrics, for a group below
	// MinGroupSize when a personal field in a reduced form is used (M6-A20).
	CountHidden bool
}

// AggregateResult holds the biggest groups first. Truncated says that more
// groups matched than Limit allowed.
type AggregateResult struct {
	Groups    []AggregateGroup
	Truncated bool
	// Source is "summary" when a summary table answered (M7-D14); empty
	// when the records themselves did.
	Source string
}

// Aggregate groups the matching records by up to two fields and computes
// counts, sums, averages, minima and maxima over the whole matching set. It
// reads only fields the caller can see, like Query.
func (s *Service) Aggregate(ctx context.Context, actor auth.Actor, tableID uuid.UUID, spec AggregateSpec) (AggregateResult, error) {
	var out AggregateResult
	if err := checkAggregateShape(spec); err != nil {
		return out, err
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRead)
		if err != nil {
			return err
		}
		out, err = s.aggregateIn(ctx, tx, t, t, spec)
		return err
	})
	return out, err
}

// AggregateShared aggregates a table that the caller authorized itself, like
// QueryShared, for a published view link. Fields of the groups and metrics
// must be visible in the narrowed table; the view's filter reads the full one.
func (s *Service) AggregateShared(ctx context.Context, tx pgx.Tx, full, visible tables.Table, spec AggregateSpec) (AggregateResult, error) {
	if err := checkAggregateShape(spec); err != nil {
		return AggregateResult{}, err
	}
	return s.aggregateIn(ctx, tx, full, visible, spec)
}

func checkAggregateShape(spec AggregateSpec) error {
	if len(spec.GroupFields) > maxAggregateGroupFields || len(spec.Metrics) > maxAggregateMetrics {
		return kernel.Invalid(fmt.Sprintf("Group by at most %d fields and ask for at most %d metrics.", maxAggregateGroupFields, maxAggregateMetrics))
	}
	if len(spec.Buckets) > len(spec.GroupFields) {
		return kernel.Invalid("Name a bucket only for a group field.")
	}
	return nil
}

// bucketOf returns the bucket of group field i, zero when there is none.
func (spec AggregateSpec) bucketOf(i int) GroupBucket {
	if i < len(spec.Buckets) {
		return spec.Buckets[i]
	}
	return GroupBucket{}
}

// dateGranularity says what a date-like field holds: "date" for a day without
// a time zone, "moment" for an instant, "" for anything else.
func dateGranularity(f tables.Field) string {
	switch f.Type {
	case fieldtypes.Date:
		return "date"
	case fieldtypes.DateTime, fieldtypes.CreatedTime, fieldtypes.LastModifiedTime:
		return "moment"
	}
	switch formulaResultType(f) {
	case "date":
		return "date"
	case "date and time":
		return "moment"
	}
	return ""
}

// bucketExpression wraps a date column into its bucket. The time zone is a
// bound parameter and the unit one of a fixed list, never user text.
func bucketExpression(b *sqlbuilder.Builder, col string, kind string, bk GroupBucket, zone string) string {
	if kind == "date" {
		return "date_trunc('" + bk.Unit + "', (" + col + ")::timestamp)::date"
	}
	return "date_trunc('" + bk.Unit + "', " + col + ", " + b.Placeholder(zone) + ")"
}

// timeZoneKnown asks PostgreSQL whether it knows the zone, which is the same
// database that computes the buckets; it answers with the name's own spelling.
func timeZoneKnown(ctx context.Context, tx pgx.Tx, name string) (string, error) {
	var canonical string
	err := tx.QueryRow(ctx, `SELECT name FROM pg_timezone_names WHERE lower(name) = lower($1) LIMIT 1`, name).Scan(&canonical)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", kernel.Invalid("Unknown time zone '" + name + "'. Use a name such as Europe/Berlin.")
	}
	return canonical, err
}

// coarser names the bucket after unit in the refusal of a too large answer.
func coarserBucket(unit string) string {
	for i, u := range bucketUnits {
		if u == unit && i+1 < len(bucketUnits) {
			return bucketUnits[i+1]
		}
	}
	return ""
}

func tooManyBuckets(unit string) error {
	if next := coarserBucket(unit); next != "" {
		return kernel.Invalid(fmt.Sprintf("More than %d groups: use the bucket '%s' instead of '%s', or narrow the time range with a filter.", maxBucketGroups, next, unit))
	}
	return kernel.Invalid(fmt.Sprintf("More than %d groups: narrow the time range with a filter.", maxBucketGroups))
}

func (s *Service) aggregateIn(ctx context.Context, tx pgx.Tx, t, visible tables.Table, spec AggregateSpec) (AggregateResult, error) {
	var out AggregateResult
	limit := spec.Limit
	if limit <= 0 || limit > maxAggregateGroups {
		limit = maxAggregateGroups
	}
	visible = visible.WithReduced() // M6-A20
	groups := make([]tables.Field, 0, len(spec.GroupFields))
	bucketed := ""
	kinds := make([]string, len(spec.GroupFields))
	zones := make([]string, len(spec.GroupFields))
	for i, id := range spec.GroupFields {
		field, ok := visible.Field(id)
		if !ok || !s.groupable(visible, field) {
			return out, kernel.Invalid("Choose fields that can be grouped.")
		}
		groups = append(groups, field)
		bk := spec.bucketOf(i)
		if bk.Unit == "" {
			if bk.Fill || bk.TimeZone != "" {
				return out, kernel.Invalid("Name a bucket to fill or to set a time zone.")
			}
			continue
		}
		if !ValidBucket(bk.Unit) {
			return out, kernel.Invalid("Choose a bucket: minute, hour, day, week, month, quarter or year.")
		}
		if kinds[i] = dateGranularity(field); kinds[i] == "" {
			return out, kernel.Invalid("A bucket needs a date or date and time field.")
		}
		if kinds[i] == "date" && (bk.Unit == BucketMinute || bk.Unit == BucketHour) {
			return out, kernel.Invalid("A date field holds no time of day: use the bucket day or a coarser one.")
		}
		if bucketed != "" {
			return out, kernel.Invalid("Only one group field can have a bucket.")
		}
		bucketed = bk.Unit
		zones[i] = bk.TimeZone
		if zones[i] == "" {
			zones[i] = WorkspaceTimeZone(ctx, tx, visible.WorkspaceID)
		}
		if kinds[i] == "moment" {
			var err error
			if zones[i], err = timeZoneKnown(ctx, tx, zones[i]); err != nil {
				return out, err
			}
		}
		if bk.Fill && len(spec.GroupFields) != 1 {
			return out, kernel.Invalid("Fill works with one group field. Group by the bucket alone, or fill the gaps where the numbers are used.")
		}
	}
	if uniqueIDs(spec.GroupFields) != len(groups) {
		return out, kernel.Invalid("Choose distinct grouping fields.")
	}
	if bucketed != "" {
		// A bucketed answer is never cut silently: past the cap it is refused,
		// and an explicit smaller limit says so with Truncated.
		cap := maxBucketGroups
		if spec.Limit > 0 && spec.Limit < cap {
			cap = spec.Limit
		}
		limit = cap
	}
	metrics := make([]summary, len(spec.Metrics))
	var err error
	for i, m := range spec.Metrics {
		if metrics[i], err = s.metricSummary(visible, m); err != nil {
			return out, err
		}
	}

	// M7-D14: a summary table of this one that answers exactly does it.
	if got, ok, err := s.summaryLookup(ctx, tx, visible, spec, groups, kinds, zones, metrics, limit); err != nil {
		return out, err
	} else if ok {
		return got, nil
	}

	collation, err := s.collationFor(ctx, t)
	if err != nil {
		return out, err
	}
	b := sqlbuilder.New().WithCollation(collation)
	groupColumns := make([]string, len(groups))
	for i, field := range groups {
		if groupColumns[i], err = fieldExpression(b, visible, field); err != nil {
			return out, err
		}
		if kinds[i] != "" {
			groupColumns[i] = bucketExpression(b, groupColumns[i], kinds[i], spec.bucketOf(i), zones[i])
		}
	}
	b.SQL("SELECT ")
	for _, col := range groupColumns {
		b.SQL(col).SQL(", ")
	}
	b.SQL("count(*)")
	for _, m := range metrics {
		b.SQL(", ")
		if err := s.summaryExpression(b, visible, m); err != nil {
			return out, err
		}
	}
	b.SQL(" FROM ").QualIdent(t.SchemaName, t.PhysicalName)
	predicates, err := s.viewPredicates(b, t, Query{Filter: spec.Filter, Search: spec.Search, collation: collation})
	if err != nil {
		return out, err
	}
	if len(predicates) > 0 {
		b.SQL(" WHERE ").SQL(sqlbuilder.And(predicates))
	}
	if len(groupColumns) > 0 {
		cols := strings.Join(groupColumns, ", ")
		if bucketed != "" {
			b.SQL(" GROUP BY ").SQL(cols).SQL(" ORDER BY ").SQL(cols).SQL(", count(*) DESC")
		} else {
			b.SQL(" GROUP BY ").SQL(cols).SQL(" ORDER BY count(*) DESC, ").SQL(cols)
		}
		b.SQL(fmt.Sprintf(" LIMIT %d", limit+1))
	}
	sql, args := b.Build()
	rows, err := tx.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
	if err != nil {
		return out, fmt.Errorf("records: aggregate: %w", err)
	}
	defer rows.Close()
	var instants []time.Time
	small := smallGroupsHidden(visible, groups, spec.Filter) // M6-A20
	for rows.Next() {
		group, at, err := s.readAggregate(rows, visible, groups, metrics)
		if err != nil {
			return out, err
		}
		if small && group.Count < MinGroupSize {
			group = AggregateGroup{Values: group.Values, CountHidden: true, Metrics: make([]any, len(metrics))}
		}
		if len(out.Groups) == limit {
			if bucketed != "" && limit == maxBucketGroups {
				return AggregateResult{}, tooManyBuckets(bucketed)
			}
			out.Truncated = true
			break
		}
		out.Groups = append(out.Groups, group)
		instants = append(instants, at)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows.Close()
	if bucketed != "" && len(groups) == 1 && spec.bucketOf(0).Fill && !out.Truncated {
		return s.fillBuckets(ctx, tx, out, instants, groups[0], kinds[0], bucketed, zones[0], len(metrics))
	}
	return out, nil
}

// fillBuckets adds the empty buckets between the first and the last bucket
// that holds records. PostgreSQL steps through the series in the bucket's
// time zone, so a day on which the clocks change still has its own length.
func (s *Service) fillBuckets(ctx context.Context, tx pgx.Tx, got AggregateResult, instants []time.Time, field tables.Field, kind, unit, zone string, metrics int) (AggregateResult, error) {
	var first, last time.Time
	n := 0
	for _, at := range instants {
		if at.IsZero() {
			continue // the group of records without a date
		}
		if n == 0 || at.Before(first) {
			first = at
		}
		if n == 0 || at.After(last) {
			last = at
		}
		n++
	}
	if n < 2 {
		return got, nil
	}
	var series pgx.Rows
	var err error
	if kind == "date" {
		series, err = tx.Query(ctx, `SELECT g::date FROM generate_series($1::timestamp, $2::timestamp, $3::interval) g LIMIT $4`,
			first.Format("2006-01-02"), last.Format("2006-01-02"), bucketInterval[unit], maxBucketGroups+1)
	} else {
		series, err = tx.Query(ctx, `SELECT generate_series($1::timestamptz, $2::timestamptz, $3::interval, $4) LIMIT $5`,
			first, last, bucketInterval[unit], zone, maxBucketGroups+1)
	}
	if err != nil {
		return got, fmt.Errorf("records: fill buckets: %w", err)
	}
	defer series.Close()
	have := make(map[int64]int, len(instants))
	for i, at := range instants {
		if !at.IsZero() {
			have[at.UnixNano()] = i
		}
	}
	var out AggregateResult
	for series.Next() {
		var at time.Time
		if err := series.Scan(&at); err != nil {
			return got, fmt.Errorf("records: scan bucket: %w", err)
		}
		if len(out.Groups) >= maxBucketGroups {
			return AggregateResult{}, tooManyBuckets(unit)
		}
		if i, ok := have[at.UnixNano()]; ok {
			out.Groups = append(out.Groups, got.Groups[i])
			continue
		}
		var value any
		canonical, err := s.mustType(field.Type).Decode(field.Options, at)
		if err == nil {
			err = kernel.Unmarshal(canonical, &value)
		}
		if err != nil {
			return got, fmt.Errorf("records: decode bucket: %w", err)
		}
		out.Groups = append(out.Groups, AggregateGroup{Values: []any{value}, Metrics: make([]any, metrics)})
	}
	if err := series.Err(); err != nil {
		return got, err
	}
	// The group of records without a date stays last.
	for i, at := range instants {
		if at.IsZero() {
			out.Groups = append(out.Groups, got.Groups[i])
		}
	}
	return out, nil
}

// metricSummary checks a metric against the table's fields and turns it into
// the summary the column footers use, which already knows how to compute it.
func (s *Service) metricSummary(t tables.Table, m AggregateMetric) (summary, error) {
	if m.Operator == MetricCount {
		return summary{op: "count"}, nil
	}
	if m.Operator == MetricDistinct {
		field, ok := t.Field(m.FieldID)
		if !ok {
			return summary{}, kernel.Invalid("A metric names a field that the table does not have.")
		}
		items, err := s.summaries(t, []api.ColumnSummary{{FieldID: field.ID, Operator: "unique"}})
		if err != nil {
			return summary{}, err
		}
		return items[0], nil
	}
	field, ok := t.Field(m.FieldID)
	if !ok {
		return summary{}, kernel.Invalid("A metric names a field that the table does not have.")
	}
	op := m.Operator
	switch op {
	case MetricSum, MetricAverage, MetricMin, MetricMax:
	default:
		return summary{}, kernel.Invalid("Choose count, sum, average, min or max.")
	}
	if (op == MetricMin || op == MetricMax) && isDateField(field) {
		op = map[string]string{MetricMin: "earliest", MetricMax: "latest"}[op]
	}
	items, err := s.summaries(t, []api.ColumnSummary{{FieldID: field.ID, Operator: op}})
	if err != nil {
		return summary{}, err
	}
	return items[0], nil
}

func isDateField(f tables.Field) bool {
	switch f.Type {
	case fieldtypes.Date, fieldtypes.DateTime, fieldtypes.CreatedTime, fieldtypes.LastModifiedTime:
		return true
	}
	r := formulaResultType(f)
	return r == "date" || r == "date and time"
}

// readAggregate reads one row. It also returns the first group value when that
// is a time, which the bucket fill needs.
func (s *Service) readAggregate(row pgx.Rows, t tables.Table, fields []tables.Field, metrics []summary) (AggregateGroup, time.Time, error) {
	var group AggregateGroup
	var at time.Time
	raw := make([]any, len(fields))
	values := make([]any, len(metrics))
	targets := make([]any, 0, len(raw)+1+len(values))
	for i := range raw {
		targets = append(targets, &raw[i])
	}
	targets = append(targets, &group.Count)
	for i := range values {
		targets = append(targets, &values[i])
	}
	if err := row.Scan(targets...); err != nil {
		return group, at, fmt.Errorf("records: scan aggregate: %w", err)
	}
	if len(raw) > 0 {
		at, _ = raw[0].(time.Time)
	}
	group.Values = make([]any, len(fields))
	for i, field := range fields {
		canonical, err := s.decodeValue(t, field, raw[i])
		if err != nil {
			return group, at, fmt.Errorf("records: decode group value: %w", err)
		}
		if err := kernel.Unmarshal(canonical, &group.Values[i]); err != nil {
			return group, at, fmt.Errorf("records: read group value: %w", err)
		}
	}
	group.Metrics = make([]any, len(metrics))
	for i, m := range metrics {
		if values[i] == nil {
			continue
		}
		var encoded []byte
		switch m.op {
		case "earliest", "latest":
			canonical, err := s.mustType(m.field.Type).Decode(m.field.Options, values[i])
			if err != nil {
				return group, at, fmt.Errorf("records: decode date metric: %w", err)
			}
			encoded = canonical
		default:
			text, ok := values[i].(string)
			if !ok {
				return group, at, fmt.Errorf("records: metric expected decimal text, got %T", values[i])
			}
			encoded = []byte(text)
		}
		if err := kernel.Unmarshal(encoded, &group.Metrics[i]); err != nil {
			return group, at, fmt.Errorf("records: decode metric: %w", err)
		}
	}
	return group, at, nil
}
