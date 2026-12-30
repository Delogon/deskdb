package blocks

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/pages"
)

// TotalsProps are the properties of a totals block: weighted sums over the
// lines of one record, such as the mass and the cost of a product from its
// bill of materials.
type TotalsProps struct {
	Label         string          `json:"label,omitempty" desc:"A heading for the block, at most 100 characters."`
	TableID       uuid.UUID       `json:"tableId" ref:"table" desc:"The table of the record, for example Products."`
	Record        string          `json:"record" ref:"variable" desc:"A record variable of that table: the record whose lines are added up. For a fixed record, give the variable a default."`
	LinesTableID  uuid.UUID       `json:"linesTableId" ref:"table" desc:"The table of the lines, for example Bill of materials."`
	LinesLink     *uuid.UUID      `json:"linesLink,omitempty" ref:"field" of:"tableId" desc:"The link of the record's table to its lines. Set this or recordLink."`
	RecordLink    *uuid.UUID      `json:"recordLink,omitempty" ref:"field" of:"linesTableId" desc:"The link of the lines to their record. Set this or linesLink."`
	WeightField   uuid.UUID       `json:"weightField" ref:"field" of:"linesTableId" desc:"What each line counts: a number field, or a formula with a number, for example Quantity."`
	ItemsLink     uuid.UUID       `json:"itemsLink" ref:"field" of:"linesTableId" desc:"The link of a line to its item, for example Part."`
	ItemsTableID  uuid.UUID       `json:"itemsTableId" ref:"table" desc:"The table of the items, for example Parts."`
	FieldIDs      []uuid.UUID     `json:"fieldIds,omitempty" ref:"field" of:"itemsTableId" desc:"The number fields of the items to add up, in order. Leave out for all of them, in the order of the table."`
	Per           float64         `json:"per,omitempty" default:"1" desc:"What the numbers of an item are for: 100 for a price per 100 pieces. Every total is divided by it."`
	DivideByField *uuid.UUID      `json:"divideByField,omitempty" ref:"field" of:"tableId" desc:"A number of the record that the totals are also divided by, for example the pieces of a batch."`
	UnitLabel     string          `json:"unitLabel,omitempty" desc:"What the column of the divided amounts says, for example Per piece. At most 40 characters."`
	Groups        []TotalsGroup   `json:"groups,omitempty" desc:"Headings for the fields, at most 30, in order. All but the first are folded at first. Fields in no group come last."`
	Fields        []TotalsSetting `json:"fields,omitempty" desc:"A unit or a reference amount for some of the fields."`
	Hide          string          `json:"hide,omitempty" enum:"none,empty,zero" default:"none" desc:"Hides fields without any value (empty), or also those whose total is 0 (zero). People can show them."`
}

// TotalsGroup is a heading with its fields.
type TotalsGroup struct {
	Name     string      `json:"name" desc:"The heading, at most 100 characters."`
	FieldIDs []uuid.UUID `json:"fieldIds" ref:"field" of:"itemsTableId"`
}

// TotalsSetting is how one field is shown.
type TotalsSetting struct {
	FieldID   uuid.UUID `json:"fieldId" ref:"field" of:"itemsTableId"`
	Unit      string    `json:"unit,omitempty" desc:"Shown after the amount, for example kg. At most 20 characters. Percent and currency come from the field."`
	Reference float64   `json:"reference,omitempty" desc:"The amount that is 100 percent, for example a limit. It is compared with the divided amount when divideByField is set."`
}

// TotalsData is the answer of a totals block.
type TotalsData struct {
	TableID uuid.UUID `json:"tableId"`
	// RecordID is absent while the variable has no record.
	RecordID *uuid.UUID `json:"recordId,omitempty"`
	// Lines are all lines of the record. Skipped of them have no weight or
	// no item, and count nowhere.
	Lines    int64               `json:"lines"`
	Skipped  int64               `json:"skipped"`
	DivideBy *TotalsDivisorData  `json:"divideBy,omitempty"`
	Groups   []TotalsGroupAnswer `json:"groups"`
}

// TotalsDivisorData is what the amounts per unit were divided by. Without a
// value above 0 there are none.
type TotalsDivisorData struct {
	FieldID uuid.UUID       `json:"fieldId"`
	Name    string          `json:"name"`
	Options json.RawMessage `json:"options,omitempty"`
	Value   *json.Number    `json:"value"`
}

// TotalsGroupAnswer is a group with the fields that the viewer sees. The
// fields in no group have no name.
type TotalsGroupAnswer struct {
	Name   string            `json:"name,omitempty"`
	Fields []TotalsFieldData `json:"fields"`
}

// TotalsFieldData is one row. Total is null when no line has a value.
type TotalsFieldData struct {
	FieldID uuid.UUID `json:"fieldId"`
	Name    string    `json:"name"`
	// Options are those of the number field: format, precision, currency.
	Options   json.RawMessage `json:"options,omitempty"`
	Unit      string          `json:"unit,omitempty"`
	Total     *json.Number    `json:"total"`
	PerUnit   *json.Number    `json:"perUnit,omitempty"`
	Reference float64         `json:"reference,omitempty"`
	Percent   *json.Number    `json:"percent,omitempty"`
	// Missing of the counted lines have no value for the field.
	Missing int64 `json:"missing"`
}

const maxTotalsGroups = 30

func init() {
	link, pieces := exampleID(4), exampleID(8)
	pages.Define(pages.Def[TotalsProps]{
		Name:    "totals",
		Summary: "Weighted sums over the lines of one record: quantity times the numbers of each linked item. For bills of materials, budgets and the like.",
		Example: TotalsProps{
			TableID: exampleID(1), Record: "product", LinesTableID: exampleID(2), RecordLink: &link,
			WeightField: exampleID(5), ItemsLink: exampleID(6), ItemsTableID: exampleID(3), DivideByField: &pieces, UnitLabel: "Per piece",
			Groups: []TotalsGroup{{Name: "Mass", FieldIDs: []uuid.UUID{exampleID(7)}}},
			Fields: []TotalsSetting{{FieldID: exampleID(7), Unit: "kg", Reference: 2.5}},
		},
		Validate: validateTotals,
		Data:     totalsData,
	})
}

func validateTotals(c *pages.Check, p TotalsProps) {
	length(c, "label", p.Label, 0, 100)
	length(c, "unitLabel", p.UnitLabel, 0, 40)
	if v, ok := c.Variables[p.Record]; ok && (v.Type != pages.VarRecord || v.TableID == nil || *v.TableID != p.TableID) {
		c.Add("record", pages.CodeVarType, "the variable %q is not a record variable of the table tableId.", p.Record)
	}
	switch {
	case p.LinesLink == nil && p.RecordLink == nil:
		c.Add("linesLink", pages.CodeInvalid, "it needs linesLink, a link of the record's table to the lines, or recordLink, a link of the lines to the record.")
	case p.LinesLink != nil && p.RecordLink != nil:
		c.Add("recordLink", pages.CodeInvalid, "set linesLink or recordLink, not both.")
	case p.LinesLink != nil:
		checkLink(c, "linesLink", p.TableID, *p.LinesLink, p.LinesTableID, "linesTableId")
	default:
		checkLink(c, "recordLink", p.LinesTableID, *p.RecordLink, p.TableID, "tableId")
	}
	checkLink(c, "itemsLink", p.LinesTableID, p.ItemsLink, p.ItemsTableID, "itemsTableId")
	checkNumber(c, "weightField", p.LinesTableID, p.WeightField, true)
	if p.DivideByField != nil {
		checkNumber(c, "divideByField", p.TableID, *p.DivideByField, true)
	}
	if p.Per < 0 {
		c.Add("per", pages.CodeInvalid, "per must be above 0.")
	}
	if !slices.Contains([]string{"", "none", "empty", "zero"}, p.Hide) {
		c.Add("hide", pages.CodeInvalid, "hide must be none, empty or zero.")
	}
	for i, id := range p.FieldIDs {
		checkNumber(c, fmt.Sprintf("fieldIds[%d]", i), p.ItemsTableID, id, false)
	}

	if len(p.Groups) > maxTotalsGroups {
		c.Add("groups", pages.CodeInvalid, "at most %d groups are allowed.", maxTotalsGroups)
	}
	grouped := map[uuid.UUID]bool{}
	for i, g := range p.Groups {
		length(c, fmt.Sprintf("groups[%d].name", i), g.Name, 1, 100)
		for j, id := range g.FieldIDs {
			path := fmt.Sprintf("groups[%d].fieldIds[%d]", i, j)
			checkNumber(c, path, p.ItemsTableID, id, false)
			if grouped[id] {
				c.Add(path, pages.CodeInvalid, "a field is in the groups twice. Keep it in one.")
			}
			grouped[id] = true
		}
	}
	set := map[uuid.UUID]bool{}
	for i, s := range p.Fields {
		path := fmt.Sprintf("fields[%d]", i)
		if s.FieldID == uuid.Nil {
			c.Add(path+".fieldId", pages.CodeInvalid, "every entry of fields needs a fieldId.")
		} else if set[s.FieldID] {
			c.Add(path+".fieldId", pages.CodeInvalid, "a field is in fields twice.")
		}
		set[s.FieldID] = true
		checkNumber(c, path+".fieldId", p.ItemsTableID, s.FieldID, false)
		length(c, path+".unit", s.Unit, 0, 20)
		if s.Reference < 0 {
			c.Add(path+".reference", pages.CodeInvalid, "a reference must be above 0.")
		}
	}
}

// checkLink checks that a field links to the table that a property names.
func checkLink(c *pages.Check, path string, table, field, target uuid.UUID, property string) {
	f, ok := c.Field(table, field)
	if !ok {
		return // the reference reports it
	}
	var o api.LinkFieldOptions
	if f.Type != fieldtypes.Link || json.Unmarshal(f.Options, &o) != nil || o.TargetTableID != target {
		c.Add(path, pages.CodeFieldType, "the field %q is not a link to the table that %s names.", f.Name, property)
	}
}

// checkNumber checks that a field is a number field, or with formula a
// formula that gives a number.
func checkNumber(c *pages.Check, path string, table, field uuid.UUID, formula bool) {
	f, ok := c.Field(table, field)
	if !ok || f.Type == fieldtypes.Number {
		return
	}
	var o fieldtypes.FormulaOptions
	switch {
	case !formula:
		c.Add(path, pages.CodeFieldType, "the field %q is not a number field.", f.Name)
	case f.Type != fieldtypes.Formula || json.Unmarshal(f.Options, &o) != nil || o.ResultType != "number":
		c.Add(path, pages.CodeFieldType, "the field %q is not a number field or a formula that gives a number.", f.Name)
	}
}

func totalsData(ctx context.Context, r pages.DataRequest, p TotalsProps) (any, error) {
	out := TotalsData{TableID: p.TableID, Groups: []TotalsGroupAnswer{}}
	record, ok := r.RecordID(p.Record)
	if !ok {
		// Also without a record, a table that the viewer does not see is not
		// available.
		for _, id := range []uuid.UUID{p.TableID, p.LinesTableID, p.ItemsTableID} {
			if _, err := r.Table(ctx, id); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	query := pages.TotalsQuery{
		TableID: p.TableID, LinesTableID: p.LinesTableID, ItemsTableID: p.ItemsTableID, RecordID: record,
		LinesLink: p.LinesLink, RecordLink: p.RecordLink, ItemsLink: p.ItemsLink, Weight: p.WeightField,
		Per: p.Per, DivideBy: p.DivideByField, References: map[uuid.UUID]float64{},
	}
	settings := map[uuid.UUID]TotalsSetting{}
	for _, s := range p.Fields {
		settings[s.FieldID] = s
		query.References[s.FieldID] = s.Reference
	}
	if len(p.FieldIDs) > 0 {
		query.Fields = slices.Clone(p.FieldIDs)
		for _, g := range p.Groups {
			query.Fields = append(query.Fields, g.FieldIDs...)
		}
	}
	totals, err := r.Totals(ctx, query)
	if err != nil {
		return nil, err
	}

	out.RecordID, out.Lines, out.Skipped = &record, totals.Lines, totals.Skipped
	if d := totals.DivideBy; d != nil {
		out.DivideBy = &TotalsDivisorData{FieldID: d.Field.ID, Name: d.Field.Name, Options: d.Field.Options}
		if d.Value != "" {
			out.DivideBy.Value = &d.Value
		}
	}
	rows := make(map[uuid.UUID]TotalsFieldData, len(totals.Items))
	for i, f := range totals.Items {
		t, s := totals.Fields[i], settings[f.ID]
		rows[f.ID] = TotalsFieldData{
			FieldID: f.ID, Name: f.Name, Options: f.Options, Unit: s.Unit, Reference: s.Reference,
			Total: t.Total, PerUnit: t.PerUnit, Percent: t.Percent, Missing: t.Missing,
		}
	}
	add := func(name string, ids []uuid.UUID) {
		group := TotalsGroupAnswer{Name: name}
		for _, id := range ids {
			if row, ok := rows[id]; ok {
				group.Fields = append(group.Fields, row)
				delete(rows, id)
			}
		}
		// A group without a field that the viewer sees is not mentioned.
		if len(group.Fields) > 0 {
			out.Groups = append(out.Groups, group)
		}
	}
	for _, g := range p.Groups {
		add(g.Name, g.FieldIDs)
	}
	rest := make([]uuid.UUID, len(totals.Items))
	for i, f := range totals.Items {
		rest[i] = f.ID
	}
	add("", rest)
	return out, nil
}
