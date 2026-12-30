package views

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/workspaces"
)

// Chart types.
const (
	chartLine       = "line"
	chartArea       = "area"
	chartBar        = "bar"
	chartStackedBar = "stackedBar"
)

// Limits of a chart (M7-D10).
const (
	maxChartMetrics = 3
	// maxChartSeries is the most series a split draws; the rest is summed as
	// "other".
	maxChartSeries = 12
	// autoBucketPoints is what an automatic bucket keeps the answer under.
	autoBucketPoints = 500
	// BucketAuto asks the chart to pick the bucket from the visible range.
	chartBucketAuto = "auto"
)

// chartConfig is the configuration of a chart view: what is on the x axis, up
// to three numbers on the y axis, an optional split into series, and the
// time range of a date axis. The view's filter applies as for every view.
type chartConfig struct {
	Type         string        `json:"type"`
	X            chartAxis     `json:"x"`
	Y            []chartMetric `json:"y"`
	SplitFieldID *uuid.UUID    `json:"splitFieldId,omitempty"`
	Range        *chartRange   `json:"range,omitempty"`
}

// chartAxis is the x axis: a date field with a bucket ("auto" or a span), or
// a single select field.
type chartAxis struct {
	FieldID  uuid.UUID `json:"fieldId"`
	Bucket   string    `json:"bucket,omitempty"`
	TimeZone string    `json:"timeZone,omitempty"`
}

// chartMetric is one number on the y axis.
type chartMetric struct {
	Operator string     `json:"operator"`
	FieldID  *uuid.UUID `json:"fieldId,omitempty"`
}

// chartRange is the time range of a date axis: a preset counted back from now,
// everything, or a custom span of dates.
type chartRange struct {
	Preset string `json:"preset"`
	From   string `json:"from,omitempty"`
	To     string `json:"to,omitempty"`
}

var chartZonePattern = regexp.MustCompile(`^[A-Za-z0-9_+\-]+(/[A-Za-z0-9_+\-]+){0,2}$`)

// chartDateField says whether a field holds a date or a time.
func chartDateField(f tables.Field) bool {
	switch f.Type {
	case fieldtypes.Date, fieldtypes.DateTime, fieldtypes.CreatedTime, fieldtypes.LastModifiedTime:
		return true
	}
	r := formulaResult(f)
	return r == "date" || r == "date and time"
}

func formulaResult(f tables.Field) string {
	if f.Type != fieldtypes.Formula || f.IsDerived() {
		return "" // a derived formula cannot be grouped or summarised
	}
	var o fieldtypes.FormulaOptions
	_ = json.Unmarshal(f.Options, &o)
	return o.ResultType
}

func chartNumberField(f tables.Field) bool {
	switch f.Type {
	case fieldtypes.Number, fieldtypes.Rating, fieldtypes.AutoNumber:
		return true
	}
	return formulaResult(f) == "number"
}

// parseChartInstant reads a date or a date and time of a custom range.
func parseChartInstant(text string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, text); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// normalizeChart checks a chart view's settings against the table's fields.
func normalizeChart(t tables.Table, cfg *chartConfig) error {
	switch cfg.Type {
	case chartLine, chartArea, chartBar, chartStackedBar:
	default:
		return kernel.Invalid("Choose line, area, bar or stacked bar for the chart.")
	}
	x, ok := t.Field(cfg.X.FieldID)
	if !ok {
		return kernel.Invalid("Choose a date or single select field of this table for the chart's x axis.")
	}
	dated := chartDateField(x)
	switch {
	case dated:
		if cfg.X.Bucket == "" {
			cfg.X.Bucket = chartBucketAuto
		}
		if cfg.X.Bucket != chartBucketAuto && !records.ValidBucket(cfg.X.Bucket) {
			return kernel.Invalid("Choose automatic, minute, hour, day, week, month, quarter or year as the chart's bucket.")
		}
		if len(cfg.X.TimeZone) > 64 || (cfg.X.TimeZone != "" && !chartZonePattern.MatchString(cfg.X.TimeZone)) {
			return kernel.Invalid("Use a time zone name such as Europe/Berlin.")
		}
	case x.Type == fieldtypes.SingleSelect:
		if cfg.X.Bucket != "" || cfg.X.TimeZone != "" || cfg.Range != nil {
			return kernel.Invalid("A bucket, a time zone and a time range belong to a date axis.")
		}
	default:
		return kernel.Invalid("Choose a date or single select field of this table for the chart's x axis.")
	}
	if len(cfg.Y) < 1 || len(cfg.Y) > maxChartMetrics {
		return kernel.Invalid(fmt.Sprintf("Choose between one and %d numbers for the chart's y axis.", maxChartMetrics))
	}
	for i := range cfg.Y {
		m := &cfg.Y[i]
		switch m.Operator {
		case records.MetricCount:
			m.FieldID = nil
		case records.MetricSum, records.MetricAverage, records.MetricMin, records.MetricMax:
			var f tables.Field
			if m.FieldID != nil {
				f, ok = t.Field(*m.FieldID)
			}
			if !ok || m.FieldID == nil || !chartNumberField(f) {
				return kernel.Invalid("Choose a number field of this table for a sum, average, minimum or maximum.")
			}
		default:
			return kernel.Invalid("Choose count, sum, average, min or max for the chart's y axis.")
		}
	}
	if id := cfg.SplitFieldID; id != nil {
		f, ok := t.Field(*id)
		if !ok || *id == cfg.X.FieldID || (f.Type != fieldtypes.SingleSelect && f.Type != fieldtypes.Collaborator && f.Type != fieldtypes.Text) {
			return kernel.Invalid("Split by a single select, collaborator or text field of this table that is not the x axis.")
		}
	}
	if r := cfg.Range; r != nil {
		switch r.Preset {
		case "day", "week", "month", "year", "all":
			r.From, r.To = "", ""
		case "custom":
			from, okFrom := parseChartInstant(r.From)
			to, okTo := parseChartInstant(r.To)
			if !okFrom || !okTo || !from.Before(to) {
				return kernel.Invalid("A custom time range needs a start before its end, as dates or as dates and times.")
			}
		default:
			return kernel.Invalid("Choose last day, week, month, year, all or custom for the time range.")
		}
	}
	return nil
}

// chartBucketSpans are the lengths the automatic bucket compares with; a month
// and a quarter are counted at their shortest, so the answer stays under the
// point limit.
var chartBucketSpans = []struct {
	unit string
	span time.Duration
}{
	{records.BucketMinute, time.Minute}, {records.BucketHour, time.Hour}, {records.BucketDay, 24 * time.Hour},
	{records.BucketWeek, 7 * 24 * time.Hour}, {records.BucketMonth, 28 * 24 * time.Hour},
	{records.BucketQuarter, 90 * 24 * time.Hour}, {records.BucketYear, 365 * 24 * time.Hour},
}

// autoBucket picks the finest bucket that keeps a range under the point limit.
func autoBucket(span time.Duration) string {
	for _, b := range chartBucketSpans {
		if span/b.span < autoBucketPoints {
			return b.unit
		}
	}
	return records.BucketYear
}

// chartWindow returns the range of a date axis as instants; ok is false for
// "all" and for no range, which need the data's own extent.
func chartWindow(r *chartRange, now time.Time) (from, to time.Time, ok bool) {
	if r == nil {
		return from, to, false
	}
	switch r.Preset {
	case "day":
		return now.AddDate(0, 0, -1), now, true
	case "week":
		return now.AddDate(0, 0, -7), now, true
	case "month":
		return now.AddDate(0, -1, 0), now, true
	case "year":
		return now.AddDate(-1, 0, 0), now, true
	case "custom":
		from, _ = parseChartInstant(r.From)
		to, _ = parseChartInstant(r.To)
		return from, to, true
	}
	return from, to, false
}

// chartFilter adds the time range to the view's filter.
func chartFilter(base *api.Filter, field tables.Field, from, to time.Time) *api.Filter {
	id := field.ID
	value := func(t time.Time) string {
		if formulaResult(field) == "date" || field.Type == fieldtypes.Date {
			return t.UTC().Format("2006-01-02")
		}
		return t.UTC().Format(time.RFC3339)
	}
	args := []api.Filter{
		{Operator: "gte", FieldID: &id, Value: value(from)},
		{Operator: "lte", FieldID: &id, Value: value(to)},
	}
	if base != nil {
		args = append(args, *base)
	}
	return &api.Filter{Operator: "and", Args: args}
}

// chartResult is what a chart reads: the aggregate answer with the labels of
// its axes.
type chartResult struct {
	Config chartConfig
	X      tables.Field
	Split  *tables.Field
	Metric []tables.Field
	Bucket string
	Result records.AggregateResult
}

// runChart asks the aggregate for a chart's numbers through the shared checked
// path. full reads the view's filter, visible holds the fields the visitor
// may see.
func (s *Service) runChart(ctx context.Context, tx pgx.Tx, full, visible tables.Table, cfg chartConfig, base *api.Filter, search string, now time.Time) (chartResult, error) {
	out := chartResult{Config: cfg}
	x, ok := visible.Field(cfg.X.FieldID)
	if !ok {
		return out, kernel.NotFound("view")
	}
	out.X = x
	spec := records.AggregateSpec{Filter: base, Search: search, GroupFields: []uuid.UUID{x.ID}}
	for _, m := range cfg.Y {
		am := records.AggregateMetric{Operator: m.Operator}
		if m.FieldID != nil {
			f, ok := visible.Field(*m.FieldID)
			if !ok {
				return out, kernel.NotFound("view")
			}
			am.FieldID = f.ID
			out.Metric = append(out.Metric, f)
		} else {
			out.Metric = append(out.Metric, tables.Field{})
		}
		spec.Metrics = append(spec.Metrics, am)
	}
	if cfg.SplitFieldID != nil {
		f, ok := visible.Field(*cfg.SplitFieldID)
		if !ok {
			return out, kernel.NotFound("view")
		}
		out.Split = &f
		spec.GroupFields = append(spec.GroupFields, f.ID)
	}
	if chartDateField(x) {
		unit := cfg.X.Bucket
		from, to, windowed := chartWindow(cfg.Range, now)
		if (unit == chartBucketAuto || unit == "") && !windowed {
			// Everything: the extent of the matching records decides.
			got, err := s.query.AggregateShared(ctx, tx, full, visible, records.AggregateSpec{
				Filter: base, Search: search,
				Metrics: []records.AggregateMetric{{Operator: records.MetricMin, FieldID: x.ID}, {Operator: records.MetricMax, FieldID: x.ID}},
			})
			if err != nil {
				return out, err
			}
			if len(got.Groups) == 1 {
				lo, okLo := metricInstant(got.Groups[0].Metrics[0])
				hi, okHi := metricInstant(got.Groups[0].Metrics[1])
				if okLo && okHi {
					from, to = lo, hi
				}
			}
		}
		if unit == chartBucketAuto || unit == "" {
			unit = autoBucket(to.Sub(from))
		}
		if x.Type == fieldtypes.Date || formulaResult(x) == "date" {
			if unit == records.BucketMinute || unit == records.BucketHour {
				unit = records.BucketDay
			}
		}
		out.Bucket = unit
		if windowed {
			spec.Filter = chartFilter(base, x, from, to)
		}
		spec.Buckets = []records.GroupBucket{{Unit: unit, TimeZone: cfg.X.TimeZone, Fill: cfg.SplitFieldID == nil}}
	}
	got, err := s.query.AggregateShared(ctx, tx, full, visible, spec)
	out.Result = got
	return out, err
}

func metricInstant(v any) (time.Time, bool) {
	text, ok := v.(string)
	if !ok {
		return time.Time{}, false
	}
	return parseChartInstant(text)
}

// chartOther is the label of the series that sums everything beyond the most
// used ones.
const chartOther = "Other"

// Table lays the numbers of a chart out as the table that is its text
// alternative: one row per point of the x axis, one column per series and
// number. The series are the twelve with the most records, the rest summed as
// "other".
func (c chartResult) Table(zone *time.Location) (headers []string, rows [][]string) {
	label := func(f tables.Field, v any) string { return chartLabel(f, v, zone, c.Bucket) }
	metricName := func(i int) string {
		m := c.Config.Y[i]
		if m.Operator == records.MetricCount {
			return records.MetricCount
		}
		return m.Operator + "(" + c.Metric[i].Name + ")"
	}
	headers = []string{c.X.Name}
	type cell struct {
		count   int64
		metrics []any
	}
	points := []string{}
	byPoint := map[string]map[string]cell{}
	series := []string{}
	totals := map[string]int64{}
	for _, g := range c.Result.Groups {
		point := label(c.X, g.Values[0])
		name := ""
		if c.Split != nil {
			name = label(*c.Split, g.Values[1])
		}
		if _, ok := byPoint[point]; !ok {
			byPoint[point] = map[string]cell{}
			points = append(points, point)
		}
		byPoint[point][name] = cell{g.Count, g.Metrics}
		if _, ok := totals[name]; !ok {
			series = append(series, name)
		}
		totals[name] += g.Count
	}
	sort.SliceStable(series, func(i, j int) bool { return totals[series[i]] > totals[series[j]] })
	kept := series
	other := false
	if len(kept) > maxChartSeries {
		kept, other = series[:maxChartSeries], true
	}
	if other {
		kept = append(append([]string{}, kept...), chartOther)
	}
	for _, name := range kept {
		for i := range c.Config.Y {
			switch {
			case name == "":
				headers = append(headers, metricName(i))
			case len(c.Config.Y) == 1:
				headers = append(headers, name)
			default:
				headers = append(headers, name+" · "+metricName(i))
			}
		}
	}
	isKept := map[string]bool{}
	for _, name := range kept {
		isKept[name] = true
	}
	for _, point := range points {
		row := []string{point}
		for _, name := range kept {
			var parts []cell
			if name == chartOther && other {
				for n, cl := range byPoint[point] {
					if !isKept[n] {
						parts = append(parts, cl)
					}
				}
			} else if cl, ok := byPoint[point][name]; ok {
				parts = append(parts, cl)
			}
			for i, m := range c.Config.Y {
				row = append(row, mergeMetric(m.Operator, i, parts, func(p cell) (int64, []any) { return p.count, p.metrics }))
			}
		}
		rows = append(rows, row)
	}
	return headers, rows
}

// mergeMetric combines the same number of several groups into one: counts and
// sums add, minima and maxima compare, and an average is weighted by the
// record counts.
func mergeMetric[T any](op string, i int, parts []T, read func(T) (int64, []any)) string {
	var total, weight float64
	var best *float64
	seen := false
	for _, p := range parts {
		count, metrics := read(p)
		if op == records.MetricCount {
			total += float64(count)
			seen = true
			continue
		}
		v, ok := chartNumber(metrics[i])
		if !ok {
			continue
		}
		seen = true
		switch op {
		case records.MetricSum:
			total += v
		case records.MetricAverage:
			total += v * float64(count)
			weight += float64(count)
		case records.MetricMin:
			if best == nil || v < *best {
				best = &v
			}
		case records.MetricMax:
			if best == nil || v > *best {
				best = &v
			}
		}
	}
	switch {
	case !seen:
		return ""
	case op == records.MetricAverage:
		if weight == 0 {
			return ""
		}
		return strconv.FormatFloat(total/weight, 'f', -1, 64)
	case best != nil:
		return strconv.FormatFloat(*best, 'f', -1, 64)
	}
	return strconv.FormatFloat(total, 'f', -1, 64)
}

func chartNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case string:
		f, err := strconv.ParseFloat(n, 64)
		return f, err == nil
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

// chartLabel names a group value for the table: a select option by its name,
// a bucket in its time zone, anything else as it is.
func chartLabel(f tables.Field, v any, zone *time.Location, bucket string) string {
	if v == nil {
		return ""
	}
	text, isText := v.(string)
	switch {
	case f.Type == fieldtypes.SingleSelect && isText:
		opts, _ := fieldtypes.SelectOptionsOf(f.Options)
		if opt, ok := opts.ByID(text); ok {
			return opt.Name
		}
		return text
	case isText && chartDateField(f) && bucket != "":
		at, err := time.Parse(time.RFC3339, text)
		if err != nil || f.Type == fieldtypes.Date || formulaResult(f) == "date" {
			return text
		}
		at = at.In(zone)
		switch bucket {
		case records.BucketMinute, records.BucketHour:
			return at.Format("2006-01-02 15:04")
		}
		return at.Format("2006-01-02")
	case isText:
		return text
	case chartIsNumber(v):
		n, _ := chartNumber(v)
		return strconv.FormatFloat(n, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

func chartIsNumber(v any) bool {
	_, ok := v.(float64)
	return ok
}

// chartZone loads the chart's time zone for labels. A system without the zone
// database shows UTC (see workspaces.Location), which the table says in its x
// column header.
func chartZone(name string) (*time.Location, string) {
	if name == "" {
		return time.UTC, workspaces.DefaultTimeZone
	}
	loc, err := workspaces.Location(name)
	if err != nil {
		return time.UTC, workspaces.DefaultTimeZone
	}
	return loc, name
}

// sharedChart renders a chart for a published link as its table: the shared
// page runs no scripts, and the table has the same numbers.
func (s *Service) sharedChart(ctx context.Context, tx pgx.Tx, full, visible tables.Table, cfg chartConfig, base *api.Filter, search string) (headers []string, rows [][]string, err error) {
	if err = normalizeChart(visible, &cfg); err != nil {
		return nil, nil, kernel.NotFound("view")
	}
	xField, _ := visible.Field(cfg.X.FieldID)
	if cfg.X.TimeZone == "" && chartDateField(xField) {
		// A chart saved before charts stored their zone: the workspace's.
		cfg.X.TimeZone = workspaces.Zone(ctx, tx, visible.WorkspaceID)
	}
	res, err := s.runChart(ctx, tx, full, visible, cfg, base, search, time.Now())
	if err != nil {
		return nil, nil, err
	}
	zone, zoneName := chartZone(cfg.X.TimeZone)
	headers, rows = res.Table(zone)
	if res.Bucket != "" && len(headers) > 0 {
		headers[0] += " (" + res.Bucket + ", " + zoneName + ")"
	}
	return headers, rows, nil
}
