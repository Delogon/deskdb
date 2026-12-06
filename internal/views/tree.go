package views

import "github.com/Delogon/deskdb/internal/tables"

// treeConfig is the configuration of a tree view. M7-D11 fills it; the wave 2
// contract commit leaves it empty, so a tree view saves and loads with no
// settings of its own.
type treeConfig struct{}

// normalizeTree checks a tree view's settings against the table's fields.
func normalizeTree(_ tables.Table, _ *treeConfig) error { return nil }
