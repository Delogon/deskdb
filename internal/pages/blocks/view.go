package blocks

import (
	"context"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/pages"
)

// ViewProps are the properties of a block that shows a view.
type ViewProps struct {
	TableID  uuid.UUID   `json:"tableId" ref:"table" desc:"The table of the view."`
	ViewID   uuid.UUID   `json:"viewId" ref:"view" desc:"A shared view of the table."`
	Filter   *api.Filter `json:"filter,omitempty" of:"tableId" desc:"Narrows the view further. A value can be a variable of the page."`
	PageSize int         `json:"pageSize,omitempty" min:"1" max:"100" default:"50" desc:"How many records to show at once."`
}

// ViewData is the answer of a view block.
type ViewData struct {
	TableID uuid.UUID `json:"tableId"`
	ViewID  uuid.UUID `json:"viewId"`
	Name    string    `json:"name"`
	Kind    string    `json:"kind"`
	// PersonalNotice says that the view uses personal data that the viewer
	// does not see, as api.View does.
	PersonalNotice bool `json:"personalNotice,omitempty"`
	// Filter is the block's filter, ready for the records API: a chart, a tree
	// and a network read their own records, and narrow them by it.
	Filter *api.Filter `json:"filter,omitempty"`
	// List is absent for a view that is not a list of records: a form, a
	// chart, a tree or a network.
	*pages.List
}

const maxViewPage = 100

func init() {
	pages.Define(pages.Def[ViewProps]{
		Name: "view", Summary: "A shared view of a table, with its filter, order and columns.",
		Example: ViewProps{TableID: exampleID(1), ViewID: exampleID(2), PageSize: 20},
		Validate: func(c *pages.Check, p ViewProps) {
			if table, ok := c.Schema.Views[p.ViewID]; ok && table != p.TableID {
				c.Add("viewId", pages.CodeUnknownView, "viewId names a view of another table than tableId. Name the view's own table.")
			}
			if p.PageSize < 0 || p.PageSize > maxViewPage {
				c.Add("pageSize", pages.CodeInvalid, "pageSize must be 1 to %d.", maxViewPage)
			}
		},
		Data: viewData,
	})
}

func viewData(ctx context.Context, r pages.DataRequest, p ViewProps) (any, error) {
	t, err := r.Table(ctx, p.TableID)
	if err != nil {
		return nil, err
	}
	view, err := t.View(ctx, p.ViewID)
	if err != nil {
		return nil, err
	}
	out := ViewData{TableID: t.ID(), ViewID: view.ID, Name: view.Name, Kind: view.Kind, PersonalNotice: view.PersonalNotice}
	if !view.IsList() {
		out.Filter = t.Bound(p.Filter)
		return out, nil
	}
	out.List, err = t.Page(ctx, pages.ListQuery{View: view, Filter: p.Filter, Limit: p.PageSize, Cursor: r.Cursor})
	return out, err
}

// exampleID is a made-up id for the examples of the catalogue.
func exampleID(n byte) uuid.UUID {
	return uuid.UUID{6: 0x70, 8: 0x80, 15: n}
}
