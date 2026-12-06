package views

import (
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

func TestCheckTimeSeriesView(t *testing.T) {
	tableID, timeID, deviceID, siteID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	series := tables.Table{
		ID: tableID, WorkspaceID: uuid.New(),
		Fields: []tables.Field{
			{ID: timeID, TableID: tableID, Name: "Time", Type: fieldtypes.DateTime, IsPrimary: true, Required: true},
			{ID: deviceID, TableID: tableID, Name: "Device", Type: fieldtypes.SingleSelect, Ordinal: 1},
			{ID: siteID, TableID: tableID, Name: "Site", Type: fieldtypes.Text, Ordinal: 2},
		},
		Storage: tables.Storage{Kind: tables.StorageTimeSeries, TimeFieldID: &timeID, SeriesFieldIDs: []uuid.UUID{deviceID, siteID}},
	}
	standard := series
	standard.Storage = tables.Storage{Kind: tables.StorageStandard}

	cases := []struct {
		name   string
		table  tables.Table
		kind   string
		kanban *kanbanConfig
		ok     bool
	}{
		{"grid", series, KindGrid, nil, true},
		{"tree refused", series, KindTree, nil, false},
		{"network refused", series, KindNetwork, nil, false},
		{"tree on a standard table", standard, KindTree, nil, true},
		{"kanban on a series single select", series, KindKanban, &kanbanConfig{StackFieldID: deviceID}, true},
		{"kanban on a series text field", series, KindKanban, &kanbanConfig{StackFieldID: siteID}, false},
		{"kanban on the time", series, KindKanban, &kanbanConfig{StackFieldID: timeID}, false},
	}
	for _, c := range cases {
		err := checkTimeSeriesView(c.table, c.kind, c.kanban)
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok %v", c.name, err, c.ok)
		}
	}
}
