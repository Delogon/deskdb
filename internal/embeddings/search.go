package embeddings

// M7-D16: what search by meaning needs beyond Similar: which fields of a base
// a caller can search by meaning, and the records most like a record, from
// that record's own vectors (no provider call).

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/tables"
)

// ReadyField is a field with ready vectors that the caller reads in full.
type ReadyField struct {
	FieldID uuid.UUID
	// Model is the model the field's vectors were made with: a search text
	// must be embedded with the same one.
	Model string
	Dims  int
}

// ReadyFields lists, for each of the tables of a base, the fields whose
// vectors are ready and which the caller may read in full: visible, and
// personal only in clear (the rule of Similar). The tables must be loaded for
// the caller, with their fields and Access (Access.Narrow). A table without
// such a field is not in the map, so a field the caller cannot read in full
// changes nothing about the answer: it is as if it had no vectors. Fields come
// in the order of the table. Without pgvector the map is empty.
func (s *Service) ReadyFields(ctx context.Context, q db.Querier, baseID uuid.UUID, list []tables.Table) (map[uuid.UUID][]ReadyField, error) {
	out := map[uuid.UUID][]ReadyField{}
	if !s.ready() {
		return out, nil
	}
	rows, err := q.Query(ctx, `
		SELECT field_id, table_id, model, coalesce(dims, 0) FROM deskdb.embedding_fields
		WHERE base_id = $1 AND state = $2`, baseID, StateReady)
	if err != nil {
		return nil, fmt.Errorf("embeddings: ready fields: %w", err)
	}
	type ready struct {
		model string
		dims  int
		table uuid.UUID
	}
	byField := map[uuid.UUID]ready{}
	for rows.Next() {
		var id uuid.UUID
		var r ready
		if err := rows.Scan(&id, &r.table, &r.model, &r.dims); err != nil {
			rows.Close()
			return nil, fmt.Errorf("embeddings: ready fields: %w", err)
		}
		byField[id] = r
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("embeddings: ready fields: %w", err)
	}
	for _, t := range list {
		for _, f := range t.Fields {
			r, ok := byField[f.ID]
			if !ok || r.table != t.ID || !readable(t, f.ID) {
				continue
			}
			out[t.ID] = append(out[t.ID], ReadyField{FieldID: f.ID, Model: r.model, Dims: r.dims})
		}
	}
	return out, nil
}

// SimilarToRecord ranks the records of t by how near their vectors are to the
// vectors of the record itself, nearest first, at most k (1 to 100); the
// record is not in the answer. Each field the caller reads in full that has
// a vector for the record is compared with the same field of the others, and
// a record counts with its nearest field. No provider is asked: the vectors
// are the ones stored. A record without a vector, or a table without ready
// fields, has no similar records (an empty answer, no error).
func (s *Service) SimilarToRecord(ctx context.Context, tx pgx.Tx, t tables.Table, recordID uuid.UUID, k int) ([]Hit, error) {
	k = min(max(k, 1), MaxK)
	if !s.ready() {
		return nil, nil
	}
	var best map[uuid.UUID]Hit
	for _, f := range t.Fields {
		if !readable(t, f.ID) {
			continue
		}
		r, ok, err := s.current(ctx, tx, f.ID)
		if err != nil {
			return nil, err
		}
		if !ok || r.State != StateReady {
			continue
		}
		vec, found, err := s.vectorOf(ctx, tx, t, r, recordID)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		hits, err := s.Similar(ctx, tx, t, []uuid.UUID{f.ID}, vec, k+1, nil)
		if err != nil {
			return nil, err
		}
		if best == nil {
			best = map[uuid.UUID]Hit{}
		}
		for _, h := range hits {
			if h.RecordID == recordID {
				continue
			}
			if old, seen := best[h.RecordID]; !seen || h.Distance < old.Distance {
				best[h.RecordID] = h
			}
		}
	}
	out := make([]Hit, 0, len(best))
	for _, h := range best {
		out = append(out, h)
	}
	slices.SortFunc(out, func(a, b Hit) int {
		switch {
		case a.Distance < b.Distance:
			return -1
		case a.Distance > b.Distance:
			return 1
		}
		return strings.Compare(a.RecordID.String(), b.RecordID.String())
	})
	if len(out) > k {
		out = out[:k]
	}
	return out, nil
}

// vectorOf reads the stored vector of one record of a field.
func (s *Service) vectorOf(ctx context.Context, tx pgx.Tx, t tables.Table, r row, recordID uuid.UUID) ([]float32, bool, error) {
	var text string
	err := tx.QueryRow(ctx, `SELECT vec::text FROM `+qualified(t.SchemaName, r.SideTable)+` WHERE id = $1`, recordID).Scan(&text)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("embeddings: read vector: %w", err)
	}
	vec, err := parseVector(text)
	if err != nil {
		return nil, false, err
	}
	return vec, true, nil
}

// parseVector reads pgvector's text form, "[0.1,0.2]".
func parseVector(text string) ([]float32, error) {
	text = strings.TrimSpace(text)
	text = strings.TrimSuffix(strings.TrimPrefix(text, "["), "]")
	if text == "" {
		return nil, fmt.Errorf("embeddings: empty vector")
	}
	parts := strings.Split(text, ",")
	out := make([]float32, len(parts))
	for i, p := range parts {
		x, err := strconv.ParseFloat(strings.TrimSpace(p), 32)
		if err != nil {
			return nil, fmt.Errorf("embeddings: read vector: %w", err)
		}
		out[i] = float32(x)
	}
	return out, nil
}
