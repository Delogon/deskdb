package blocks

import (
	"encoding/json"
	"slices"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/pages"
)

// What the chart and the metric block share.

// Aggregate is one number over records.
type Aggregate struct {
	Fn      string     `json:"fn" enum:"count,sum,average,min,max" desc:"count counts records; the others read a number field."`
	FieldID *uuid.UUID `json:"fieldId,omitempty" ref:"field" of:"tableId" desc:"The number field of sum, average, min and max. Not used by count."`
}

const fnCount = "count"

var aggregateFns = []string{fnCount, "sum", "average", "min", "max"}

// checkAggregate reports what is wrong with one number, at path.
func checkAggregate(c *pages.Check, path string, tableID uuid.UUID, a Aggregate) {
	switch {
	case !slices.Contains(aggregateFns, a.Fn):
		c.Add(path+".fn", pages.CodeInvalid, "%s.fn must be count, sum, average, min or max.", path)
	case a.Fn == fnCount:
		if a.FieldID != nil {
			c.Add(path+".fieldId", pages.CodeInvalid, "%s.fn count counts records. Remove fieldId.", path)
		}
	case a.FieldID == nil:
		c.Add(path+".fieldId", pages.CodeInvalid, "%s.fn %s needs the fieldId of a number field.", path, a.Fn)
	default:
		f, ok := c.Field(tableID, *a.FieldID)
		if ok && !isNumberField(f.Type, f.Options, f.IsDerived()) {
			c.Add(path+".fieldId", pages.CodeFieldType, "%s.fieldId names %q, which is not a number field.", path, f.Name)
		}
	}
}

func (a Aggregate) metric() pages.AggregateMetric {
	m := pages.AggregateMetric{Operator: a.Fn}
	if a.FieldID != nil && a.Fn != fnCount {
		m.FieldID = *a.FieldID
	}
	return m
}

// resultType is what a formula computes, "" for any other field.
func resultType(typ fieldtypes.ID, options json.RawMessage) string {
	var o fieldtypes.FormulaOptions
	if typ == fieldtypes.Formula {
		_ = json.Unmarshal(options, &o)
	}
	return o.ResultType
}

func isNumberField(typ fieldtypes.ID, options json.RawMessage, derived bool) bool {
	switch typ {
	case fieldtypes.Number, fieldtypes.Rating, fieldtypes.AutoNumber:
		return true
	}
	return !derived && resultType(typ, options) == "number"
}

// isDateField says whether a field holds a day or a time, and whether it holds
// a day only.
func isDateField(typ fieldtypes.ID, options json.RawMessage, derived bool) (date, dayOnly bool) {
	switch typ {
	case fieldtypes.Date:
		return true, true
	case fieldtypes.DateTime, fieldtypes.CreatedTime, fieldtypes.LastModifiedTime:
		return true, false
	}
	if derived {
		return false, false
	}
	r := resultType(typ, options)
	return r == "date" || r == "date and time", r == "date"
}

// allOf joins conditions; nil ones are left out.
func allOf(filters ...*api.Filter) *api.Filter {
	var args []api.Filter
	for _, f := range filters {
		if f != nil {
			args = append(args, *f)
		}
	}
	switch len(args) {
	case 0:
		return nil
	case 1:
		return &args[0]
	}
	return &api.Filter{Operator: "and", Args: args}
}

// builtin is the value of the page's variable today or now.
func builtin(r pages.DataRequest, name string) string {
	var s string
	_ = json.Unmarshal(r.Vars[name], &s)
	return s
}
