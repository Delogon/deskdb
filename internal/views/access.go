package views

import (
	"context"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db"
)

// A saved view may name a field that granular permissions hide from the
// member who reads it: an owner's shared view that filters by a salary, or a
// personal view saved before the rule. The member gets the view without
// those parts (docs/PERMISSIONS.md), so not even the id of a hidden field, or
// the value a filter compares it with, reaches them.

// narrowViews removes the parts of each view's configuration that name a
// field the user may not see in the table.
func (s *Service) narrowViews(ctx context.Context, q db.Querier, tableID, userID uuid.UUID, list []api.View) ([]api.View, error) {
	v, err := s.tables.Visibility(ctx, q, userID, tableID)
	if err != nil {
		return nil, err
	}
	if !v.Narrows() {
		return list, nil
	}
	for i := range list {
		// A view that names personal data the member may not see gets a
		// notice, so the app can say why it looks wider than intended
		// (M6-A19).
		list[i].PersonalNotice = mentions(list[i].Config, func(id uuid.UUID) bool { return v.Personal(id) && !v.Field(id) })
		list[i].Config = NarrowConfig(list[i].Config, v.Field)
	}
	return list, nil
}

// mentions reports whether anything in the configuration is, or is keyed by,
// the id of a field the predicate selects.
func mentions(config any, selected func(uuid.UUID) bool) bool {
	check := func(text string) bool {
		if len(text) != 36 {
			return false
		}
		id, err := uuid.Parse(text)
		return err == nil && selected(id)
	}
	switch v := config.(type) {
	case string:
		return check(v)
	case []any:
		for _, item := range v {
			if mentions(item, selected) {
				return true
			}
		}
	case map[string]any:
		for key, item := range v {
			if check(key) || mentions(item, selected) {
				return true
			}
		}
	}
	return false
}

// NarrowConfig returns a view configuration without what names a hidden field.
// The props of a page block are narrowed the same way.
// At the top level only the setting that names one goes; below it, an object
// that names a hidden field in one of its values goes as a whole (a filter
// condition, a sort, a form question), a key that is a hidden field's id goes
// (a column width), and so does a list item that is one.
func NarrowConfig(config any, visible func(uuid.UUID) bool) any {
	top, ok := config.(map[string]any)
	if !ok {
		return config
	}
	out := make(map[string]any, len(top))
	for key, value := range top {
		if names(key, visible) {
			continue
		}
		kept, keep := narrowValue(value, visible)
		if keep {
			out[key] = kept
		}
	}
	return out
}

// names reports whether text is the id of a field that is not visible.
func names(text string, visible func(uuid.UUID) bool) bool {
	if len(text) != 36 {
		return false
	}
	id, err := uuid.Parse(text)
	return err == nil && !visible(id)
}

// narrowValue returns the value without what names a hidden field, and false
// when the value itself is about one.
func narrowValue(value any, visible func(uuid.UUID) bool) (any, bool) {
	switch v := value.(type) {
	case string:
		return v, !names(v, visible)
	case []any:
		out := make([]any, 0, len(v))
		for _, item := range v {
			if kept, keep := narrowValue(item, visible); keep {
				out = append(out, kept)
			}
		}
		return out, true
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			if names(key, visible) {
				continue
			}
			if s, ok := item.(string); ok && names(s, visible) {
				return nil, false
			}
			kept, keep := narrowValue(item, visible)
			if keep {
				out[key] = kept
			}
		}
		return out, true
	default:
		return value, true
	}
}
