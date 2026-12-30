package pages

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strconv"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
)

// TotalsQuery asks for weighted sums across two links: from a record to its
// lines, and from the lines to their items.
type TotalsQuery struct {
	TableID, LinesTableID, ItemsTableID uuid.UUID
	RecordID                            uuid.UUID
	// LinesLink is a link of the record's table to the lines; RecordLink is
	// one of the lines to the record. Set one of them.
	LinesLink, RecordLink *uuid.UUID
	ItemsLink, Weight     uuid.UUID
	// Fields are number fields of the items. Nil asks for all of them; one
	// that the viewer does not see is left out.
	Fields []uuid.UUID
	// Per divides every total; 0 is 1.
	Per float64
	// DivideBy is a number of the record that gives the amounts per unit.
	DivideBy *uuid.UUID
	// References are what counts as 100 percent, of the amount per unit when
	// DivideBy is set.
	References map[uuid.UUID]float64
}

// Totals are weighted sums as the viewer sees them.
type Totals struct {
	records.TotalsResult
	// Items are the fields of the result, in its order.
	Items []Field
	// DivideBy is the field and its value, nil when the viewer does not see
	// it. Without a value above 0 there is nothing per unit.
	DivideBy *TotalsDivisor
}

// TotalsDivisor is what the totals were divided by.
type TotalsDivisor struct {
	Field Field
	Value json.Number
}

// Totals adds up the numbers of the items of a record's lines, each times the
// weight of its line. The three tables, both links and the weight have to be
// visible to the viewer.
func (r DataRequest) Totals(ctx context.Context, q TotalsQuery) (*Totals, error) {
	owner, err := r.Table(ctx, q.TableID)
	if err != nil {
		return nil, err
	}
	lines, err := r.Table(ctx, q.LinesTableID)
	if err != nil {
		return nil, err
	}
	items, err := r.Table(ctx, q.ItemsTableID)
	if err != nil {
		return nil, err
	}
	spec := records.TotalsSpec{
		Table: owner.t, Lines: lines.t, Items: items.t, RecordID: q.RecordID, ItemsLink: q.ItemsLink, Weight: q.Weight,
		Fields: []uuid.UUID{}, PercentPerUnit: q.DivideBy != nil, References: map[uuid.UUID]*big.Rat{},
	}
	if (q.LinesLink == nil) == (q.RecordLink == nil) {
		return nil, kernel.Invalid("Set one of linesLink and recordLink.")
	}
	if q.LinesLink != nil {
		spec.LinesLink = *q.LinesLink
	} else {
		spec.RecordLink = *q.RecordLink
	}
	if q.Per != 0 {
		if spec.Per = exact(q.Per); spec.Per.Sign() <= 0 {
			return nil, kernel.Invalid("per must be above 0.")
		}
	}
	for id, value := range q.References {
		if reference := exact(value); reference.Sign() > 0 {
			spec.References[id] = reference
		}
	}

	out := &Totals{}
	if q.Fields == nil {
		for _, f := range records.NumberFields(items.t) {
			spec.Fields = append(spec.Fields, f.ID)
		}
	}
	for _, id := range q.Fields {
		// A field in a reduced form is not in items.t either: a sum over one
		// line would tell its value.
		if _, ok := items.t.Field(id); !ok {
			items.noteMissing("fields", id)
		} else if !slices.Contains(spec.Fields, id) {
			spec.Fields = append(spec.Fields, id)
		}
	}
	for _, id := range spec.Fields {
		f, _ := items.Field(id)
		out.Items = append(out.Items, f)
	}

	var wanted []uuid.UUID
	if q.DivideBy != nil {
		if f, ok := owner.t.Field(*q.DivideBy); !ok {
			owner.noteMissing("fields", *q.DivideBy)
		} else if !records.IsNumeric(f) {
			return nil, kernel.Invalid(fmt.Sprintf("The field %q is not a number.", f.Name))
		} else {
			field, _ := owner.Field(f.ID)
			out.DivideBy, wanted = &TotalsDivisor{Field: field}, []uuid.UUID{f.ID}
		}
	}
	// Also without a divisor: a record that is gone has no totals.
	record, err := owner.Record(ctx, q.RecordID, wanted)
	if err != nil {
		return nil, err
	}
	if out.DivideBy != nil {
		out.DivideBy.Value, _ = record.Values[q.DivideBy.String()].(json.Number)
		if value, ok := new(big.Rat).SetString(out.DivideBy.Value.String()); ok && value.Sign() > 0 {
			spec.DivideBy = value
		}
	}
	if err := r.read.ready(ctx); err != nil {
		return nil, err
	}
	out.TotalsResult, err = r.read.data.records.TotalsShared(ctx, r.read.tx, spec)
	return out, err
}

// exact is the decimal number that was written in the props: 0.1 is one
// tenth, and not the binary fraction next to it.
func exact(value float64) *big.Rat {
	out, _ := new(big.Rat).SetString(strconv.FormatFloat(value, 'g', -1, 64))
	return out
}
