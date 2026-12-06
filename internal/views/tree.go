package views

import (
	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// treeConfig is the configuration of a tree view (M7-D11): the link field that
// holds each record's parent. Sorting among siblings, filters and columns are
// the grid settings of the same view.
type treeConfig struct {
	// HierarchyFieldID is a link field of this table that is marked as a
	// hierarchy (fieldtypes.IsHierarchy).
	HierarchyFieldID uuid.UUID `json:"hierarchyFieldId"`
}

// normalizeTree checks a tree view's settings against the table's fields.
func normalizeTree(t tables.Table, cfg *treeConfig) error {
	for _, f := range t.Fields {
		if f.ID != cfg.HierarchyFieldID {
			continue
		}
		if f.Type == fieldtypes.Link && fieldtypes.IsHierarchy(f.Options) {
			return nil
		}
		break
	}
	return kernel.Invalid("Choose a link field of this table that is marked as a hierarchy for the tree.")
}
