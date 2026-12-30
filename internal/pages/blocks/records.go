package blocks

import (
	"context"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/pages"
)

// What the blocks that show records share.

const (
	maxBlockTitle  = 100
	maxBlockFields = 30
	maxBlockPage   = 100
)

// RecordsData is the answer of a block that shows the records of a table.
type RecordsData struct {
	TableID uuid.UUID `json:"tableId"`
	*pages.List
}

func checkTitle(c *pages.Check, title string) {
	if utf8.RuneCountInString(title) > maxBlockTitle {
		c.Add("title", pages.CodeInvalid, "title must have at most %d characters.", maxBlockTitle)
	}
}

func checkPageSize(c *pages.Check, size, largest int) {
	if size < 0 || size > largest {
		c.Add("pageSize", pages.CodeInvalid, "pageSize must be 1 to %d.", largest)
	}
}

// checkFields checks a list of fields: how many, and none twice.
func checkFields(c *pages.Check, ids []uuid.UUID, least, most int) {
	if len(ids) < least || len(ids) > most {
		c.Add("fieldIds", pages.CodeInvalid, "fieldIds must name %d to %d fields.", least, most)
		return
	}
	for i, id := range ids {
		if slices.Contains(ids[:i], id) {
			c.Add(fmt.Sprintf("fieldIds[%d]", i), pages.CodeInvalid, "a field is listed twice.")
		}
	}
}

// checkFieldType checks that the field a property names is of one of the
// types. A field that does not exist is reported by its reference.
func checkFieldType(c *pages.Check, path string, tableID uuid.UUID, fieldID *uuid.UUID, what string, types ...fieldtypes.ID) {
	if fieldID == nil {
		return
	}
	if f, ok := c.Field(tableID, *fieldID); ok && !slices.Contains(types, f.Type) {
		c.Add(path, pages.CodeFieldType, "the field %q is not %s. Choose %s field.", f.Name, what, what)
	}
}

// checkRecordVariable checks that a property names a record variable of the
// block's table.
func checkRecordVariable(c *pages.Check, path, name string, tableID uuid.UUID) {
	if name == "" {
		return
	}
	v, ok := c.Variables[name]
	if !ok {
		return // the reference reports it
	}
	if v.Type != pages.VarRecord || v.TableID == nil || *v.TableID != tableID {
		c.Add(path, pages.CodeVarType, "the variable %q is not a record variable of the block's table.", name)
	}
}

// recordFields are the fields to read: the primary field, which names each
// record, and then the chosen ones. What the viewer does not see is left out
// when the records are read.
func recordFields(t *pages.Table, ids []uuid.UUID, more ...*uuid.UUID) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(ids)+len(more)+1)
	if id, ok := t.Primary(); ok {
		out = append(out, id)
	}
	for _, id := range more {
		if id != nil {
			out = append(out, *id)
		}
	}
	return append(out, ids...)
}

// listData reads a page of a table's records for a block.
func listData(ctx context.Context, r pages.DataRequest, tableID uuid.UUID, fields []uuid.UUID, more []*uuid.UUID,
	filter *api.Filter, sort []api.Sort, size int) (RecordsData, error) {
	t, err := r.Table(ctx, tableID)
	if err != nil {
		return RecordsData{}, err
	}
	list, err := t.Page(ctx, pages.ListQuery{
		Fields: recordFields(t, fields, more...), Filter: filter, Sort: sort, Limit: size, Cursor: r.Cursor, Count: true,
	})
	return RecordsData{TableID: t.ID(), List: list}, err
}
