package blocks

import (
	"context"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/pages"
)

// GalleryProps are the properties of a gallery: records as cards with a picture.
type GalleryProps struct {
	TableID      uuid.UUID   `json:"tableId" ref:"table" desc:"The table whose records are shown."`
	Title        string      `json:"title,omitempty" desc:"A title above the gallery, at most 100 characters."`
	TitleFieldID *uuid.UUID  `json:"titleFieldId,omitempty" ref:"field" of:"tableId" desc:"The field that names a card. Leave out for the primary field."`
	ImageFieldID *uuid.UUID  `json:"imageFieldId,omitempty" ref:"field" of:"tableId" desc:"An attachment field whose first image is the picture of a card."`
	FieldIDs     []uuid.UUID `json:"fieldIds,omitempty" ref:"field" of:"tableId" desc:"Up to 4 fields under the title."`
	Fit          string      `json:"fit,omitempty" enum:"cover,contain" default:"cover" desc:"cover fills the picture area, contain shows the whole image."`
	Filter       *api.Filter `json:"filter,omitempty" of:"tableId" desc:"Which records to show. A value can be a variable of the page."`
	Sort         []api.Sort  `json:"sort,omitempty" of:"tableId" desc:"The order."`
	PageSize     int         `json:"pageSize,omitempty" min:"1" max:"100" default:"50" desc:"How many records to show at once."`
	Select       string      `json:"select,omitempty" ref:"variable" desc:"A record variable of the table. Clicking a card sets it."`
}

const maxGalleryFields = 4

func init() {
	pages.Define(pages.Def[GalleryProps]{
		Name: "gallery", Summary: "Records as cards with a picture, a title and up to four fields.",
		Example: GalleryProps{TableID: exampleID(1), ImageFieldID: new(exampleID(2)), FieldIDs: []uuid.UUID{exampleID(3)}},
		Validate: func(c *pages.Check, p GalleryProps) {
			checkTitle(c, p.Title)
			checkFieldType(c, "imageFieldId", p.TableID, p.ImageFieldID, "an attachment", fieldtypes.Attachment)
			checkFields(c, p.FieldIDs, 0, maxGalleryFields)
			checkPageSize(c, p.PageSize, maxBlockPage)
			checkRecordVariable(c, "select", p.Select, p.TableID)
			if p.Fit != "" && p.Fit != "cover" && p.Fit != "contain" {
				c.Add("fit", pages.CodeInvalid, "fit must be cover or contain.")
			}
		},
		Data: func(ctx context.Context, r pages.DataRequest, p GalleryProps) (any, error) {
			return listData(ctx, r, p.TableID, p.FieldIDs, []*uuid.UUID{p.TitleFieldID, p.ImageFieldID}, p.Filter, p.Sort, p.PageSize)
		},
	})
}
