package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
)

const (
	defaultGroupLimit = 50
	maxGroupLimit     = 200
	// maxBucketLimit is the most groups a time-bucketed answer may hold.
	maxBucketLimit = 2000
)

// MetricSpec is one number to compute for every group.
type MetricSpec struct {
	Operator string `json:"operator" enum:"count,sum,average,min,max" desc:"count needs no field. sum and average need a number field; min and max a number or date field."`
	Field    string `json:"field,omitempty" desc:"Field name or id. Not used by count."`
}

type aggregateInput struct {
	Base     string       `json:"base,omitempty" desc:"Name or id of the base. May be left out when the table is given by id or its name is unique."`
	Table    string       `json:"table" desc:"Name or id of the table."`
	GroupBy  []string     `json:"groupBy,omitempty" desc:"Up to two fields (names or ids) to group by. Leave out for one total over all matching records."`
	Metrics  []MetricSpec `json:"metrics,omitempty" desc:"What to compute for each group, besides the record count that every group has."`
	Filter   *FilterNode  `json:"filter,omitempty" desc:"Only count records that match. Same filter tree as deskdb_query_records."`
	Search   string       `json:"search,omitempty" desc:"Only records with this text in a text field."`
	Bucket   string       `json:"bucket,omitempty" enum:"minute,hour,day,week,month,quarter,year" desc:"Group the first groupBy field, which must be a date or date and time field, by this span (weeks start on Monday). Groups then come in time order. More than 2000 groups are refused: use a coarser bucket or a filter."`
	TimeZone string       `json:"time_zone,omitempty" desc:"IANA time zone for the bucket, for example Europe/Berlin. The workspace's time zone when left out. Only with 'bucket'."`
	Fill     bool         `json:"fill,omitempty" desc:"With 'bucket' and one groupBy field: also list the empty buckets between the first and last, with count 0."`
	Limit    int          `json:"limit,omitempty" min:"1" max:"2000" default:"50" desc:"How many groups to return: the biggest first, or the earliest first with 'bucket' (up to 2000)."`
}

type groupLine struct {
	Group   map[string]any `json:"group,omitempty"`
	Count   int64          `json:"count"`
	Metrics map[string]any `json:"metrics,omitempty"`
}

func aggregateTool() Tool {
	return NewTool(Spec{
		Name:  "deskdb_aggregate",
		Title: "Count and total records",
		Description: "Counts records, optionally in groups of up to two fields (for example by Status, or by Owner and Status), " +
			"and computes sum, average, min and max of number or date fields for each group, over every matching record. " +
			"To count or total, always use this tool, not deskdb_query_records: it is exact and does not page through records. " +
			"Groups come biggest first. Pass the same filter tree as deskdb_query_records to narrow what is counted. " +
			"To see a trend over time, group by a date field with 'bucket' (minute to year, in 'time_zone'). " +
			"On a large table or a time series (deskdb_describe_base says which) this is how to read it: a count or a trend over a " +
			"time range, never all records one page at a time. Put a time condition in 'filter' to keep it fast; the numbers are exact.",
		Group: GroupRead,
		Hints: Hints{ReadOnly: true, Idempotent: true},
	}, aggregate)
}

func aggregate(ctx context.Context, env *Env, in aggregateInput) (Result, error) {
	if err := needTable(in.Table); err != nil {
		return Result{}, err
	}
	limit := in.Limit
	switch {
	case limit == 0:
		limit = defaultGroupLimit
	case limit < 0 || (limit > maxGroupLimit && in.Bucket == "") || limit > maxBucketLimit:
		return Result{}, UserErrorf("'limit' must be between 1 and %d (default %d); with 'bucket' up to %d.", maxGroupLimit, defaultGroupLimit, maxBucketLimit)
	}
	if in.Bucket != "" {
		in.Bucket = strings.ToLower(strings.TrimSpace(in.Bucket))
		if !records.ValidBucket(in.Bucket) {
			return Result{}, UserError("'bucket' must be minute, hour, day, week, month, quarter or year.")
		}
		if len(in.GroupBy) == 0 {
			return Result{}, UserError("'bucket' needs a date field in 'groupBy'.")
		}
		if limit == defaultGroupLimit && in.Limit == 0 {
			limit = maxGroupLimit
		}
	} else if in.TimeZone != "" || in.Fill {
		return Result{}, UserError("'time_zone' and 'fill' only work with 'bucket'.")
	}
	if len(in.GroupBy) > 2 {
		return Result{}, UserError("Group by at most two fields. Run the tool twice for more.")
	}
	_, table, err := env.findTableAnywhere(ctx, in.Base, in.Table)
	if err != nil {
		return Result{}, err
	}
	spec := records.AggregateSpec{Search: in.Search, Limit: limit}
	groups := make([]tables.Field, 0, len(in.GroupBy))
	for _, ref := range in.GroupBy {
		f, err := fieldByRef(table, ref)
		if err != nil {
			return Result{}, err
		}
		if typ, ok := env.Tables.FieldType(f.Type); ok && !fieldtypes.SortableWith(typ, f.Options) {
			return Result{}, UserErrorf("Field '%s' (type %s) cannot be grouped. Group by a text, number, select, date or checkbox field.", f.Name, f.Type)
		}
		groups = append(groups, f)
		spec.GroupFields = append(spec.GroupFields, f.ID)
	}
	if in.Bucket != "" {
		spec.Buckets = []records.GroupBucket{{Unit: in.Bucket, TimeZone: in.TimeZone, Fill: in.Fill}}
	}
	var labels []string
	for _, m := range in.Metrics {
		op := strings.ToLower(strings.TrimSpace(m.Operator))
		if op == records.MetricCount {
			continue
		}
		if op == "" {
			return Result{}, UserError("Every metric needs an 'operator': count, sum, average, min or max.")
		}
		if strings.TrimSpace(m.Field) == "" {
			return Result{}, UserErrorf("The metric '%s' needs a 'field'.", op)
		}
		f, err := fieldByRef(table, m.Field)
		if err != nil {
			return Result{}, err
		}
		spec.Metrics = append(spec.Metrics, records.AggregateMetric{Operator: op, FieldID: f.ID})
		labels = append(labels, op+"("+f.Name+")")
	}
	if in.Filter != nil {
		if spec.Filter, err = toFilter(table, in.Filter, 0); err != nil {
			return Result{}, err
		}
	}
	got, err := env.Records.Aggregate(ctx, env.Actor, table.ID, spec)
	if err != nil {
		return Result{}, err
	}
	sh := newShaper(table, true)
	lines := make([]groupLine, 0, len(got.Groups))
	for _, g := range got.Groups {
		line := groupLine{Count: g.Count}
		if len(groups) > 0 {
			line.Group = make(map[string]any, len(groups))
			for i, f := range groups {
				line.Group[f.Name] = sh.value(f, g.Values[i])
			}
		}
		if len(labels) > 0 {
			line.Metrics = make(map[string]any, len(labels))
			for i, label := range labels {
				line.Metrics[label] = g.Metrics[i]
			}
		}
		lines = append(lines, line)
	}
	res := Rows(lines)
	largeHint := ""
	if rows0, class, ok := env.sizeOf(ctx, table); ok && class == tablehealth.Large { // M7-D18
		largeHint = fmt.Sprintf("This table has %s. The counts are exact, and a count over the whole table takes time: "+
			"add a filter, on the time field for a time series.", aboutRecords(rows0))
	}
	res.hint = largeHint
	if got.Truncated {
		res = res.Truncated("More groups exist than 'limit' allows; the biggest (with 'bucket': the earliest) are shown. Narrow with a filter, or group by a field with fewer values.")
		res.hint = withNote(res.hint, largeHint)
	}
	return res, nil
}
