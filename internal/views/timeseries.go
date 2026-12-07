package views

// M7-D07: the views of a time series table. A time series has no links, so
// tree and network views (which follow links) are refused; a Kanban board
// stacks by a series field, a single select, since the time and the other
// values of a reading are not what it is sorted into.

import (
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

func checkTimeSeriesView(t tables.Table, kind string, kanban *kanbanConfig) error {
	if !t.IsTimeSeries() {
		return nil
	}
	switch kind {
	case KindTree, KindNetwork:
		return kernel.Invalid("A time series table has no links to draw a tree or a network from. Use a grid, a chart or a calendar.")
	}
	if kanban != nil {
		for _, id := range t.Storage.SeriesFieldIDs {
			if f, ok := t.Unrestricted().Field(id); ok && id == kanban.StackFieldID && f.Type == fieldtypes.SingleSelect {
				return nil
			}
		}
		return kernel.Invalid("A Kanban board of a time series table stacks by a series field that is a single select.")
	}
	return nil
}

// timeFieldOptional is t's fields with the time field of a time series not
// required: a form need not ask for it, since a reading without a time is
// one of now.
func timeFieldOptional(t tables.Table) []tables.Field {
	if !t.IsTimeSeries() {
		return t.Fields
	}
	out := make([]tables.Field, len(t.Fields))
	for i, f := range t.Fields {
		if t.IsTimeField(f.ID) {
			f.Required = false
		}
		out[i] = f
	}
	return out
}
