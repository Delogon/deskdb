package records

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// Weighted sums across two links (M8-N02): a record has lines, each line has
// a weight and links to an item, and the items have numbers. For a bill of
// materials the record is a product, a line is "4 screws", and the numbers of
// a part are its mass and its price. One statement adds up every number at
// once, where lookups, formulas and rollups would take three fields for each.

// maxComputedLines bounds the lines whose weight reads linked records: those
// lines are loaded, and not only read by PostgreSQL.
const maxComputedLines = 5000

// TotalsSpec says what to add up. The three tables are as the requester sees
// them, authorized by the caller, as for QueryShared.
type TotalsSpec struct {
	Table, Lines, Items tables.Table
	RecordID            uuid.UUID
	// LinesLink is a link of Table to Lines, RecordLink one of Lines to Table.
	// Exactly one is set.
	LinesLink, RecordLink uuid.UUID
	// ItemsLink links Lines to Items, and Weight is a number of Lines.
	ItemsLink, Weight uuid.UUID
	// Fields are number fields of Items.
	Fields []uuid.UUID
	// Per divides every total: 100 for prices per 100 pieces. Nil is 1.
	Per *big.Rat
	// DivideBy divides the totals once more, into PerUnit. Nil: no PerUnit.
	DivideBy *big.Rat
	// References are the amounts that count as 100 percent, by field.
	References map[uuid.UUID]*big.Rat
	// PercentPerUnit compares PerUnit with the references, not Total.
	PercentPerUnit bool
}

// TotalsResult is the answer. A line counts when it has a weight and at least
// one item; the others are Skipped.
type TotalsResult struct {
	Lines   int64
	Skipped int64
	Fields  []FieldTotal
}

// FieldTotal is the total of one field, exact as far as it has an end, and
// rounded to ten decimals when it has none. A number without any value is nil,
// never zero.
type FieldTotal struct {
	FieldID uuid.UUID
	Total   *json.Number
	PerUnit *json.Number
	// Percent of the reference, with one decimal.
	Percent *json.Number
	// Missing counts the lines that count but have an item without a value.
	Missing int64
}

// IsNumeric reports whether a field holds a number that a person enters or a
// formula computes.
func IsNumeric(f tables.Field) bool {
	if f.Type == fieldtypes.Number {
		return true
	}
	var o fieldtypes.FormulaOptions
	return f.Type == fieldtypes.Formula && json.Unmarshal(f.Options, &o) == nil && o.ResultType == "number"
}

// TotalsShared computes the totals. A field that the requester does not see in
// clear is not found, like one that does not exist, and no value is read.
func (s *Service) TotalsShared(ctx context.Context, tx pgx.Tx, spec TotalsSpec) (TotalsResult, error) {
	var out TotalsResult
	owner, link, target := spec.Table, spec.LinesLink, spec.Lines
	from, to := "source_record_id", "target_record_id"
	if spec.RecordLink != uuid.Nil {
		owner, link, target = spec.Lines, spec.RecordLink, spec.Table
		from, to = to, from
	}
	if err := requireLink(owner, link, target); err != nil {
		return out, err
	}
	if err := requireLink(spec.Lines, spec.ItemsLink, spec.Items); err != nil {
		return out, err
	}
	weight, ok := spec.Lines.Field(spec.Weight)
	if !ok {
		return out, kernel.NotFound("field")
	}
	if !IsNumeric(weight) {
		return out, kernel.Invalid(fmt.Sprintf("The field %q is not a number.", weight.Name))
	}
	fields := make([]tables.Field, len(spec.Fields))
	for i, id := range spec.Fields {
		if fields[i], ok = spec.Items.Field(id); !ok {
			return out, kernel.NotFound("field")
		}
		if fields[i].Type != fieldtypes.Number {
			return out, kernel.Invalid(fmt.Sprintf("The field %q is not a number field.", fields[i].Name))
		}
	}

	b := sqlbuilder.New()
	lineIDs := func(b *sqlbuilder.Builder) {
		b.SQL("SELECT " + to + " FROM deskdb.links WHERE field_id = ").Param(link).SQL(" AND " + from + " = ").Param(spec.RecordID)
	}
	if weight.IsDerived() {
		ids, weights, err := s.computedWeights(ctx, tx, spec.Lines, weight, lineIDs)
		if err != nil {
			return out, err
		}
		b.SQL("WITH line AS (SELECT u.id, u.weight::numeric AS weight FROM unnest(").Param(ids).SQL("::uuid[], ").
			Param(weights).SQL("::text[]) AS u(id, weight))")
	} else {
		collation, err := s.collationFor(ctx, spec.Lines)
		if err != nil {
			return out, err
		}
		b = b.WithCollation(collation)
		value, err := fieldExpression(b, spec.Lines, weight)
		if err != nil {
			return out, err
		}
		b.SQL("WITH line AS (SELECT ").SQL(column(spec.Lines, colID)).SQL(" AS id, (").SQL(value).SQL(")::numeric AS weight FROM ").
			QualIdent(spec.Lines.SchemaName, spec.Lines.PhysicalName).SQL(" WHERE ").SQL(column(spec.Lines, colID)).SQL(" IN (")
		lineIDs(b)
		b.SQL("))")
	}

	// First each line, with all of its items, so that a line without a value
	// counts once; then the lines. Records in the trash have no row.
	item := column(spec.Items, colID)
	b.SQL(", summed AS (SELECT line.weight IS NOT NULL AND count(" + item + ") > 0 AS counts")
	for i, f := range fields {
		value := column(spec.Items, f.PhysicalName)
		b.SQL(fmt.Sprintf(", sum(line.weight * %s) AS s%d, bool_or(%s IS NULL) AS m%d", value, i, value, i))
	}
	b.SQL(" FROM line LEFT JOIN (deskdb.links edge JOIN ").QualIdent(spec.Items.SchemaName, spec.Items.PhysicalName).
		SQL(" ON " + item + " = edge.target_record_id) ON edge.source_record_id = line.id AND edge.field_id = ").Param(spec.ItemsLink).
		SQL(" GROUP BY line.id, line.weight) SELECT count(*), count(*) FILTER (WHERE NOT counts)")
	for i := range fields {
		b.SQL(fmt.Sprintf(", (sum(s%d) FILTER (WHERE counts))::text, count(*) FILTER (WHERE counts AND m%d)", i, i))
	}
	b.SQL(" FROM summed")

	sums := make([]*string, len(fields))
	out.Fields = make([]FieldTotal, len(fields))
	targets := []any{&out.Lines, &out.Skipped}
	for i := range fields {
		targets = append(targets, &sums[i], &out.Fields[i].Missing)
	}
	sql, args := b.Build()
	if err := tx.QueryRow(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...).Scan(targets...); err != nil {
		return out, fmt.Errorf("records: totals: %w", err)
	}
	for i, f := range fields {
		if err := out.Fields[i].fill(f.ID, sums[i], spec); err != nil {
			return out, err
		}
	}
	return out, nil
}

// requireLink checks that a visible link field of owner points at target.
func requireLink(owner tables.Table, id uuid.UUID, target tables.Table) error {
	f, ok := owner.Field(id)
	if !ok {
		return kernel.NotFound("field")
	}
	if isLink(f.Type) {
		cfg, err := tables.LinkConfig(f)
		if err != nil {
			return err
		}
		if cfg.TargetTableID == target.ID {
			return nil
		}
	}
	return kernel.Invalid(fmt.Sprintf("The field %q is not a link to the table %q.", f.Name, target.Name))
}

// computedWeights reads the weights that a formula computes from linked
// records, which PostgreSQL cannot do inside another statement.
func (s *Service) computedWeights(ctx context.Context, tx pgx.Tx, lines tables.Table, weight tables.Field, lineIDs func(*sqlbuilder.Builder)) ([]uuid.UUID, []*string, error) {
	b := sqlbuilder.New()
	lineIDs(b)
	b.SQL(fmt.Sprintf(" LIMIT %d", maxComputedLines+1))
	sql, args := b.Build()
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("records: read the lines: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, nil, fmt.Errorf("records: read the lines: %w", err)
	}
	if len(ids) > maxComputedLines {
		return nil, nil, kernel.Invalid(fmt.Sprintf("The record has more than %d lines, too many for a weight that reads linked records.", maxComputedLines))
	}
	var found []api.Record
	if len(ids) > 0 {
		if found, err = s.loadDerived(ctx, tx, lines.WithReduced(), ids, weight.ID); err != nil {
			return nil, nil, err
		}
	}
	ids = ids[:0]
	weights := make([]*string, 0, len(found))
	for _, record := range found {
		ids = append(ids, record.ID)
		var text *string
		if value := record.Values[weight.ID.String()]; value != nil {
			written := fmt.Sprint(value)
			text = &written
		}
		weights = append(weights, text)
	}
	return ids, weights, nil
}

var errNotANumber = errors.New("records: a total is not a number")

func (t *FieldTotal) fill(id uuid.UUID, sum *string, spec TotalsSpec) error {
	t.FieldID = id
	if sum == nil {
		return nil
	}
	total, ok := new(big.Rat).SetString(*sum)
	if !ok {
		return errNotANumber
	}
	if spec.Per != nil {
		total.Quo(total, spec.Per)
	}
	t.Total = decimal(total)
	compared := total
	if spec.DivideBy != nil {
		unit := new(big.Rat).Quo(total, spec.DivideBy)
		t.PerUnit = decimal(unit)
		if spec.PercentPerUnit {
			compared = unit
		}
	} else if spec.PercentPerUnit {
		return nil
	}
	if reference := spec.References[id]; reference != nil {
		percent := new(big.Rat).Mul(compared, big.NewRat(100, 1))
		number := json.Number(percent.Quo(percent, reference).FloatString(1))
		t.Percent = &number
	}
	return nil
}

// decimal writes a number in full, or with the ten decimals of a rollup's
// average when it has no end.
func decimal(r *big.Rat) *json.Number {
	places, exact := r.FloatPrec()
	if !exact {
		places = 10
	}
	n := json.Number(r.FloatString(places))
	return &n
}

// NumberFields lists the number fields among those of the table that the
// requester sees in clear, in its order.
func NumberFields(t tables.Table) []tables.Field {
	return slices.DeleteFunc(slices.Clone(t.Fields), func(f tables.Field) bool { return f.Type != fieldtypes.Number })
}
