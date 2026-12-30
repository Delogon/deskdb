package blocks

import (
	"context"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/pages"
)

// ChartProps are the properties of a chart block.
type ChartProps struct {
	Title   string      `json:"title" desc:"What the chart shows, at most 100 characters."`
	TableID uuid.UUID   `json:"tableId" ref:"table"`
	Type    string      `json:"type,omitempty" enum:"bar,stackedBar,line,area,pie" default:"bar" desc:"A pie takes one count or sum and no splitBy."`
	GroupBy uuid.UUID   `json:"groupBy" ref:"field" of:"tableId" desc:"The horizontal axis: a date, date and time, single select, checkbox or text field."`
	Bucket  string      `json:"bucket,omitempty" enum:"auto,minute,hour,day,week,month,quarter,year" default:"auto" desc:"The span of one point of a date axis. Weeks start on Monday; days are those of the workspace's time zone."`
	Range   string      `json:"range,omitempty" enum:"day,week,month,year,all" default:"all" desc:"How far back from now a date axis goes."`
	SplitBy *uuid.UUID  `json:"splitBy,omitempty" ref:"field" of:"tableId" desc:"A series for each value of a single select, checkbox or text field. The twelve with the most records are kept."`
	Values  []Aggregate `json:"values" desc:"One to three numbers for the vertical axis."`
	Filter  *api.Filter `json:"filter,omitempty" of:"tableId" desc:"Which records are counted. A value can be a variable of the page."`
}

// ChartData is the answer of a chart block.
type ChartData struct {
	TableID uuid.UUID `json:"tableId"`
	pages.AggregateAnswer
	// Bucket and TimeZone say how a date axis was grouped.
	Bucket   string       `json:"bucket,omitempty"`
	TimeZone string       `json:"timeZone,omitempty"`
	X        ChartField   `json:"x"`
	Split    *ChartField  `json:"split,omitempty"`
	Values   []ChartValue `json:"values"`
}

// ChartField is what the axes and the legend need to know of a field.
type ChartField struct {
	ID      uuid.UUID     `json:"id"`
	Name    string        `json:"name"`
	Type    fieldtypes.ID `json:"type"`
	Options any           `json:"options,omitempty"`
}

// ChartValue is one number of the vertical axis.
type ChartValue struct {
	Operator string      `json:"operator"`
	Field    *ChartField `json:"field,omitempty"`
}

const (
	chartPie       = "pie"
	bucketAuto     = "auto"
	rangeAll       = "all"
	maxChartValues = 3
	maxTitle       = 100
	// maxChartGroups is how many points an axis without dates shows, the
	// biggest first; with a split every point has several groups.
	maxChartGroups = 100
)

var (
	chartTypes   = []string{"", "bar", "stackedBar", "line", "area", chartPie}
	chartBuckets = []string{"", bucketAuto, "minute", "hour", "day", "week", "month", "quarter", "year"}
	chartRanges  = []string{"", rangeAll, "day", "week", "month", "year"}
)

func init() {
	sum := exampleID(3)
	pages.Define(pages.Def[ChartProps]{
		Name: "chart", Summary: "A bar, line, area or pie chart of the records of a table, grouped by a field or a span of time.",
		Example: ChartProps{Title: "Orders per month", TableID: exampleID(1), GroupBy: exampleID(2), Bucket: "month",
			Values: []Aggregate{{Fn: "sum", FieldID: &sum}}},
		Validate: checkChart, Data: chartData,
	})
}

// groupable says whether a chart can label the values of a field.
func groupable(typ fieldtypes.ID) bool {
	switch typ {
	case fieldtypes.SingleSelect, fieldtypes.Checkbox, fieldtypes.Text:
		return true
	}
	return false
}

func checkChart(c *pages.Check, p ChartProps) {
	if p.Title == "" || utf8.RuneCountInString(p.Title) > maxTitle {
		c.Add("title", pages.CodeInvalid, "title must be 1 to %d characters.", maxTitle)
	}
	if !slices.Contains(chartTypes, p.Type) {
		c.Add("type", pages.CodeInvalid, "type must be bar, stackedBar, line, area or pie.")
	}
	if !slices.Contains(chartBuckets, p.Bucket) {
		c.Add("bucket", pages.CodeInvalid, "bucket must be auto, minute, hour, day, week, month, quarter or year.")
	}
	if !slices.Contains(chartRanges, p.Range) {
		c.Add("range", pages.CodeInvalid, "range must be day, week, month, year or all.")
	}
	if f, ok := c.Field(p.TableID, p.GroupBy); ok {
		date, dayOnly := isDateField(f.Type, f.Options, f.IsDerived())
		switch {
		case !date && !groupable(f.Type):
			c.Add("groupBy", pages.CodeFieldType, "groupBy names %q: use a date, single select, checkbox or text field.", f.Name)
		case !date && (p.Bucket != "" || p.Range != ""):
			c.Add("bucket", pages.CodeFieldType, "bucket and range need a date field in groupBy. Remove them.")
		case dayOnly && (p.Bucket == "minute" || p.Bucket == "hour"):
			c.Add("bucket", pages.CodeFieldType, "%q holds no time of day: use the bucket day or a coarser one.", f.Name)
		}
	}
	if p.SplitBy != nil {
		if f, ok := c.Field(p.TableID, *p.SplitBy); ok && (!groupable(f.Type) || f.ID == p.GroupBy) {
			c.Add("splitBy", pages.CodeFieldType, "splitBy names %q: use another single select, checkbox or text field than groupBy.", f.Name)
		}
	}
	if len(p.Values) < 1 || len(p.Values) > maxChartValues {
		c.Add("values", pages.CodeInvalid, "values needs 1 to %d numbers.", maxChartValues)
		return
	}
	for _, v := range p.Values {
		checkAggregate(c, "values", p.TableID, v)
	}
	if p.Type == chartPie && (len(p.Values) != 1 || p.SplitBy != nil || (p.Values[0].Fn != fnCount && p.Values[0].Fn != "sum")) {
		c.Add("type", pages.CodeInvalid, "a pie shows parts of a whole: give it one count or sum and no splitBy.")
	}
}

func chartData(ctx context.Context, r pages.DataRequest, p ChartProps) (any, error) {
	t, err := r.Table(ctx, p.TableID)
	if err != nil {
		return nil, err
	}
	field := func(id uuid.UUID) (ChartField, error) {
		f, ok := t.Field(id)
		if !ok {
			return ChartField{}, pages.ErrNotAvailable
		}
		out := ChartField{ID: f.ID, Name: f.Name, Type: f.Type}
		if len(f.Options) > 0 {
			out.Options = f.Options
		}
		return out, nil
	}
	out := ChartData{TableID: t.ID(), Values: []ChartValue{}}
	if out.X, err = field(p.GroupBy); err != nil {
		return nil, err
	}
	spec := pages.AggregateSpec{Filter: p.Filter, GroupFields: []uuid.UUID{p.GroupBy}}
	for _, v := range p.Values {
		spec.Metrics = append(spec.Metrics, v.metric())
		value := ChartValue{Operator: v.Fn}
		if v.Fn != fnCount && v.FieldID != nil {
			of, err := field(*v.FieldID)
			if err != nil {
				return nil, err
			}
			value.Field = &of
		}
		out.Values = append(out.Values, value)
	}
	if p.SplitBy != nil {
		split, err := field(*p.SplitBy)
		if err != nil {
			return nil, err
		}
		out.Split = &split
		spec.GroupFields = append(spec.GroupFields, split.ID)
	}
	if granularity := t.DateGranularity(p.GroupBy); granularity == "" {
		if spec.Limit = maxChartGroups; p.SplitBy != nil {
			spec.Limit = 0 // the service's own limit
		}
	} else if err := dateAxis(ctx, r, t, p, granularity, &spec, &out); err != nil {
		return nil, err
	}
	got, err := t.Aggregate(ctx, nil, spec)
	if err != nil {
		return nil, err
	}
	out.AggregateAnswer = got.Answer()
	return out, nil
}

// dateAxis narrows spec to the range of the chart and picks its buckets.
func dateAxis(ctx context.Context, r pages.DataRequest, t *pages.Table, p ChartProps, granularity string, spec *pages.AggregateSpec, out *ChartData) error {
	from, to, windowed := window(r, p.Range, granularity)
	bucket := p.Bucket
	if bucket == "" || bucket == bucketAuto {
		span := to.Sub(from)
		if !windowed {
			// Everything: the extent of the matching records decides.
			got, err := t.Aggregate(ctx, nil, pages.AggregateSpec{Filter: p.Filter, Metrics: []pages.AggregateMetric{
				{Operator: "min", FieldID: p.GroupBy}, {Operator: "max", FieldID: p.GroupBy}}})
			if err != nil {
				return err
			}
			if len(got.Groups) == 1 && len(got.Groups[0].Metrics) == 2 {
				lo, okLo := instant(got.Groups[0].Metrics[0])
				hi, okHi := instant(got.Groups[0].Metrics[1])
				if okLo && okHi {
					span = hi.Sub(lo)
				}
			}
		}
		bucket = pages.AutoBucket(span)
	}
	if granularity == "date" && (bucket == "minute" || bucket == "hour") {
		bucket = "day"
	}
	if windowed {
		text := func(at time.Time) string {
			if granularity == "date" {
				return at.Format(time.DateOnly)
			}
			return at.UTC().Format(time.RFC3339)
		}
		id := p.GroupBy
		spec.Filter = allOf(p.Filter,
			&api.Filter{Operator: string(fieldtypes.OpGte), FieldID: &id, Value: text(from)},
			&api.Filter{Operator: string(fieldtypes.OpLte), FieldID: &id, Value: text(to)})
	}
	out.Bucket, out.TimeZone = bucket, r.TimeZone()
	spec.Buckets = []pages.GroupBucket{{Unit: bucket, TimeZone: out.TimeZone, Fill: p.SplitBy == nil}}
	return nil
}

// window is the range of a date axis, counted back from today for days and
// from now for instants. ok is false for "all".
func window(r pages.DataRequest, preset, granularity string) (from, to time.Time, ok bool) {
	if granularity == "date" {
		to, _ = time.Parse(time.DateOnly, builtin(r, pages.VarToday))
	} else {
		to, _ = time.Parse(time.RFC3339, builtin(r, pages.VarNow))
	}
	switch preset {
	case "day":
		return to.AddDate(0, 0, -1), to, true
	case "week":
		return to.AddDate(0, 0, -7), to, true
	case "month":
		return to.AddDate(0, -1, 0), to, true
	case "year":
		return to.AddDate(-1, 0, 0), to, true
	}
	return from, to, false
}

// instant reads a date or a date and time of an aggregation.
func instant(v any) (time.Time, bool) {
	text, ok := v.(string)
	if !ok {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339, time.DateOnly} {
		if at, err := time.Parse(layout, text); err == nil {
			return at, true
		}
	}
	return time.Time{}, false
}
