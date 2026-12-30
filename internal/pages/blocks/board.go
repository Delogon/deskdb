package blocks

import (
	"context"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/pages"
)

// BoardProps are the properties of a board: records as cards in columns.
type BoardProps struct {
	TableID      uuid.UUID   `json:"tableId" ref:"table" desc:"The table whose records are shown."`
	Title        string      `json:"title,omitempty" desc:"A title above the board, at most 100 characters."`
	GroupFieldID uuid.UUID   `json:"groupFieldId" ref:"field" of:"tableId" desc:"A single select or collaborator field: one column for each of its values."`
	FieldIDs     []uuid.UUID `json:"fieldIds,omitempty" ref:"field" of:"tableId" desc:"The fields on the cards, at most 30."`
	CoverFieldID *uuid.UUID  `json:"coverFieldId,omitempty" ref:"field" of:"tableId" desc:"An attachment field whose first image is the picture of a card."`
	Filter       *api.Filter `json:"filter,omitempty" of:"tableId" desc:"Which records to show. A value can be a variable of the page."`
	Sort         []api.Sort  `json:"sort,omitempty" of:"tableId" desc:"The order of the cards."`
	PageSize     int         `json:"pageSize,omitempty" min:"1" max:"200" default:"100" desc:"How many records to load at once."`
	Editable     bool        `json:"editable,omitempty" desc:"Whether cards can be moved between columns, by people who may write the records."`
	Select       string      `json:"select,omitempty" ref:"variable" desc:"A record variable of the table. Clicking a card sets it."`
}

const (
	defaultBoardPage = 100
	maxBoardPage     = 200
)

func init() {
	pages.Define(pages.Def[BoardProps]{
		Name: "board", Summary: "Records as cards in columns by a single select or collaborator field.",
		Example: BoardProps{TableID: exampleID(1), Title: "Tasks by status", GroupFieldID: exampleID(2), Editable: true},
		Validate: func(c *pages.Check, p BoardProps) {
			checkTitle(c, p.Title)
			checkFieldType(c, "groupFieldId", p.TableID, &p.GroupFieldID, "a single select or collaborator",
				fieldtypes.SingleSelect, fieldtypes.Collaborator)
			checkFields(c, p.FieldIDs, 0, maxBlockFields)
			checkFieldType(c, "coverFieldId", p.TableID, p.CoverFieldID, "an attachment", fieldtypes.Attachment)
			checkPageSize(c, p.PageSize, maxBoardPage)
			checkRecordVariable(c, "select", p.Select, p.TableID)
		},
		Data: boardData,
	})
}

func boardData(ctx context.Context, r pages.DataRequest, p BoardProps) (any, error) {
	t, err := r.Table(ctx, p.TableID)
	if err != nil {
		return nil, err
	}
	// Without the field of its columns there is no board.
	if _, ok := t.Field(p.GroupFieldID); !ok {
		return nil, pages.ErrNotAvailable
	}
	size := p.PageSize
	if size == 0 {
		size = defaultBoardPage
	}
	return listData(ctx, r, p.TableID, p.FieldIDs, []*uuid.UUID{&p.GroupFieldID, p.CoverFieldID}, p.Filter, p.Sort, size)
}
