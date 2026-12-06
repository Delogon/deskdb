package embeddings

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/ai"
	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// Hit is one record found by meaning, with the field whose vector was
// nearest and the cosine distance (0 is the same direction, 2 the opposite).
type Hit struct {
	RecordID uuid.UUID `json:"recordId"`
	FieldID  uuid.UUID `json:"fieldId"`
	Distance float32   `json:"distance"`
}

// searchEf is hnsw.ef_search for searches with an index: more candidates than
// pgvector's default of 40, so that k up to 100 is answered well.
const searchEf = 100

// readable reports whether the caller may read the field in full: it is in
// the table as loaded for them, no rule hides it, and if it is personal data
// they see it in clear: a member who gets a pseudonym or a mask (M6-A20) may
// not search the clear text by meaning.
func readable(t tables.Table, id uuid.UUID) bool {
	if _, ok := t.Field(id); !ok {
		return false
	}
	switch t.Access.Personal(id) {
	case "", tables.PersonalClear:
		return t.Access.FieldVisible(id)
	}
	return false
}

// Similar ranks the records of t by the cosine distance between query and
// the vectors of the given fields, nearest first, at most k (1 to 100). It
// uses only fields t.Access lets the caller read in full; where narrows the
// records through the records service's compiled filter. Up to
// embeddings.exact_rows vectors are compared exactly; above that, with the
// field's HNSW index, pgvector's iterative scans keep a narrow filter from
// returning fewer than k hits, and the hits are sorted again by their exact
// distance. A field with vectors of another length than query (another
// model) is left out; when that leaves none, the answer is a conflict.
func (s *Service) Similar(ctx context.Context, tx pgx.Tx, t tables.Table, fieldIDs []uuid.UUID, query []float32, k int, where *api.Filter) ([]Hit, error) {
	k = min(max(k, 1), MaxK)
	if len(query) == 0 {
		return nil, kernel.Invalid("The search needs a vector.")
	}
	typ, iterative, err := s.extension(ctx)
	if err != nil {
		return nil, err
	}
	var hits []Hit
	searched, otherModel := 0, false
	for _, id := range fieldIDs {
		if !readable(t, id) {
			continue
		}
		r, ok, err := s.current(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if !ok || r.State == StateFailed {
			continue
		}
		if r.Dims != len(query) {
			otherModel = true
			continue
		}
		found, err := s.search(ctx, tx, t, r, typ, iterative, query, k, where)
		if err != nil {
			return nil, err
		}
		searched++
		hits = append(hits, found...)
	}
	if searched == 0 && otherModel {
		return nil, kernel.Conflict("The search text was embedded with another model than the fields' vectors.")
	}
	// One hit per record: the nearest field.
	slices.SortFunc(hits, func(a, b Hit) int {
		switch {
		case a.Distance < b.Distance:
			return -1
		case a.Distance > b.Distance:
			return 1
		}
		return strings.Compare(a.RecordID.String(), b.RecordID.String())
	})
	seen := map[uuid.UUID]bool{}
	out := hits[:0]
	for _, h := range hits {
		if seen[h.RecordID] {
			continue
		}
		seen[h.RecordID] = true
		out = append(out, h)
		if len(out) == k {
			break
		}
	}
	return out, nil
}

func (s *Service) search(ctx context.Context, tx pgx.Tx, t tables.Table, r row, typ string, iterative bool, query []float32, k int, where *api.Filter) ([]Hit, error) {
	b := sqlbuilder.New()
	pred := "TRUE"
	if where != nil {
		var err error
		if pred, err = s.records.FilterPredicate(b, t, *where); err != nil {
			return nil, err
		}
	}
	vec := b.Placeholder(vectorLiteral(query)) + "::text::deskdb_ext." + typ
	limit := b.Placeholder(k)
	_, args := b.Build()
	side := qualified(t.SchemaName, r.SideTable)
	table := qualified(t.SchemaName, t.PhysicalName)
	dist := "s.vec OPERATOR(deskdb_ext.<=>) " + vec
	sql := `SELECT id, d FROM (
		SELECT s.id, (` + dist + `)::float8 AS d FROM ` + side + ` s JOIN ` + table + ` ON ` + table + `.id = s.id
		WHERE ` + pred + ` ORDER BY ` + dist + ` LIMIT ` + limit + `) x ORDER BY d, id`

	indexed, err := s.hasIndex(ctx, tx, side)
	if err != nil {
		return nil, err
	}
	if indexed {
		if _, err := tx.Exec(ctx, `SELECT set_config('hnsw.ef_search', $1, true)`, strconv.Itoa(max(searchEf, k))); err != nil {
			return nil, err
		}
		if iterative {
			mode := "off"
			if where != nil {
				mode = "relaxed_order"
			}
			if _, err := tx.Exec(ctx, `SELECT set_config('hnsw.iterative_scan', $1, true)`, mode); err != nil {
				return nil, err
			}
		}
	}
	started := time.Now()
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Hit, error) {
		var h Hit
		var d float64
		err := row.Scan(&h.RecordID, &d)
		h.FieldID, h.Distance = r.FieldID, float32(d)
		return h, err
	})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.latency[r.FieldID] = time.Since(started)
	s.mu.Unlock()
	return out, nil
}

// hasIndex reports whether the side table has a valid index besides its key.
func (s *Service) hasIndex(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, side string) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_index i WHERE i.indrelid = to_regclass($1) AND i.indisvalid AND NOT i.indisprimary)`,
		side).Scan(&ok)
	return ok, err
}

// LastLatency is how long the last search of a field took in this process.
func (s *Service) LastLatency(fieldID uuid.UUID) (time.Duration, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.latency[fieldID]
	return d, ok
}

// EmbedQuery turns a search text into a vector with the instance's embedding
// model, as actor (budget-checked, counted as embedding usage). model, when
// set, must be that model: vectors of different models cannot be compared.
// The vectors of the last 256 texts are kept for ten minutes.
func (s *Service) EmbedQuery(ctx context.Context, actor auth.Actor, baseID uuid.UUID, model, text string) ([]float32, error) {
	var ws uuid.UUID
	if err := s.pool.QueryRow(ctx, `SELECT workspace_id FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL`, baseID).Scan(&ws); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, kernel.NotFound("base")
		}
		return nil, err
	}
	cl, err := s.aiService().ForBase(ctx, actor, ws, baseID, ai.FeatureEmbedding)
	if err != nil {
		return nil, err
	}
	if model != "" && cl.Model() != model {
		return nil, kernel.Conflict("The fields were embedded with another model (" + model + ") than the instance's current one (" + cl.Model() + ").")
	}
	text = strings.TrimSpace(text)
	if r := []rune(text); len(r) > s.maxChars(ctx) {
		text = string(r[:s.maxChars(ctx)])
	}
	if text == "" {
		return nil, kernel.Invalid("Enter something to search for.")
	}
	key := cacheKey(cl.Model(), text)
	if v, ok := s.cache.get(key, s.now()); ok {
		return v, nil
	}
	resp, err := cl.Sends("the search text").Embed(ctx, ai.EmbedRequest{Texts: []string{text}})
	if err != nil {
		return nil, err
	}
	if len(resp.Vectors) != 1 || len(resp.Vectors[0]) == 0 {
		return nil, kernel.Conflict("The embedding model returned no vector.")
	}
	s.cache.put(key, resp.Vectors[0], s.now())
	return resp.Vectors[0], nil
}
