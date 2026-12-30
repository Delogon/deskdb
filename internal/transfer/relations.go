package transfer

// M8-P17: at import into a base that has tables, the columns of the file are
// matched against the key fields of the other tables the caller may see, and
// the preview says which of them name records there. After the import, table
// health offers to turn such a field into a link.

import (
	"context"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/detect"
	"github.com/Delogon/deskdb/internal/tables"
)

// relationImportLimit bounds the target tables a preview reads: a preview is
// a request, so it looks only into small ones.
const relationImportLimit = 50_000

func (s *Service) relationSuggestions(ctx context.Context, actor auth.Actor, t tables.Table, src ParsedSource,
	inferred []api.ImportPreviewColumn,
) []api.ImportReferenceSuggestion {
	columns := map[int]*detect.RelationColumn{}
	for i := range src.Headers {
		switch inferred[i].InferredType {
		case "text", "email", "singleSelect", "multiSelect":
		default:
			continue
		}
		c := detect.NewRelationColumn(false)
		for _, row := range src.Rows {
			if i < len(row) {
				c.Add(row[i])
			}
		}
		if c.Candidate() {
			columns[i] = c
		}
	}
	if len(columns) == 0 {
		return nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id FROM deskdb.tables WHERE base_id = $1 AND id <> $2 AND deleted_at IS NULL ORDER BY ordinal, id`, t.BaseID, t.ID)
	if err != nil {
		return nil
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil
	}
	best := map[int]api.ImportReferenceSuggestion{}
	for _, id := range ids {
		// What the caller may not see is not found, and its fields are left
		// out. A suggestion is a hint: a table that cannot be read is skipped.
		other, err := s.tables.Get(ctx, actor, id, authz.ActionRead)
		if err != nil || other.IsTimeSeries() {
			continue
		}
		for _, key := range other.Fields {
			if !tables.RelationKeyField(key) || key.Type == "number" || key.PhysicalName == "" || !other.Access.FieldVisible(key.ID) {
				continue
			}
			matches := map[int]*detect.RelationMatch{}
			for i, c := range columns {
				matches[i] = c.Match()
			}
			count := 0
			err := tables.RelationValues(ctx, s.pool, other, key, relationImportLimit+1, func(_ uuid.UUID, v string) {
				count++
				for _, m := range matches {
					m.Add(v)
				}
			})
			if err != nil || count > relationImportLimit {
				continue
			}
			for i, m := range matches {
				ref, ok := m.Result()
				if !ok {
					continue
				}
				percent := int(math.Floor(ref.Share() * 100))
				if old, seen := best[i]; seen && (old.Percent > percent || old.Percent == percent &&
					!detect.RelationNamed(strings.TrimSpace(src.Headers[i]), other.Name, key.Name)) {
					continue
				}
				found := api.ImportReferenceSuggestion{
					Column: i, TargetTableID: other.ID, TargetTableName: other.Name, KeyFieldName: key.Name,
					Distinct: ref.Distinct, Matched: ref.Matched, Percent: percent, List: ref.List, Examples: []string{},
				}
				if !other.PersonalData && !key.PersonalData && !other.Access.IsPersonal(key.ID) &&
					inferred[i].SuggestedPersonal == "" {
					found.Examples = append(found.Examples, ref.Examples...)
				}
				best[i] = found
			}
		}
	}
	var out []api.ImportReferenceSuggestion
	for i := range src.Headers {
		if found, ok := best[i]; ok {
			out = append(out, found)
		}
	}
	return out
}
