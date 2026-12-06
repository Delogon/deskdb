package traverse

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

func notFoundRecord() error { return kernel.NotFound("record") }

// labels reads which of the records exist in a table, and their labels.
func (w *walker) labels(ctx context.Context, t tables.Table, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	return w.svc.records.Labels(ctx, w.tx, t, ids)
}

// side is one end of a path search.
type side struct {
	reverse  bool
	level    int
	dist     map[uuid.UUID]int
	via      map[uuid.UUID]hop // how the walk reached a record: hop.from is the record before
	frontier map[uuid.UUID][]uuid.UUID
	size     int
}

func newSide(start, table uuid.UUID, reverse bool) *side {
	return &side{
		reverse:  reverse,
		dist:     map[uuid.UUID]int{start: 0},
		via:      map[uuid.UUID]hop{},
		frontier: map[uuid.UUID][]uuid.UUID{table: {start}},
		size:     1,
	}
}

// path finds one shortest connection between the start record and "to" by a
// breadth-first search from both ends: the end with the smaller frontier
// grows by one level at a time until the two searches meet. The number of
// records looked at is bounded by the cap on nodes, and the length by the
// depth cap; a search that stopped at a cap says so.
func (w *walker) path(ctx context.Context) (Result, error) {
	start, to := w.p.req.Start[0], *w.p.req.To
	found := false
	res := Result{Found: &found}
	if start == to {
		found = true
		res.Nodes = []Node{{ID: start, TableID: w.p.req.TableID}}
		res.Path = []uuid.UUID{start}
		return res, nil
	}
	// The far end is a record of some table of the base: it is found by
	// reaching it. It is searched from every table a walked field could name,
	// which is done by letting its frontier hold the record under each table
	// that is the end of a walked field.
	fwd := newSide(start, w.p.req.TableID, false)
	bwd := &side{
		reverse: true, dist: map[uuid.UUID]int{to: 0}, via: map[uuid.UUID]hop{},
		frontier: map[uuid.UUID][]uuid.UUID{}, size: 1,
	}
	for _, id := range w.p.order {
		f := w.p.fields[id]
		for _, t := range []uuid.UUID{f.table, f.target} {
			if !slices.Contains(bwd.frontier[t], to) {
				bwd.frontier[t] = append(bwd.frontier[t], to)
			}
		}
	}
	w.tableOf[start] = w.p.req.TableID

	var meet uuid.UUID
	best := -1
	for fwd.level+bwd.level < w.p.maxDepth && best < 0 {
		grow, other := fwd, bwd
		if bwd.size < fwd.size {
			grow, other = bwd, fwd
		}
		if len(grow.frontier) == 0 {
			grow, other = other, grow
			if len(grow.frontier) == 0 {
				break
			}
		}
		if len(fwd.dist)+len(bwd.dist) >= w.p.maxNodes {
			w.cut = true
			break
		}
		if err := w.grow(ctx, grow); err != nil {
			return Result{}, err
		}
		// Every record both ends have reached is a meeting point; the one with
		// the shortest total is on a shortest path.
		for id, d := range grow.dist {
			if od, ok := other.dist[id]; ok && (best < 0 || d+od < best) {
				best, meet = d+od, id
			}
		}
	}
	if best < 0 {
		if len(fwd.frontier) > 0 && len(bwd.frontier) > 0 {
			// Stopped by the depth cap or the node cap, not by running out of links.
			w.cut = true
		}
		return res, nil
	}
	found = true
	// Walk back from the meeting point to both ends.
	var chain []uuid.UUID
	var edges []Edge
	for at := meet; at != start; {
		h := fwd.via[at]
		chain = append(chain, at)
		edges = append(edges, h.edge)
		at = h.from
	}
	chain = append(chain, start)
	slices.Reverse(chain)
	slices.Reverse(edges)
	for at := meet; at != to; {
		h := bwd.via[at]
		at = h.from
		chain = append(chain, at)
		edges = append(edges, h.edge)
	}
	res.Path = chain
	res.Edges = edges
	for i, id := range chain {
		t, ok := w.tableOf[id]
		if !ok {
			t = w.p.req.TableID
		}
		res.Nodes = append(res.Nodes, Node{ID: id, TableID: t, Depth: i})
	}
	return res, nil
}

// grow expands one end of the search by one level.
func (w *walker) grow(ctx context.Context, s *side) error {
	next := map[uuid.UUID][]uuid.UUID{}
	size := 0
	s.level++
	level := s.level
	for _, table := range sortedIDs(mapKeys(s.frontier)) {
		hops, err := w.step(ctx, table, s.frontier[table], s.reverse)
		if err != nil {
			return err
		}
		for _, h := range hops {
			if _, known := s.dist[h.other]; known {
				continue
			}
			t := w.otherTable(h)
			if _, set := w.tableOf[h.from]; !set {
				w.tableOf[h.from] = table
			}
			s.dist[h.other] = level
			s.via[h.other] = h
			if _, set := w.tableOf[h.other]; !set {
				w.tableOf[h.other] = t
			}
			next[t] = append(next[t], h.other)
			size++
		}
	}
	s.frontier, s.size = next, size
	return nil
}
