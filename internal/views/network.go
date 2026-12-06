package views

import "github.com/Delogon/deskdb/internal/tables"

// networkConfig is the configuration of a network view. M7-D11 fills it; the wave 2
// contract commit leaves it empty, so a network view saves and loads with no
// settings of its own.
type networkConfig struct{}

// normalizeNetwork checks a network view's settings against the table's fields.
func normalizeNetwork(_ tables.Table, _ *networkConfig) error { return nil }
