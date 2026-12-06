package mcp

import (
	"context"
	"strings"

	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
)

const (
	defaultGroupLimit = 50
	maxGroupLimit     = 200
)

// MetricSpec is one number to compute for every group.
type MetricSpec struct {
	Operator string `json:"operator" enum:"count,sum,average,min,max" desc:"count needs no field. sum and average need a number field; min and max a number or date field."`
	Field    string `json:"field,omitempty" desc:"Field name or id. Not used by count."`
}

type aggregateInput struct {
	Base    string       `json:"base,omitempty" desc:"Name or id of the base. May be left out when the table is given by id or its name is unique."`
	Table   string       `json:"table" desc:"Name or id of the table."`
	GroupBy []string     `json:"groupBy,omitempty" desc:"Up to two fields (names or ids) to group by. Leave out for one total over all matching records."`
	Metrics []MetricSpec `json:"metrics,omitempty" desc:"What to compute for each group, besides the record count that every group has."`
	Filter  *FilterNode  `json:"filter,omitempty" desc:"Only count records that match. Same filter tree as deskdb_query_records."`
	Search  string       `json:"search,omitempty" desc:"Only records with this text in a text field."`
	Limit   int          `json:"limit,omitempty" min:"1" max:"200" default:"50" desc:"How many groups to return, the biggest first."`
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
			"Groups come biggest first. Pass the same filter tree as deskdb_query_records to narrow what is counted.",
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
	case limit < 0 || limit > maxGroupLimit:
		return Result{}, UserErrorf("'limit' must be between 1 and %d (default %d).", maxGroupLimit, defaultGroupLimit)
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
		if typ, ok := env.Tables.FieldType(f.Type); ok && !typ.Sortable() {
			return Result{}, UserErrorf("Field '%s' (type %s) cannot be grouped. Group by a text, number, select, date or checkbox field.", f.Name, f.Type)
		}
		groups = append(groups, f)
		spec.GroupFields = append(spec.GroupFields, f.ID)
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
	if got.Truncated {
		res = res.Truncated("More groups exist than 'limit' allows; the biggest are shown. Narrow with a filter, or group by a field with fewer values.")
	}
	return res, nil
}
