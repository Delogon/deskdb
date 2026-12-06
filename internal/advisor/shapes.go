package advisor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
)

// MaxShapesPerTable bounds the shapes kept per table, in memory and stored.
const MaxShapesPerTable = 200

// Operator classes of a filter condition. Only the ones a B-tree can serve
// are kept.
const (
	OpEq    = "eq"
	OpRange = "range"
)

// SortTerm is one sort of a shape.
type SortTerm struct {
	FieldID uuid.UUID `json:"field"`
	Dir     string    `json:"dir"` // "asc" or "desc"
}

// FilterTerm is one condition of a shape that has to hold for a row to match.
// There is never a value in it.
type FilterTerm struct {
	FieldID uuid.UUID `json:"field"`
	Op      string    `json:"op"` // OpEq or OpRange
}

// Shape is what a list query asks for, without its values.
type Shape struct {
	Sorts   []SortTerm
	Filters []FilterTerm
}

const (
	maxTerms = 16
	termSize = 17 // a field id and one byte
)

// opClass maps an operator of a filter condition to its class, or 0.
func opClass(op string) byte {
	switch op {
	case "eq":
		return 'e'
	case "gt", "gte", "lt", "lte":
		return 'r'
	}
	return 0
}

type term struct {
	id    uuid.UUID
	class byte
}

// collect gathers the conditions that must all hold: the leaves of the
// filter's top level "and" groups. Anything under an "or" is left out.
func collect(f *api.Filter, out []term, depth int) []term {
	if f == nil || depth > 8 {
		return out
	}
	switch f.Operator {
	case "and":
		for i := range f.Args {
			out = collect(&f.Args[i], out, depth+1)
		}
	case "or":
	default:
		if c := opClass(f.Operator); c != 0 && f.FieldID != nil && len(out) < maxTerms {
			out = append(out, term{*f.FieldID, c})
		}
	}
	return out
}

func lessTerm(a, b term) bool {
	for i := range a.id {
		if a.id[i] != b.id[i] {
			return a.id[i] < b.id[i]
		}
	}
	return a.class < b.class
}

// shapeKey writes the canonical form of a query's shape into buf: the sorts in
// order, a separator, then the conditions in a fixed order. It reports false
// when there is nothing an index could serve. It allocates only when buf is
// too small.
func shapeKey(buf []byte, sorts []api.Sort, filter *api.Filter) ([]byte, bool) {
	var arr [maxTerms]term
	terms := collect(filter, arr[:0], 0)
	for i := 1; i < len(terms); i++ { // insertion sort: a handful of terms
		for j := i; j > 0 && lessTerm(terms[j], terms[j-1]); j-- {
			terms[j], terms[j-1] = terms[j-1], terms[j]
		}
	}
	buf = append(buf[:0], 0) // the number of sorts
	n := 0
	for _, s := range sorts {
		if n == maxTerms {
			break
		}
		d := byte('a')
		if s.Direction == api.Descending {
			d = 'd'
		}
		buf = append(buf, s.FieldID[:]...)
		buf = append(buf, d)
		n++
	}
	buf[0] = byte(n)
	var last term
	for i, t := range terms {
		if i > 0 && t == last {
			continue
		}
		last = t
		buf = append(buf, t.id[:]...)
		buf = append(buf, t.class)
	}
	return buf, len(buf) > 1
}

// decodeShape reads a canonical key back.
func decodeShape(key string) Shape {
	var sh Shape
	if key == "" {
		return sh
	}
	n := int(key[0])
	i := 1
	for ; n > 0 && i+termSize <= len(key); n-- {
		var id uuid.UUID
		copy(id[:], key[i:i+16])
		dir := "asc"
		if key[i+16] == 'd' {
			dir = "desc"
		}
		sh.Sorts = append(sh.Sorts, SortTerm{id, dir})
		i += termSize
	}
	for i+termSize <= len(key) {
		var id uuid.UUID
		copy(id[:], key[i:i+16])
		op := OpEq
		if key[i+16] == 'r' {
			op = OpRange
		}
		sh.Filters = append(sh.Filters, FilterTerm{id, op})
		i += termSize
	}
	return sh
}

// ShapeOf returns the shape of a saved view's or an API call's sorts and
// filter, the same way the recorder sees them.
func ShapeOf(sorts []api.Sort, filter *api.Filter) (Shape, string, bool) {
	var buf [256]byte
	key, ok := shapeKey(buf[:0], sorts, filter)
	if !ok {
		return Shape{}, "", false
	}
	return decodeShape(string(key)), string(key), true
}

// hashKey is the stored form of a canonical key.
func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

type entry struct {
	key   string
	uses  int64
	total int64 // microseconds
	max   int64
	first time.Time
	last  time.Time
}

// Recorder keeps the shapes of the list queries in memory until Flush adds
// them to deskdb.query_shapes. Recording is one mutex and one map lookup.
type Recorder struct {
	mu      sync.Mutex
	byTable map[uuid.UUID]map[string]*entry
	now     func() time.Time
}

// NewRecorder creates an empty recorder.
func NewRecorder() *Recorder {
	return &Recorder{byTable: map[uuid.UUID]map[string]*entry{}, now: time.Now}
}

// RecordShape is called by the records service after a first page was read.
func (r *Recorder) RecordShape(tableID uuid.UUID, sorts []api.Sort, filter *api.Filter, took time.Duration) {
	var buf [192]byte
	key, ok := shapeKey(buf[:0], sorts, filter)
	if !ok {
		return
	}
	micros := took.Microseconds()
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.byTable[tableID]
	if m == nil {
		m = make(map[string]*entry, 8)
		r.byTable[tableID] = m
	}
	if e := m[string(key)]; e != nil { // no allocation: the compiler elides the conversion
		e.uses++
		e.total += micros
		e.max = max(e.max, micros)
		e.last = now
		return
	}
	if len(m) >= MaxShapesPerTable {
		evict(m)
	}
	k := string(key)
	m[k] = &entry{key: k, uses: 1, total: micros, max: micros, first: now, last: now}
}

// evict drops the rarest shape, the oldest of those.
func evict(m map[string]*entry) {
	var worst *entry
	for _, e := range m {
		if worst == nil || e.uses < worst.uses || (e.uses == worst.uses && e.last.Before(worst.last)) {
			worst = e
		}
	}
	if worst != nil {
		delete(m, worst.key)
	}
}

// drain takes everything recorded so far.
func (r *Recorder) drain() map[uuid.UUID]map[string]*entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.byTable
	r.byTable = map[uuid.UUID]map[string]*entry{}
	return out
}

// restore puts drained entries back after a failed flush.
func (r *Recorder) restore(d map[uuid.UUID]map[string]*entry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for tid, m := range d {
		cur := r.byTable[tid]
		if cur == nil {
			cur = map[string]*entry{}
			r.byTable[tid] = cur
		}
		for k, e := range m {
			if c := cur[k]; c != nil {
				c.uses += e.uses
				c.total += e.total
				c.max = max(c.max, e.max)
				c.first = minTime(c.first, e.first)
			} else if len(cur) < MaxShapesPerTable {
				cur[k] = e
			}
		}
	}
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// Pending reports how many shapes wait in memory (for tests and metrics).
func (r *Recorder) Pending() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, m := range r.byTable {
		n += len(m)
	}
	return n
}

// Flush adds the shapes recorded since the last flush to deskdb.query_shapes
// and keeps at most MaxShapesPerTable per table, the most used and the most
// recent.
func (s *Service) Flush(ctx context.Context) error {
	drained := s.Shapes.drain()
	if len(drained) == 0 {
		return nil
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for tid, m := range drained {
			for k, e := range m {
				sh := decodeShape(k)
				sorts, _ := json.Marshal(nonNil(sh.Sorts))
				filters, _ := json.Marshal(nonNilF(sh.Filters))
				// A table deleted meanwhile is not an error: the insert
				// selects nothing.
				if _, err := tx.Exec(ctx, `
					INSERT INTO deskdb.query_shapes (table_id, shape_key, sorts, filters, uses, total_micros, max_micros, first_seen, last_seen)
					SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9 WHERE EXISTS (SELECT 1 FROM deskdb.tables WHERE id = $1)
					ON CONFLICT (table_id, shape_key) DO UPDATE SET
					  uses = deskdb.query_shapes.uses + EXCLUDED.uses,
					  total_micros = deskdb.query_shapes.total_micros + EXCLUDED.total_micros,
					  max_micros = GREATEST(deskdb.query_shapes.max_micros, EXCLUDED.max_micros),
					  last_seen = GREATEST(deskdb.query_shapes.last_seen, EXCLUDED.last_seen)`,
					tid, hashKey(k), sorts, filters, e.uses, e.total, e.max, e.first, e.last); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `
				DELETE FROM deskdb.query_shapes q WHERE q.table_id = $1 AND q.shape_key NOT IN (
				  SELECT shape_key FROM deskdb.query_shapes WHERE table_id = $1
				  ORDER BY uses DESC, last_seen DESC LIMIT $2)`, tid, MaxShapesPerTable); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.Shapes.restore(drained)
		return err
	}
	return nil
}

func nonNil(s []SortTerm) []SortTerm {
	if s == nil {
		return []SortTerm{}
	}
	return s
}

func nonNilF(s []FilterTerm) []FilterTerm {
	if s == nil {
		return []FilterTerm{}
	}
	return s
}

// storedShape is a row of deskdb.query_shapes.
type storedShape struct {
	Key      string
	Shape    Shape
	Uses     int64
	TotalMS  float64
	MaxMS    float64
	LastSeen time.Time
}

func (s *Service) storedShapes(ctx context.Context, tableID uuid.UUID) ([]storedShape, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT shape_key, sorts, filters, uses, total_micros, max_micros, last_seen
		FROM deskdb.query_shapes WHERE table_id = $1 ORDER BY uses DESC, last_seen DESC`, tableID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []storedShape
	for rows.Next() {
		var (
			st             storedShape
			sorts, filters []byte
			total, mx      int64
		)
		if err := rows.Scan(&st.Key, &sorts, &filters, &st.Uses, &total, &mx, &st.LastSeen); err != nil {
			return nil, err
		}
		if json.Unmarshal(sorts, &st.Shape.Sorts) != nil || json.Unmarshal(filters, &st.Shape.Filters) != nil {
			continue
		}
		st.TotalMS, st.MaxMS = float64(total)/1000, float64(mx)/1000
		out = append(out, st)
	}
	return out, rows.Err()
}
