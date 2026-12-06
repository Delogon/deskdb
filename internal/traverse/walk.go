package traverse

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/fieldtypes"
)

// hop is one link met while expanding a record.
type hop struct {
	from  uuid.UUID // the record the walk came from
	other uuid.UUID // the record on the other end
	edge  Edge
	// in is set when the walk went against the way the field points.
	in bool
}

type edgeKey struct{ field, from, to uuid.UUID }

// walker runs one plan.
type walker struct {
	svc *Service
	tx  pgx.Tx
	p   *plan
	// tableOf is the table of every record met.
	tableOf map[uuid.UUID]uuid.UUID
	// cut is set when a cap or a hidden field cut the answer.
	cut bool
}

func (w *walker) run(ctx context.Context) (Result, error) {
	if err := w.checkStart(ctx); err != nil {
		return Result{}, err
	}
	var res Result
	var err error
	if w.p.req.Mode == ModePath {
		res, err = w.path(ctx)
	} else {
		res, err = w.expand(ctx)
	}
	if err != nil {
		return Result{}, err
	}
	if w.cut {
		res.Truncated = true
	} else if hidden, err := w.hiddenBeyond(ctx, res.Nodes); err != nil {
		return Result{}, err
	} else if hidden {
		res.Truncated = true
	}
	return res, nil
}

// checkStart refuses start records that do not exist in the start table.
func (w *walker) checkStart(ctx context.Context) error {
	t := w.p.tables[w.p.req.TableID]
	unique := slices.Compact(sortedIDs(w.p.req.Start))
	// The labels query is the existence check: it reads only what the caller
	// may see of the table, and only ids.
	found, err := w.labels(ctx, t, unique)
	if err != nil {
		return err
	}
	if len(found) != len(unique) {
		return notFoundRecord()
	}
	for _, id := range unique {
		w.tableOf[id] = w.p.req.TableID
	}
	return nil
}

// sides returns the fields to follow out of and into a record of a table, for
// the way each field is followed. reverse turns every direction round (the
// far end of a path search walks the other way).
func (w *walker) sides(table uuid.UUID, reverse bool) (out, in []uuid.UUID) {
	for _, id := range w.p.order {
		f := w.p.fields[id]
		d := w.p.direction(f)
		if reverse {
			switch d {
			case DirectionOut:
				d = DirectionIn
			case DirectionIn:
				d = DirectionOut
			}
		}
		// A record is the source of a link only through a field of its own
		// table, and the target only through a field that links to its table.
		if f.table == table && (d == DirectionOut || d == DirectionBoth) {
			out = append(out, id)
		}
		if f.target == table && (d == DirectionIn || d == DirectionBoth) {
			in = append(in, id)
		}
	}
	return out, in
}

// step follows the links of a set of records of one table by one level.
// Records with more links than the fan-out cap keep the first ones and cut
// the answer.
func (w *walker) step(ctx context.Context, table uuid.UUID, nodes []uuid.UUID, reverse bool) ([]hop, error) {
	out, in := w.sides(table, reverse)
	if len(out)+len(in) == 0 || len(nodes) == 0 {
		return nil, nil
	}
	rows, err := w.tx.Query(ctx, `
		SELECT n.node, e.dir, e.field_id, e.src, e.tgt
		FROM unnest($1::uuid[]) AS n(node)
		CROSS JOIN LATERAL (
			(SELECT 0 AS dir, l.field_id, l.source_record_id AS src, l.target_record_id AS tgt
			 FROM deskdb.links l
			 WHERE l.field_id = ANY($2::uuid[]) AND l.source_record_id = n.node
			 ORDER BY l.field_id, l.ordinal LIMIT $4)
			UNION ALL
			(SELECT 1, l.field_id, l.source_record_id, l.target_record_id
			 FROM deskdb.links l
			 WHERE l.field_id = ANY($3::uuid[]) AND l.target_record_id = n.node
			 ORDER BY l.field_id, l.source_record_id LIMIT $4)
		) e`, nodes, out, in, fieldtypes.FanOut+1)
	if err != nil {
		return nil, fmt.Errorf("traverse: walk: %w", err)
	}
	defer rows.Close()
	type count struct {
		node uuid.UUID
		dir  int
	}
	seen := map[count]int{}
	var hops []hop
	for rows.Next() {
		var node, field, src, tgt uuid.UUID
		var dir int
		if err := rows.Scan(&node, &dir, &field, &src, &tgt); err != nil {
			return nil, fmt.Errorf("traverse: walk: %w", err)
		}
		k := count{node, dir}
		seen[k]++
		if seen[k] > fieldtypes.FanOut {
			w.cut = true
			continue
		}
		h := hop{from: node, other: tgt, edge: Edge{From: src, To: tgt, FieldID: field}}
		if dir == 1 {
			h.other, h.in = src, true
		}
		hops = append(hops, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("traverse: walk: %w", err)
	}
	// A fixed order, whatever order the database answered in.
	slices.SortFunc(hops, func(a, b hop) int {
		if c := strings.Compare(a.from.String(), b.from.String()); c != 0 {
			return c
		}
		if c := strings.Compare(a.edge.FieldID.String(), b.edge.FieldID.String()); c != 0 {
			return c
		}
		return strings.Compare(a.other.String(), b.other.String())
	})
	return hops, nil
}

// otherTable is the table of the record at the far end of a hop.
func (w *walker) otherTable(h hop) uuid.UUID {
	f := w.p.fields[h.edge.FieldID]
	if h.in {
		return f.table
	}
	return f.target
}

// expand is the walk of the modes neighbours, subtree and ancestors: level by
// level from the start, every record once. A record met again (a loop, or two
// ways to the same record) is not walked again; the link to it is kept.
func (w *walker) expand(ctx context.Context) (Result, error) {
	depth := map[uuid.UUID]int{}
	var nodes []Node
	frontier := map[uuid.UUID][]uuid.UUID{}
	for _, id := range slices.Compact(sortedIDs(w.p.req.Start)) {
		depth[id] = 0
		nodes = append(nodes, Node{ID: id, TableID: w.p.req.TableID})
		frontier[w.p.req.TableID] = append(frontier[w.p.req.TableID], id)
	}
	edges := map[edgeKey]Edge{}
	var order []edgeKey
	for level := 1; level <= w.p.maxDepth && len(frontier) > 0; level++ {
		next := map[uuid.UUID][]uuid.UUID{}
		for _, table := range sortedIDs(mapKeys(frontier)) {
			hops, err := w.step(ctx, table, frontier[table], false)
			if err != nil {
				return Result{}, err
			}
			for _, h := range hops {
				if _, known := depth[h.other]; !known {
					if len(nodes) >= w.p.limit {
						w.cut = true
						continue
					}
					t := w.otherTable(h)
					depth[h.other] = level
					w.tableOf[h.other] = t
					nodes = append(nodes, Node{ID: h.other, TableID: t, Depth: level})
					next[t] = append(next[t], h.other)
				}
				k := edgeKey{h.edge.FieldID, h.edge.From, h.edge.To}
				if _, dup := edges[k]; !dup {
					edges[k] = h.edge
					order = append(order, k)
				}
			}
		}
		frontier = next
	}
	res := Result{Nodes: nodes, Edges: make([]Edge, 0, len(order))}
	for _, k := range order {
		res.Edges = append(res.Edges, edges[k])
	}
	return res, nil
}

func mapKeys[V any](m map[uuid.UUID]V) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// hiddenBeyond reports whether a link field the caller may not walk (hidden
// from them, or into a table they may not see) holds a link at one of the
// records reached. The answer is only "yes": it names nothing.
func (w *walker) hiddenBeyond(ctx context.Context, nodes []Node) (bool, error) {
	if len(w.p.skipped) == 0 || len(nodes) == 0 {
		return false, nil
	}
	ids := make([]uuid.UUID, len(nodes))
	for i, n := range nodes {
		ids[i] = n.ID
	}
	var hidden bool
	err := w.tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.links WHERE field_id = ANY($1::uuid[]) AND source_record_id = ANY($2::uuid[]))
		    OR EXISTS (SELECT 1 FROM deskdb.links WHERE field_id = ANY($1::uuid[]) AND target_record_id = ANY($2::uuid[]))`,
		w.p.skipped, ids).Scan(&hidden)
	if err != nil {
		return false, fmt.Errorf("traverse: walk: %w", err)
	}
	return hidden, nil
}
