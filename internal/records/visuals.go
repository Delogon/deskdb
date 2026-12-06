package records

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/naming"
	"github.com/Delogon/deskdb/internal/tables"
)

// SummaryKindsKey is the entry of a footer summary answer that says, for a
// field, that its number is not exact: "estimate", "capped" (at least) or
// "tooSlow" (no number).
const SummaryKindsKey = "_kinds"

// SummaryTooSlow is the kind of a footer that did not finish in time.
const SummaryTooSlow = "tooSlow"

type summary struct {
	field tables.Field
	op    string
}

func (s *Service) summaries(t tables.Table, spec []api.ColumnSummary) ([]summary, error) {
	out := make([]summary, 0, len(spec))
	seen := make(map[uuid.UUID]bool, len(spec))
	for _, item := range spec {
		field, ok := t.Field(item.FieldID)
		if !ok || seen[field.ID] {
			return nil, kernel.Invalid("Choose one summary per field in this table.")
		}
		seen[field.ID] = true
		if err := reducedSummary(t, field, item.Operator); err != nil {
			return nil, err
		}
		if !field.HasColumn() && field.Type == fieldtypes.Link {
			// A link counts the records that hold it, but it has no values of
			// its own to sum, average or count as empty.
			if item.Operator != "count" {
				return nil, kernel.Invalid("A link field can only be counted.")
			}
		}
		switch item.Operator {
		case "count", "empty", "filled", "unique":
		case "sum", "average", "min", "max":
			if field.Type != fieldtypes.Number && field.Type != fieldtypes.Rating && field.Type != fieldtypes.AutoNumber && formulaResultType(field) != "number" {
				return nil, kernel.Invalid("Choose a numeric field for this summary.")
			}
		case "checked":
			if field.Type != fieldtypes.Checkbox && formulaResultType(field) != "boolean" {
				return nil, kernel.Invalid("Choose a checkbox field to count checked values.")
			}
		case "earliest", "latest":
			switch field.Type {
			case fieldtypes.Date, fieldtypes.DateTime, fieldtypes.CreatedTime, fieldtypes.LastModifiedTime:
			default:
				if formulaResultType(field) != "date" && formulaResultType(field) != "date and time" {
					return nil, kernel.Invalid("Choose a date or time field for this summary.")
				}
			}
		default:
			return nil, kernel.Invalid("Choose a supported summary operation.")
		}
		out = append(out, summary{field: field, op: item.Operator})
	}
	return out, nil
}

func (s *Service) ValidateSummaries(t tables.Table, spec []api.ColumnSummary) error {
	_, err := s.summaries(t, spec)
	return err
}

func (s *Service) summaryExpression(b *sqlbuilder.Builder, t tables.Table, item summary) error {
	col := ""
	if item.op != "count" {
		var err error
		col, err = fieldExpression(b, t, item.field)
		if err != nil {
			return err
		}
	}
	switch item.op {
	case "count":
		b.SQL("count(*)::text")
	case "checked":
		b.SQL("(count(*) FILTER (WHERE ").SQL(col).SQL(" IS TRUE))::text")
	case "empty", "filled", "unique":
		condition := sqlbuilder.New()
		if err := s.mustType(item.field.Type).Filter(condition, item.field.Options, col, fieldtypes.OpIsEmpty, nil); err != nil {
			return err
		}
		expr, args := condition.Build()
		if len(args) != 0 {
			expr = sqlbuilder.Shift(expr, b.Len())
		}
		b.Args(args...)
		switch item.op {
		case "empty":
			b.SQL("(count(*) FILTER (WHERE ").SQL(expr).SQL("))::text")
		case "filled":
			b.SQL("(count(*) FILTER (WHERE NOT ").SQL(expr).SQL("))::text")
		case "unique":
			b.SQL("count(DISTINCT CASE WHEN ").SQL(expr).SQL(" THEN NULL ELSE ").SQL(col).SQL(" END)::text")
		}
	case "sum":
		b.SQL("sum(").SQL(col).SQL(")::text")
	case "average":
		b.SQL("avg(").SQL(col).SQL("::numeric)::text")
	case "min":
		b.SQL("min(").SQL(col).SQL(")::text")
	case "max":
		b.SQL("max(").SQL(col).SQL(")::text")
	case "earliest":
		b.SQL("min(").SQL(col).SQL(")")
	case "latest":
		b.SQL("max(").SQL(col).SQL(")")
	}
	return nil
}

// Summarize computes the footer over every matching record, independent of paging.
func (s *Service) Summarize(ctx context.Context, actor auth.Actor, tableID uuid.UUID, spec api.RecordSummariesQuery) (map[string]any, error) {
	result := make(map[string]any, len(spec.Columns))
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRead)
		if err != nil {
			return err
		}
		t = t.WithReduced()
		items, err := s.summaries(t, spec.Columns)
		if err != nil || len(items) == 0 {
			return err
		}
		collation, err := s.collationFor(ctx, t)
		if err != nil {
			return err
		}
		probe := sqlbuilder.New().WithCollation(collation)
		predicates, err := s.viewPredicates(probe, t, Query{
			Filter: spec.Filter, Search: spec.Search, SearchFieldIDs: spec.SearchFieldIDs, collation: collation,
		})
		if err != nil {
			return err
		}
		// M7-D08: on a large table a footer is the estimate, a bounded count,
		// or "too slow", never a wait. kinds says which.
		estimate, large := s.largeTable(ctx, t)
		kinds := map[string]string{}
		if large {
			defer func() {
				if len(kinds) > 0 {
					result[SummaryKindsKey] = kinds
				}
			}()
			rest := items[:0:0]
			for _, item := range items {
				if item.op == "count" && len(predicates) == 0 {
					result[item.field.ID.String()] = max(estimate, 0)
					kinds[item.field.ID.String()] = CountEstimate
					continue
				}
				rest = append(rest, item)
			}
			items = rest
			if len(items) == 0 {
				return nil
			}
			restore, err := limitStatements(ctx, tx, s.large.ListTimeout(ctx))
			if err != nil {
				return err
			}
			defer restore(ctx)
		}
		b := sqlbuilder.New().WithCollation(collation).SQL("SELECT ")
		for i, item := range items {
			if i > 0 {
				b.SQL(", ")
			}
			if err := s.summaryExpression(b, t, item); err != nil {
				return err
			}
		}
		b.SQL(" FROM ").QualIdent(t.SchemaName, t.PhysicalName)
		if predicates, err = s.viewPredicates(b, t, Query{
			Filter: spec.Filter, Search: spec.Search, SearchFieldIDs: spec.SearchFieldIDs, collation: collation,
		}); err != nil {
			return err
		}
		if len(predicates) > 0 {
			b.SQL(" WHERE ").SQL(sqlbuilder.And(predicates))
		}
		sql, args := b.Build()
		raw := make([]any, len(items))
		targets := make([]any, len(items))
		for i := range raw {
			targets[i] = &raw[i]
		}
		// A savepoint keeps a footer that runs out of time from taking the request with it.
		run := func() error {
			return tx.QueryRow(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...).Scan(targets...)
		}
		if large {
			sp, err := tx.Begin(ctx)
			if err != nil {
				return err
			}
			err = sp.QueryRow(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...).Scan(targets...)
			if err != nil {
				_ = sp.Rollback(ctx)
				if !isTimeout(err) {
					return fmt.Errorf("records: read column summaries: %w", err)
				}
				for _, item := range items {
					result[item.field.ID.String()] = nil
					kinds[item.field.ID.String()] = SummaryTooSlow
				}
				return nil
			}
			if err := sp.Commit(ctx); err != nil {
				return err
			}
			// A count with a filter is capped: the footer never counts further than a list does.
			for i, item := range items {
				if text, ok := raw[i].(string); ok && item.op == "count" {
					if n, err := strconv.ParseInt(text, 10, 64); err == nil && n > CountCap {
						raw[i] = strconv.Itoa(CountCap)
						kinds[item.field.ID.String()] = CountCapped
					}
				}
			}
		} else if err := run(); err != nil {
			return fmt.Errorf("records: read column summaries: %w", err)
		}
		for i, item := range items {
			if raw[i] == nil {
				result[item.field.ID.String()] = nil
				continue
			}
			var encoded json.RawMessage
			if item.op == "earliest" || item.op == "latest" {
				var err error
				encoded, err = s.mustType(item.field.Type).Decode(item.field.Options, raw[i])
				if err != nil {
					return fmt.Errorf("records: decode date summary: %w", err)
				}
			} else {
				text, ok := raw[i].(string)
				if !ok {
					return fmt.Errorf("records: summary expected decimal text, got %T", raw[i])
				}
				encoded = []byte(text)
			}
			var value any
			if err := kernel.Unmarshal(encoded, &value); err != nil {
				return fmt.Errorf("records: decode summary: %w", err)
			}
			result[item.field.ID.String()] = value
		}
		return nil
	})
	return result, err
}

type selectColors struct {
	fieldID string
	values  map[string]string
}

func (s *Service) compileColors(b *sqlbuilder.Builder, t tables.Table, by *uuid.UUID, rules []api.GridColorRule) (*selectColors, error) {
	if len(rules) > 20 {
		return nil, kernel.Invalid("A view can have at most 20 coloring rules.")
	}
	for _, rule := range rules {
		if rule.Filter == nil || rule.Color == "" || !naming.IsColor(rule.Color) {
			return nil, kernel.Invalid("A coloring rule needs a filter and a color.")
		}
		if rule.FieldID != nil {
			if _, found := t.Field(*rule.FieldID); !found {
				return nil, kernel.Invalid("A coloring rule targets a field that the table does not have.")
			}
		}
		predicate, err := s.filterPredicate(b, t, *rule.Filter, 0)
		if err != nil {
			return nil, err
		}
		b.SQL(", (").SQL(predicate).SQL(") IS TRUE")
	}
	if by == nil {
		return nil, nil
	}
	field, ok := t.Field(*by)
	if !ok || (field.Type != fieldtypes.SingleSelect && field.Type != fieldtypes.MultiSelect) {
		return nil, kernel.Invalid("Choose a select field for option colors.")
	}
	var options struct {
		Options []fieldtypes.SelectOption `json:"options"`
	}
	if err := json.Unmarshal(field.Options, &options); err != nil {
		return nil, fmt.Errorf("records: read option colors: %w", err)
	}
	colors := &selectColors{fieldID: field.ID.String(), values: map[string]string{}}
	for _, option := range options.Options {
		if option.Color != "" && naming.IsColor(option.Color) {
			colors.values[option.ID] = option.Color
		}
	}
	return colors, nil
}

func (s *Service) ValidateColorRules(t tables.Table, by *uuid.UUID, rules []api.GridColorRule) error {
	_, err := s.compileColors(sqlbuilder.New(), t, by, rules)
	return err
}

func applyColors(record *api.Record, colors *selectColors, rules []api.GridColorRule, matches []bool) {
	for i, rule := range rules {
		if !matches[i] {
			continue
		}
		if rule.FieldID == nil {
			if record.RowColor == "" {
				record.RowColor = rule.Color
			}
			continue
		}
		id := rule.FieldID.String()
		if record.CellColors == nil {
			record.CellColors = map[string]string{}
		}
		if record.CellColors[id] == "" {
			record.CellColors[id] = rule.Color
		}
	}
	if colors == nil || record.RowColor != "" {
		return
	}
	switch value := record.Values[colors.fieldID].(type) {
	case string:
		record.RowColor = colors.values[value]
	case []any:
		for _, raw := range value {
			if id, ok := raw.(string); ok && colors.values[id] != "" {
				record.RowColor = colors.values[id]
				break
			}
		}
	}
}
