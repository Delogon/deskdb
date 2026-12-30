package views

import (
	"encoding/json"
	"slices"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
)

// A formula that starts to read a lookup or a rollup becomes a derived one: it
// can no longer be sorted, filtered, grouped or summarised. A view that did so
// keeps its stored configuration, and every reader leaves those parts out: the
// app (normalizeViewConfig in web/src/lib/viewConfig.ts), exports and agents
// (records.VisibleFilter and VisibleSorts). A shared link is the exception:
// its filter decides what strangers see, so the page refuses to load rather
// than show more records. Saving a view names the field that does not fit.

// dropDerivedUses removes from a stored configuration what derived fields no
// longer support. A template or a fork of a base may hold such a view, and
// its import checks a configuration as strictly as saving does.
func dropDerivedUses(t tables.Table, raw json.RawMessage) (json.RawMessage, error) {
	if !slices.ContainsFunc(t.Fields, tables.Field.IsDerived) {
		return raw, nil
	}
	var cfg gridConfig
	if err := kernel.Unmarshal(raw, &cfg); err != nil {
		return nil, kernel.Invalid("The view configuration is not valid.")
	}
	derived := func(id uuid.UUID) bool {
		f, ok := t.Field(id)
		return ok && f.IsDerived()
	}
	used := func(s gridSort) bool {
		id, err := uuid.Parse(s.FieldID)
		return err == nil && derived(id)
	}
	cfg.Sorts = slices.DeleteFunc(cfg.Sorts, used)
	cfg.Groups = slices.DeleteFunc(cfg.Groups, used)
	cfg.Filter = withoutDerived(cfg.Filter, derived)
	cfg.Summaries = slices.DeleteFunc(cfg.Summaries, func(c api.ColumnSummary) bool {
		return c.Operator != records.MetricCount && derived(c.FieldID)
	})
	rules := cfg.ColorRules[:0:0]
	for _, rule := range cfg.ColorRules {
		had := rule.Filter != nil
		if rule.Filter = withoutDerived(rule.Filter, derived); rule.Filter != nil || !had {
			rules = append(rules, rule)
		}
	}
	cfg.ColorRules = rules
	if c := cfg.Chart; c != nil && (derived(c.X.FieldID) || slices.ContainsFunc(c.Y, func(m chartMetric) bool {
		return m.FieldID != nil && derived(*m.FieldID)
	})) {
		// The chart asks for its fields again.
		cfg.Chart = nil
	}
	return json.Marshal(cfg)
}

// withoutDerived returns the filter without its conditions on derived fields,
// or nil when nothing is left. Conditions on fields the table does not have
// stay, for the check that refuses them.
func withoutDerived(f *api.Filter, derived func(uuid.UUID) bool) *api.Filter {
	if f == nil || (f.FieldID != nil && derived(*f.FieldID)) {
		return nil
	}
	if len(f.Args) == 0 {
		return f
	}
	out := *f
	out.Args = nil
	for i := range f.Args {
		if kept := withoutDerived(&f.Args[i], derived); kept != nil {
			out.Args = append(out.Args, *kept)
		}
	}
	if len(out.Args) == 0 {
		return nil
	}
	return &out
}
