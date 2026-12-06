package views

import "github.com/Delogon/deskdb/internal/tables"

// chartConfig is the configuration of a chart view. M7-D10 fills it; the wave 2
// contract commit leaves it empty, so a chart view saves and loads with no
// settings of its own.
type chartConfig struct{}

// normalizeChart checks a chart view's settings against the table's fields.
func normalizeChart(_ tables.Table, _ *chartConfig) error { return nil }
