package blocks

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/pages"
)

// MetricProps are the properties of a metric block: one number.
type MetricProps struct {
	Label     string         `json:"label" desc:"What the number is, at most 100 characters."`
	TableID   uuid.UUID      `json:"tableId" ref:"table"`
	Aggregate Aggregate      `json:"aggregate"`
	Filter    *api.Filter    `json:"filter,omitempty" of:"tableId" desc:"Which records count. A value can be a variable of the page."`
	Compare   *MetricCompare `json:"compare,omitempty" desc:"A second number beside the first."`
	Format    string         `json:"format,omitempty" enum:"number,currency,percent,duration" desc:"Left out, that of the number field. percent shows 12 as 12 %; duration reads the number as seconds."`
	Currency  string         `json:"currency,omitempty" desc:"An ISO 4217 code such as EUR, for currency. Left out, that of the number field."`
}

// MetricCompare is what a metric is compared with: the period before, or the
// records of another filter. Give period and dateFieldId, or filter.
type MetricCompare struct {
	Period      string      `json:"period,omitempty" enum:"day,week,month,quarter,year" desc:"The number is that of the current period up to now, without records dated later, and is compared with the whole period before. Days are those of the workspace's time zone."`
	DateFieldID *uuid.UUID  `json:"dateFieldId,omitempty" ref:"field" of:"tableId" desc:"The date field that puts a record into a period."`
	Filter      *api.Filter `json:"filter,omitempty" of:"tableId" desc:"The records of the second number. It does not add to the block's own filter."`
	Label       string      `json:"label,omitempty" desc:"What the second number is, at most 100 characters."`
}

// MetricData is the answer of a metric block.
type MetricData struct {
	TableID uuid.UUID `json:"tableId"`
	MetricNumber
	Format   MetricFormat  `json:"format"`
	Previous *MetricNumber `json:"previous,omitempty"`
	// Period is the span of a comparison with the period before.
	Period string `json:"period,omitempty"`
}

// MetricNumber is one computed number.
type MetricNumber struct {
	// Value is null over no records, and when hidden.
	Value any `json:"value"`
	// CountKind is "capped" (at least Value) or "estimate" for a count on a
	// very large table, as in api.RecordsPage.
	CountKind string `json:"countKind,omitempty"`
	// Hidden says that the group is too small to show a number about personal
	// data that the viewer gets reduced.
	Hidden bool `json:"hidden,omitempty"`
}

// MetricFormat is how a number is written.
type MetricFormat struct {
	Style     string `json:"style"`
	Currency  string `json:"currency,omitempty"`
	Precision *int   `json:"precision,omitempty"`
}

const (
	formatNumber   = "number"
	formatCurrency = "currency"
	formatPercent  = "percent"
	countExact     = "exact"
)

var (
	metricFormats = []string{"", formatNumber, formatCurrency, formatPercent, "duration"}
	metricPeriods = []string{"day", "week", "month", "quarter", "year"}
	currencyCode  = regexp.MustCompile(`^[A-Z]{3}$`)
)

func init() {
	sum, date := exampleID(2), exampleID(3)
	pages.Define(pages.Def[MetricProps]{
		Name: "metric", Summary: "One number about the records of a table, such as a count or a sum, with an optional comparison.",
		Example: MetricProps{Label: "Sales this month", TableID: exampleID(1), Aggregate: Aggregate{Fn: "sum", FieldID: &sum},
			Compare: &MetricCompare{Period: "month", DateFieldID: &date}, Format: formatCurrency, Currency: "EUR"},
		Validate: checkMetric, Data: metricData,
	})
}

// numberOptions are the parts of a number field's options that say how it is
// written.
type numberOptions struct {
	Format    string `json:"format"`
	Currency  string `json:"currency"`
	Precision *int   `json:"precision"`
}

func checkMetric(c *pages.Check, p MetricProps) {
	if p.Label == "" || utf8.RuneCountInString(p.Label) > maxTitle {
		c.Add("label", pages.CodeInvalid, "label must be 1 to %d characters.", maxTitle)
	}
	checkAggregate(c, "aggregate", p.TableID, p.Aggregate)
	if !slices.Contains(metricFormats, p.Format) {
		c.Add("format", pages.CodeInvalid, "format must be number, currency, percent or duration.")
	}
	if p.Currency != "" && !currencyCode.MatchString(p.Currency) {
		c.Add("currency", pages.CodeInvalid, "currency must be a code of three capital letters, such as EUR.")
	}
	if p.Format == formatCurrency && p.Currency == "" {
		var o numberOptions
		if p.Aggregate.FieldID != nil {
			f, ok := c.Field(p.TableID, *p.Aggregate.FieldID)
			if !ok {
				return
			}
			_ = json.Unmarshal(f.Options, &o)
		}
		if o.Currency == "" {
			code := pages.CodeInvalid
			if p.Aggregate.FieldID != nil {
				code = pages.CodeFieldType // the field had one when the page was saved
			}
			c.Add("currency", code, "format currency needs a currency, such as EUR.")
		}
	}
	if p.Compare == nil {
		return
	}
	cmp := *p.Compare
	if utf8.RuneCountInString(cmp.Label) > maxTitle {
		c.Add("compare.label", pages.CodeInvalid, "compare.label takes at most %d characters.", maxTitle)
	}
	switch {
	case cmp.Period == "" && cmp.DateFieldID == nil && cmp.Filter != nil:
	case cmp.Period == "" && cmp.DateFieldID == nil:
		// A template leaves this of a comparison with the records of a person.
		c.Add("compare", pages.CodeFilter, "compare needs period and dateFieldId, or a filter.")
	case cmp.Period == "" || cmp.DateFieldID == nil || cmp.Filter != nil:
		c.Add("compare", pages.CodeInvalid, "compare needs period and dateFieldId, or a filter.")
	case !slices.Contains(metricPeriods, cmp.Period):
		c.Add("compare.period", pages.CodeInvalid, "compare.period must be day, week, month, quarter or year.")
	default:
		if f, ok := c.Field(p.TableID, *cmp.DateFieldID); ok {
			if date, _ := isDateField(f.Type, f.Options, f.IsDerived()); !date {
				c.Add("compare.dateFieldId", pages.CodeFieldType, "compare.dateFieldId names %q, which is not a date field.", f.Name)
			}
		}
	}
}

func metricData(ctx context.Context, r pages.DataRequest, p MetricProps) (any, error) {
	t, err := r.Table(ctx, p.TableID)
	if err != nil {
		return nil, err
	}
	out := MetricData{TableID: t.ID(), Format: MetricFormat{Style: formatNumber}}
	if p.Format != "" {
		out.Format.Style = p.Format
	}
	if p.Aggregate.Fn != fnCount && p.Aggregate.FieldID != nil {
		f, ok := t.Field(*p.Aggregate.FieldID)
		if !ok {
			return nil, pages.ErrNotAvailable
		}
		var o numberOptions
		_ = json.Unmarshal(f.Options, &o)
		if p.Format == "" && (o.Format == formatCurrency || o.Format == formatPercent) {
			out.Format.Style = o.Format
		}
		out.Format.Currency = o.Currency
		if p.Aggregate.Fn != "average" {
			out.Format.Precision = o.Precision
		}
	}
	if p.Currency != "" {
		out.Format.Currency = p.Currency
	}
	if out.Format.Style != formatCurrency {
		out.Format.Currency = ""
	}

	filter, before, cmp := p.Filter, (*api.Filter)(nil), p.Compare
	switch {
	case cmp == nil:
	case cmp.Period == "" && cmp.Filter == nil:
		cmp = nil // nothing is left to compare with
	case cmp.Period == "":
		before = cmp.Filter
	case cmp.DateFieldID != nil:
		current, previous, err := periods(builtin(r, pages.VarToday), cmp.Period)
		if err != nil {
			return nil, err
		}
		now, err := t.WithinDays(ctx, *cmp.DateFieldID, current[0], current[1])
		if err != nil {
			return nil, err
		}
		then, err := t.WithinDays(ctx, *cmp.DateFieldID, previous[0], previous[1])
		if err != nil {
			return nil, err
		}
		if t.DateGranularity(*cmp.DateFieldID) == "moment" {
			// Today goes on: what is planned for tonight has not happened.
			now = allOf(now, &api.Filter{Operator: string(fieldtypes.OpLte), FieldID: cmp.DateFieldID, Value: builtin(r, pages.VarNow)})
		}
		filter, before, out.Period = allOf(p.Filter, now), allOf(p.Filter, then), cmp.Period
	}
	if out.MetricNumber, err = number(ctx, t, p.Aggregate, filter); err != nil {
		return nil, err
	}
	if cmp != nil {
		previous, err := number(ctx, t, p.Aggregate, before)
		if err != nil {
			return nil, err
		}
		out.Previous = &previous
	}
	return out, nil
}

// periods are the days from the start of the calendar period that today is in
// up to today, and the first and last day of the period before.
func periods(today, period string) (current, previous [2]string, err error) {
	day, err := time.Parse(time.DateOnly, today)
	if err != nil {
		return current, previous, err
	}
	y, m, _ := day.Date()
	date := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	var start time.Time
	var months, days int
	switch period {
	case "day":
		start, days = day, 1
	case "week":
		start, days = day.AddDate(0, 0, -(int(day.Weekday())+6)%7), 7
	case "month":
		start, months = date(y, m, 1), 1
	case "quarter":
		start, months = date(y, m-(m-1)%3, 1), 3
	default:
		start, months = date(y, 1, 1), 12
	}
	span := func(from, to time.Time) [2]string {
		return [2]string{from.Format(time.DateOnly), to.Format(time.DateOnly)}
	}
	return span(start, day), span(start.AddDate(0, -months, -days), start.AddDate(0, 0, -1)), nil
}

// number computes one number over the matching records. A count goes by the
// rules for large tables first: capped or estimated there, and exact with the
// protection of small groups everywhere else.
func number(ctx context.Context, t *pages.Table, a Aggregate, filter *api.Filter) (MetricNumber, error) {
	if a.Fn == fnCount {
		total, kind, ok, err := t.Count(ctx, pages.ListQuery{Filter: filter})
		switch {
		case err != nil:
			return MetricNumber{}, err
		case !ok:
			return MetricNumber{}, context.DeadlineExceeded
		case kind != countExact:
			return MetricNumber{Value: total, CountKind: kind}, nil
		}
	}
	got, err := t.Aggregate(ctx, nil, pages.AggregateSpec{Filter: filter, Metrics: []pages.AggregateMetric{a.metric()}})
	if err != nil || len(got.Groups) == 0 {
		return MetricNumber{}, err
	}
	switch g := got.Groups[0]; {
	case g.CountHidden:
		return MetricNumber{Hidden: true}, nil
	case a.Fn == fnCount:
		return MetricNumber{Value: g.Count}, nil
	default:
		return MetricNumber{Value: g.Metrics[0]}, nil
	}
}
