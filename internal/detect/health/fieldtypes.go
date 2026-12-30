package health

// M8-P18: the health source of field type suggestions.

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/detect"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
)

// FindingFieldType says a text field could have another type.
const FindingFieldType = "field.type_candidate"

const (
	fieldTypesSample = 5000 // records read per field
	fieldTypesFields = 12   // text fields looked at per table
)

// RegisterFieldTypes adds the field type source to table health.
func RegisterFieldTypes(pool *pgxpool.Pool, r detect.FieldTypeReader) {
	tablehealth.Register(&fieldTypesSource{pool: pool, reader: r, c: &cache{m: map[uuid.UUID]cached{}}})
}

type fieldTypesSource struct {
	pool   *pgxpool.Pool
	reader detect.FieldTypeReader
	c      *cache
}

func (*fieldTypesSource) Kind() string { return "field" }

// Apply has nothing to do: a type change is previewed first, and confirmed
// through the field's conversion.
func (*fieldTypesSource) Apply(context.Context, auth.Actor, tablehealth.Finding) error {
	return kernel.Invalid("This finding has nothing to apply.")
}

func (s *fieldTypesSource) Findings(ctx context.Context, snap tablehealth.Snapshot) []tablehealth.Finding {
	var out []tablehealth.Finding
	looked := 0
	var decimal *string
	for _, f := range snap.Table.Fields {
		// The primary field names the record; it stays text.
		if (f.Type != fieldtypes.Text && f.Type != fieldtypes.LongText) || f.IsPrimary || f.Conversion != nil {
			continue
		}
		if looked++; looked > fieldTypesFields {
			break
		}
		var found *detect.FieldTypeSuggestion
		if v, ok := s.c.get(f.ID); ok {
			found = v.(*detect.FieldTypeSuggestion)
		} else {
			if ctx.Err() != nil {
				break // out of time: the next request continues from the cache
			}
			if decimal == nil {
				d := s.decimalOf(ctx, snap.Table.WorkspaceID)
				decimal = &d
			}
			values, err := s.values(ctx, snap.Table, f)
			if err != nil {
				continue
			}
			found = detect.FieldTypeOf(values, *decimal, s.reader)
			if ctx.Err() == nil {
				s.c.put(f.ID, found)
			}
		}
		if found == nil || !fieldTypesAllowed(f, found.Type) {
			continue
		}
		out = append(out, tablehealth.Finding{
			Kind: FindingFieldType, Severity: tablehealth.Advice, FieldIDs: []uuid.UUID{f.ID},
			Evidence: fieldTypesEvidence(found),
		})
	}
	return out
}

// fieldTypesAllowed leaves out a suggestion that the field's rules would
// block: a checkbox or a multiple select cannot be unique.
func fieldTypesAllowed(f tables.Field, target string) bool {
	return !f.Unique || (target != string(fieldtypes.Checkbox) && target != string(fieldtypes.MultiSelect) &&
		target != string(fieldtypes.SingleSelect))
}

// fieldTypesEvidence is the numbers of a suggestion and the options a
// conversion preview takes. It never holds a value: a select's options are
// read by the conversion itself.
func fieldTypesEvidence(s *detect.FieldTypeSuggestion) map[string]any {
	options := map[string]any{}
	switch s.Type {
	case string(fieldtypes.Date), string(fieldtypes.DateTime):
		options["readAs"] = map[string]any{"dateOrder": s.DateOrder}
	case string(fieldtypes.Number):
		options["format"] = s.Format
		if s.Format != fieldtypes.FormatInteger {
			options["precision"] = s.Precision
		}
		if s.Currency != "" {
			options["currency"] = s.Currency
		}
		options["readAs"] = map[string]any{"decimalSeparator": s.Decimal}
	}
	ev := map[string]any{"type": s.Type, "options": options, "filled": s.Filled, "records": s.Records}
	if s.Values > 0 {
		ev["values"] = s.Values
	}
	return ev
}

// values reads the field of up to fieldTypesSample records, "" when empty.
// They go to the detector and no further.
func (s *fieldTypesSource) values(ctx context.Context, t tables.Table, f tables.Field) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, sampleTimeout)
	defer cancel()
	col := sqlbuilder.New().Ident(f.PhysicalName).Text()
	rows, err := s.pool.Query(ctx, `SELECT coalesce(`+col+`, '') FROM `+sqlbuilder.Ident(t.SchemaName, t.PhysicalName)+
		` LIMIT $1`, fieldTypesSample)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// decimalOf is the decimal separator of the workspace's locale, "" when the
// locale says nothing.
func (s *fieldTypesSource) decimalOf(ctx context.Context, workspaceID uuid.UUID) string {
	var locale string
	if err := s.pool.QueryRow(ctx, `SELECT sort_locale FROM deskdb.workspaces WHERE id = $1`, workspaceID).Scan(&locale); err != nil {
		return ""
	}
	language, region, _ := strings.Cut(strings.ToLower(locale), "-")
	switch language {
	case "en":
		return "."
	case "de":
		if strings.HasPrefix(region, "ch") || strings.HasPrefix(region, "li") {
			return "."
		}
		return ","
	case "fr", "es", "it", "nl", "pt", "da", "sv", "nb", "fi", "pl", "cs":
		return ","
	}
	return ""
}
