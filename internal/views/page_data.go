package views

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
)

// Saved is a shared view as somebody who may see a table gets it: what names
// a field they may not see is left out, as in the app (docs/PERMISSIONS.md).
type Saved struct {
	View api.View
	// Fields are the columns the view shows, in its order.
	Fields []uuid.UUID
	Filter *api.Filter
	// FilterIncomplete says that Filter lost a condition on a field that the
	// person does not see or that is gone.
	FilterIncomplete bool
	// Sorts has the groups of a grid or a list first, as the app orders its records.
	Sorts  []api.Sort
	Search string
}

// LoadShared reads a shared view of a table that the caller has authorized:
// t is the table as that person sees it. A personal view is not found.
func LoadShared(ctx context.Context, q db.Querier, t tables.Table, viewID uuid.UUID) (Saved, error) {
	v, err := scanView(q.QueryRow(ctx, `
		SELECT `+viewColumns+` FROM deskdb.views
		WHERE id = $1 AND table_id = $2 AND owner_user_id IS NULL AND deleted_at IS NULL`, viewID, t.ID))
	if err != nil {
		return Saved{}, err
	}
	var cfg gridConfig
	if len(v.Config) > 0 {
		if err := kernel.Unmarshal(v.Config, &cfg); err != nil {
			return Saved{}, fmt.Errorf("views: read configuration: %w", err)
		}
	}
	out := Saved{View: toAPI(v), Filter: records.VisibleFilter(t, cfg.Filter), Search: cfg.Search,
		FilterIncomplete: !records.FilterVisible(t, cfg.Filter)}
	out.View.PersonalNotice = mentions(out.View.Config, func(id uuid.UUID) bool {
		return t.Access.IsPersonal(id) && !t.Access.FieldVisible(id)
	})
	out.View.Config = NarrowConfig(out.View.Config, t.Access.FieldVisible)

	// Columns: the fields in the order of the view, then the others. A field
	// that comes in a reduced form is a column like any other.
	left := map[uuid.UUID]bool{}
	for _, f := range t.ListedFields() {
		left[f.ID] = true
	}
	for _, id := range parseIDs(cfg.Columns.Hidden) {
		delete(left, id)
	}
	take := func(id uuid.UUID) {
		if left[id] {
			delete(left, id)
			out.Fields = append(out.Fields, id)
		}
	}
	for _, id := range parseIDs(cfg.Columns.Order) {
		take(id)
	}
	for _, f := range t.ListedFields() {
		take(f.ID)
	}

	sorts := cfg.Sorts
	if v.Kind == KindGrid || v.Kind == KindList {
		sorts = append(append([]gridSort{}, cfg.Groups...), sorts...)
	}
	seen := map[uuid.UUID]bool{}
	for _, s := range sorts {
		if id, err := uuid.Parse(s.FieldID); err == nil && !seen[id] {
			seen[id] = true
			out.Sorts = append(out.Sorts, api.Sort{FieldID: id, Direction: s.Direction})
		}
	}
	out.Sorts = records.VisibleSorts(t, out.Sorts)
	return out, nil
}

func parseIDs(list []string) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(list))
	for _, text := range list {
		if id, err := uuid.Parse(text); err == nil {
			out = append(out, id)
		}
	}
	return out
}
