package pages

import (
	"encoding/json"
	"slices"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
)

// Values are the values of page variables by name, as JSON.
type Values map[string]json.RawMessage

// varRef is {"var": "name"} in the place of a value.
type varRef struct {
	Var string `json:"var"`
}

// VarName returns the variable that a filter value names, if it is one.
func VarName(value any) (string, bool) {
	switch v := value.(type) {
	case map[string]any:
		name, ok := v["var"].(string)
		return name, ok && len(v) == 1
	case varRef:
		return v.Var, true
	}
	return "", false
}

// binder puts the values of variables into filters.
//
// A condition whose variable is unset matches everything, and so do an "or"
// with such a condition and a group left without conditions. A value is
// fitted to the field it is compared with:
//
//   - a date or a range compared with a date and time stands for whole days in
//     the workspace's time zone, and now compared with a date for today;
//   - with a range, "is" means within it, "is not" outside it, and the other
//     comparisons look at its start or its end;
//   - several chosen options match any of them, or none of them when the
//     condition is negative.
type binder struct {
	vars Values
	// types are the variables' types by name, the built-in ones included.
	types map[string]string
	// days says when a day begins and ends in the workspace's time zone.
	days map[string]daySpan
}

// daySpan is a day as two moments: its start, and that of the next day.
type daySpan struct{ start, end string }

// dateRange is the value of a dateRange variable. An open end is absent.
type dateRange struct {
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// bind returns the filter with values in the place of its variables; nil
// matches everything. The filter given is not changed.
func (b binder) bind(t tables.Table, f *api.Filter) *api.Filter {
	if f == nil {
		return nil
	}
	if len(f.Args) == 0 {
		name, ok := VarName(f.Value)
		if !ok {
			return f
		}
		return b.condition(t, *f, name)
	}
	args := make([]api.Filter, 0, len(f.Args))
	for i := range f.Args {
		arg := b.bind(t, &f.Args[i])
		switch {
		case arg != nil:
			args = append(args, *arg)
		case f.Operator == "or":
			return nil
		}
	}
	return group(f.Operator, args)
}

// group joins conditions; without any it is nil.
func group(operator string, args []api.Filter) *api.Filter {
	if len(args) == 0 {
		return nil
	}
	return &api.Filter{Operator: operator, Args: args}
}

func (b binder) condition(t tables.Table, f api.Filter, name string) *api.Filter {
	raw, set := b.vars[name]
	var value any
	if !set || kernel.Unmarshal(raw, &value) != nil || value == nil {
		return nil
	}
	if list, ok := value.([]any); ok {
		return anyOf(f, list)
	}
	granularity := ""
	if f.FieldID != nil {
		if field, ok := t.Field(*f.FieldID); ok {
			granularity = records.DateGranularity(field)
		}
	}
	switch {
	case granularity == "":
	case name == VarNow:
		if granularity == "date" {
			return b.condition(t, f, VarToday)
		}
	case b.types[name] == VarDateRange:
		var span dateRange
		if json.Unmarshal(raw, &span) != nil {
			return nil
		}
		return b.within(f, span, granularity)
	case b.types[name] == VarDate && granularity == "moment":
		day, _ := value.(string)
		return b.within(f, dateRange{From: day, To: day}, granularity)
	}
	f.Value = value
	return &f
}

// anyOf compares a field with several options.
func anyOf(f api.Filter, options []any) *api.Filter {
	operator := "or"
	if f.Operator == string(fieldtypes.OpNeq) || f.Operator == string(fieldtypes.OpNotContains) {
		operator = "and"
	}
	args := make([]api.Filter, len(options))
	for i, option := range options {
		args[i] = f
		args[i].Value = option
	}
	return group(operator, args)
}

// within compares a date field with a range of days.
func (b binder) within(f api.Filter, span dateRange, granularity string) *api.Filter {
	compare := func(op fieldtypes.Operator, value string) api.Filter {
		return api.Filter{Operator: string(op), FieldID: f.FieldID, Value: value}
	}
	// The four edges, each absent when that end of the range is open.
	edge := func(day string, onDate, onMoment fieldtypes.Operator, moment func(daySpan) string) []api.Filter {
		if day == "" {
			return nil
		}
		if granularity == "date" {
			return []api.Filter{compare(onDate, day)}
		}
		return []api.Filter{compare(onMoment, moment(b.days[day]))}
	}
	start := func(d daySpan) string { return d.start }
	end := func(d daySpan) string { return d.end }
	notBefore := edge(span.From, fieldtypes.OpGte, fieldtypes.OpGte, start)
	before := edge(span.From, fieldtypes.OpLt, fieldtypes.OpLt, start)
	notAfter := edge(span.To, fieldtypes.OpLte, fieldtypes.OpLt, end)
	after := edge(span.To, fieldtypes.OpGt, fieldtypes.OpGte, end)

	switch fieldtypes.Operator(f.Operator) {
	case fieldtypes.OpEq:
		return group("and", slices.Concat(notBefore, notAfter))
	case fieldtypes.OpNeq:
		outside := slices.Concat(before, after)
		if len(outside) == 0 {
			return nil
		}
		// As for any "is not", an empty value is not in the range.
		return group("or", append(outside, api.Filter{Operator: string(fieldtypes.OpIsEmpty), FieldID: f.FieldID}))
	case fieldtypes.OpGte:
		return group("and", notBefore)
	case fieldtypes.OpLt:
		return group("and", before)
	case fieldtypes.OpLte:
		return group("and", notAfter)
	case fieldtypes.OpGt:
		return group("and", after)
	}
	return &f // a test for empty takes no value
}
