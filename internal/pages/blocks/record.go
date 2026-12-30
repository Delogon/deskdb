package blocks

import (
	"context"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/pages"
)

// RecordProps are the properties of a block with one record's fields.
type RecordProps struct {
	TableID      uuid.UUID   `json:"tableId" ref:"table" desc:"The table of the record."`
	Title        string      `json:"title,omitempty" desc:"A title above the record, at most 100 characters."`
	Record       string      `json:"record,omitempty" ref:"variable" desc:"A record variable of the table: the record it holds is shown. Give record or recordId."`
	RecordID     *uuid.UUID  `json:"recordId,omitempty" desc:"Always this record. Give record or recordId."`
	FieldIDs     []uuid.UUID `json:"fieldIds" ref:"field" of:"tableId" desc:"The fields, in order: 1 to 50."`
	ImageFieldID *uuid.UUID  `json:"imageFieldId,omitempty" ref:"field" of:"tableId" desc:"An attachment field whose images are shown large."`
	Layout       string      `json:"layout,omitempty" enum:"top,side" default:"top" desc:"Where the image stands: above the fields, or beside them on a wide screen."`
	Columns      int         `json:"columns,omitempty" min:"1" max:"2" default:"1" desc:"Columns of fields on a wide block."`
	HideEmpty    bool        `json:"hideEmpty,omitempty" desc:"Leave out the fields that are empty."`
	Editable     bool        `json:"editable,omitempty" desc:"Whether the fields can be edited, by people who may write the records."`
}

// RecordData is the answer of a record block: the record, or none while the
// variable is unset.
type RecordData struct {
	TableID  uuid.UUID    `json:"tableId"`
	FieldIDs []uuid.UUID  `json:"fieldIds"`
	Records  []api.Record `json:"records"`
}

const maxRecordFields = 50

func init() {
	pages.Define(pages.Def[RecordProps]{
		Name: "record", Summary: "One record with a large picture and its fields, like the page of an item.",
		Example: RecordProps{TableID: exampleID(1), RecordID: new(exampleID(2)), FieldIDs: []uuid.UUID{exampleID(3)}, Columns: 2},
		Validate: func(c *pages.Check, p RecordProps) {
			checkTitle(c, p.Title)
			if (p.Record == "") == (p.RecordID == nil) {
				c.Add("record", pages.CodeInvalid, "it needs record, a record variable, or recordId, and not both.")
			}
			checkRecordVariable(c, "record", p.Record, p.TableID)
			checkFields(c, p.FieldIDs, 1, maxRecordFields)
			checkFieldType(c, "imageFieldId", p.TableID, p.ImageFieldID, "an attachment", fieldtypes.Attachment)
			if p.Layout != "" && p.Layout != "top" && p.Layout != "side" {
				c.Add("layout", pages.CodeInvalid, "layout must be top or side.")
			}
			if p.Columns < 0 || p.Columns > 2 {
				c.Add("columns", pages.CodeInvalid, "columns must be 1 or 2.")
			}
		},
		Data: recordData,
	})
}

func recordData(ctx context.Context, r pages.DataRequest, p RecordProps) (any, error) {
	t, err := r.Table(ctx, p.TableID)
	if err != nil {
		return nil, err
	}
	out := RecordData{TableID: t.ID(), FieldIDs: []uuid.UUID{}, Records: []api.Record{}}
	var id uuid.UUID
	if p.RecordID != nil {
		id = *p.RecordID
	} else if chosen, ok := r.RecordID(p.Record); ok {
		id = chosen
	} else {
		return out, nil
	}
	fields := recordFields(t, p.FieldIDs, p.ImageFieldID)
	record, err := t.Record(ctx, id, fields)
	if err != nil {
		return nil, err
	}
	for _, field := range fields {
		if _, ok := t.Field(field); ok {
			out.FieldIDs = append(out.FieldIDs, field)
		}
	}
	out.Records = append(out.Records, record)
	return out, nil
}
