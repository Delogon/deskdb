package blocks

import (
	"context"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/pages"
)

// ListProps are the properties of a list of records.
type ListProps struct {
	TableID  uuid.UUID   `json:"tableId" ref:"table" desc:"The table whose records are listed."`
	Title    string      `json:"title,omitempty" desc:"A title above the list, at most 100 characters."`
	FieldIDs []uuid.UUID `json:"fieldIds" ref:"field" of:"tableId" desc:"The columns, in order: 1 to 30 fields."`
	Filter   *api.Filter `json:"filter,omitempty" of:"tableId" desc:"Which records to show. A value can be a variable of the page."`
	Sort     []api.Sort  `json:"sort,omitempty" of:"tableId" desc:"The order."`
	PageSize int         `json:"pageSize,omitempty" min:"1" max:"100" default:"50" desc:"How many records to show at once."`
	Editable bool        `json:"editable,omitempty" desc:"Whether cells can be edited in the list, by people who may write the records."`
	Select   string      `json:"select,omitempty" ref:"variable" desc:"A record variable of the table. Clicking a row sets it."`
}

func init() {
	pages.Define(pages.Def[ListProps]{
		Name: "list", Summary: "The records of a table as rows, with chosen columns, a filter and an order.",
		Example: ListProps{TableID: exampleID(1), Title: "Open tasks", FieldIDs: []uuid.UUID{exampleID(2)}, PageSize: 20},
		Validate: func(c *pages.Check, p ListProps) {
			checkTitle(c, p.Title)
			checkFields(c, p.FieldIDs, 1, maxBlockFields)
			checkPageSize(c, p.PageSize, maxBlockPage)
			checkRecordVariable(c, "select", p.Select, p.TableID)
		},
		Data: func(ctx context.Context, r pages.DataRequest, p ListProps) (any, error) {
			return listData(ctx, r, p.TableID, p.FieldIDs, nil, p.Filter, p.Sort, p.PageSize)
		},
	})
}
