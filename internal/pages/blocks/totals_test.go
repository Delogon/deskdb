package blocks_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/pages/blocks"
	"github.com/Delogon/deskdb/internal/tables"
)

func TestTotalsChecks(t *testing.T) {
	products, lines, parts := uuid.New(), uuid.New(), uuid.New()
	pieces, linesOf := uuid.New(), uuid.New()
	quantity, gross, label, product, part, note := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	mass, price, name := uuid.New(), uuid.New(), uuid.New()
	link := func(target uuid.UUID) json.RawMessage {
		return json.RawMessage(`{"targetTableId":"` + target.String() + `"}`)
	}
	schema := &pages.Schema{Tables: map[uuid.UUID]tables.Table{
		products: {ID: products, Name: "Products", Fields: []tables.Field{
			{ID: pieces, Name: "Pieces", Type: fieldtypes.Number},
			{ID: linesOf, Name: "Lines", Type: fieldtypes.Link, Options: link(lines)},
		}},
		lines: {ID: lines, Name: "Lines", Fields: []tables.Field{
			{ID: quantity, Name: "Quantity", Type: fieldtypes.Number},
			{ID: gross, Name: "Gross", Type: fieldtypes.Formula, Options: json.RawMessage(`{"resultType":"number"}`)},
			{ID: label, Name: "Label", Type: fieldtypes.Formula, Options: json.RawMessage(`{"resultType":"text"}`)},
			{ID: product, Name: "Product", Type: fieldtypes.Link, Options: link(products)},
			{ID: part, Name: "Part", Type: fieldtypes.Link, Options: link(parts)},
			{ID: note, Name: "Note", Type: fieldtypes.Text},
		}},
		parts: {ID: parts, Name: "Parts", Fields: []tables.Field{
			{ID: mass, Name: "Mass", Type: fieldtypes.Number}, {ID: price, Name: "Price", Type: fieldtypes.Number},
			{ID: name, Name: "Name", Type: fieldtypes.Text},
		}},
	}}
	for what, c := range map[string]struct {
		change func(*blocks.TotalsProps)
		want   []string // path and code
	}{
		"smallest":        {func(*blocks.TotalsProps) {}, nil},
		"the other way":   {func(p *blocks.TotalsProps) { p.RecordLink, p.LinesLink = nil, &linesOf }, nil},
		"a formula":       {func(p *blocks.TotalsProps) { p.WeightField, p.DivideByField = gross, &pieces }, nil},
		"no link":         {func(p *blocks.TotalsProps) { p.RecordLink = nil }, []string{"props.linesLink invalid"}},
		"two links":       {func(p *blocks.TotalsProps) { p.LinesLink = &linesOf }, []string{"props.recordLink invalid"}},
		"wrong target":    {func(p *blocks.TotalsProps) { p.ItemsLink = product }, []string{"props.itemsLink field_type"}},
		"no link field":   {func(p *blocks.TotalsProps) { p.RecordLink = &note }, []string{"props.recordLink field_type"}},
		"a text formula":  {func(p *blocks.TotalsProps) { p.WeightField = label }, []string{"props.weightField field_type"}},
		"a text field":    {func(p *blocks.TotalsProps) { p.FieldIDs = []uuid.UUID{mass, name} }, []string{"props.fieldIds[1] field_type"}},
		"a foreign field": {func(p *blocks.TotalsProps) { p.FieldIDs = []uuid.UUID{quantity} }, []string{"props.fieldIds[0] unknown_field"}},
		"another record":  {func(p *blocks.TotalsProps) { p.Record = "line" }, []string{"props.record var_type"}},
		"negative": {func(p *blocks.TotalsProps) {
			p.Per, p.Fields = -1, []blocks.TotalsSetting{{FieldID: mass, Reference: -2}}
		}, []string{"props.fields[0].reference invalid", "props.per invalid"}},
		"twice in the groups": {func(p *blocks.TotalsProps) {
			p.Groups = []blocks.TotalsGroup{{Name: "A", FieldIDs: []uuid.UUID{mass, price}}, {Name: "", FieldIDs: []uuid.UUID{mass}}}
		}, []string{"props.groups[1].fieldIds[0] invalid", "props.groups[1].name invalid"}},
		"twice in the settings": {func(p *blocks.TotalsProps) {
			p.Fields = []blocks.TotalsSetting{{FieldID: mass, Unit: "kg"}, {FieldID: mass}}
		}, []string{"props.fields[1].fieldId invalid"}},
		"hide what": {func(p *blocks.TotalsProps) { p.Hide = "some" }, []string{"props.hide invalid"}},
	} {
		p := blocks.TotalsProps{TableID: products, Record: "chosen", LinesTableID: lines, RecordLink: &product,
			WeightField: quantity, ItemsLink: part, ItemsTableID: parts}
		c.change(&p)
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		doc := pages.Document{Version: 1,
			Variables: []pages.Variable{{Name: "chosen", Type: "record", TableID: &products}, {Name: "line", Type: "record", TableID: &lines}},
			Blocks:    []pages.Block{{ID: "b1", Type: "totals", W: 12, H: 4, Props: raw}},
		}
		var got []string
		problems := pages.Validate(doc, schema)
		for _, p := range problems {
			got = append(got, p.Path+" "+p.Code)
		}
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q: %+v", what, got, c.want, problems)
		}
	}
}
