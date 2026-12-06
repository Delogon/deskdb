package tables

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Edge is one read: Field computes from DependsOn, which is a field or, when
// Table is true, a table of the same base.
type Edge struct {
	Field     uuid.UUID
	DependsOn uuid.UUID
	Table     bool
}

// graphNode is a live field of the base as the graph sees it.
type graphNode struct {
	field     Field
	tableName string
}

// Graph is the dependency graph of one base: its live fields and tables,
// and an edge for everything a computed field reads (docs/DEPENDENCIES.md
// §1). A schema change loads it inside its transaction, under the base lock,
// so for the check that uses it the graph is complete and current.
type Graph struct {
	nodes    map[uuid.UUID]graphNode
	tables   map[uuid.UUID]string
	fields   []uuid.UUID          // every node, in table and field order
	reads    map[uuid.UUID][]Edge // by field: what it reads
	readBy   map[uuid.UUID][]Edge // by field or table: what reads it
	seenEdge map[Edge]bool
	// personalTables are the tables flagged as personal data (M6-A19).
	personalTables map[uuid.UUID]bool
}

func newGraph() *Graph {
	return &Graph{
		nodes:          map[uuid.UUID]graphNode{},
		tables:         map[uuid.UUID]string{},
		reads:          map[uuid.UUID][]Edge{},
		readBy:         map[uuid.UUID][]Edge{},
		seenEdge:       map[Edge]bool{},
		personalTables: map[uuid.UUID]bool{},
	}
}

// qualifiedFieldColumns is fieldColumns on the deskdb.fields alias f, for
// a query that joins the table.
var qualifiedFieldColumns = "f." + strings.ReplaceAll(fieldColumns, ", ", ", f.")

// loadGraph reads the live tables and fields of a base and derives their
// edges from the field options.
func (s *Service) loadGraph(ctx context.Context, q db.Querier, baseID uuid.UUID) (*Graph, error) {
	g := newGraph()
	rows, err := q.Query(ctx, `
		SELECT t.id, t.name, t.personal_data FROM deskdb.tables t
		JOIN deskdb.bases b ON b.id = t.base_id
		WHERE t.base_id = $1 AND t.deleted_at IS NULL AND b.deleted_at IS NULL`, baseID)
	if err != nil {
		return nil, fmt.Errorf("tables: read tables for dependencies: %w", err)
	}
	for rows.Next() {
		var id uuid.UUID
		var name string
		var personal bool
		if err := rows.Scan(&id, &name, &personal); err != nil {
			rows.Close()
			return nil, err
		}
		g.tables[id] = name
		if personal {
			g.personalTables[id] = true
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, fmt.Errorf("tables: read tables for dependencies: %w", err)
	}

	rows, err = q.Query(ctx, `SELECT `+qualifiedFieldColumns+`, t.name FROM deskdb.fields f
		JOIN deskdb.tables t ON t.id = f.table_id
		JOIN deskdb.bases b ON b.id = t.base_id
		WHERE t.base_id = $1 AND f.deleted_at IS NULL AND t.deleted_at IS NULL AND b.deleted_at IS NULL
		ORDER BY t.ordinal, t.id, f.ordinal, f.id`, baseID)
	if err != nil {
		return nil, fmt.Errorf("tables: read fields for dependencies: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var tableName string
		f, err := scanFieldWith(rows, &tableName)
		if err != nil {
			return nil, err
		}
		deps, computed, err := s.dependenciesOf(f)
		if err != nil {
			return nil, err
		}
		if !computed {
			deps = fieldtypes.Dependencies{}
		}
		g.add(f, tableName, deps)
	}
	return g, rows.Err()
}

// dependenciesOf reports what a field reads, and whether it is a computed
// field at all.
func (s *Service) dependenciesOf(f Field) (fieldtypes.Dependencies, bool, error) {
	typ, known := s.types.Get(f.Type)
	if !known {
		return fieldtypes.Dependencies{}, false, fmt.Errorf("tables: field type is not registered: %s", f.Type)
	}
	d, ok := typ.(fieldtypes.Dependent)
	if !ok {
		return fieldtypes.Dependencies{}, false, nil
	}
	deps, err := d.Dependencies(f.Options)
	if err != nil {
		return fieldtypes.Dependencies{}, true, fmt.Errorf("tables: read dependencies of field %s: %w", f.ID, err)
	}
	return deps, true, nil
}

// add inserts a field and its edges. Dependencies that are not live, a
// field in the trash or a table of another base, still become edges: the
// graph reports what the options say, and the write paths refuse such a
// field before it is stored.
func (g *Graph) add(f Field, tableName string, deps fieldtypes.Dependencies) {
	g.nodes[f.ID] = graphNode{field: f, tableName: tableName}
	g.fields = append(g.fields, f.ID)
	for _, id := range deps.Fields {
		g.addEdge(Edge{Field: f.ID, DependsOn: id})
	}
	for _, id := range deps.Tables {
		g.addEdge(Edge{Field: f.ID, DependsOn: id, Table: true})
	}
}

func (g *Graph) addEdge(e Edge) {
	if e.DependsOn == uuid.Nil || g.seenEdge[e] {
		return
	}
	g.seenEdge[e] = true
	g.reads[e.Field] = append(g.reads[e.Field], e)
	g.readBy[e.DependsOn] = append(g.readBy[e.DependsOn], e)
}

// Field returns a live field of the base.
func (g *Graph) Field(id uuid.UUID) (Field, bool) {
	n, ok := g.nodes[id]
	return n.field, ok
}

// FieldCount is the number of live fields in the graph.
func (g *Graph) FieldCount() int { return len(g.fields) }

// HasTable reports whether a table of the base is live.
func (g *Graph) HasTable(id uuid.UUID) bool {
	_, ok := g.tables[id]
	return ok
}

// TableName is the name of a live table of the base.
func (g *Graph) TableName(id uuid.UUID) string { return g.tables[id] }

// fieldsOf lists the live fields of a table, in order.
func (g *Graph) fieldsOf(tableID uuid.UUID) []uuid.UUID {
	var out []uuid.UUID
	for _, id := range g.fields {
		if g.nodes[id].field.TableID == tableID {
			out = append(out, id)
		}
	}
	return out
}

// impact lists the fields that read any of the roots, directly and through
// other dependent fields, breadth first. A root is a field or a table. Fields
// of skipTable, when it is not zero, are left out: they go away with what is
// changed. Each field is listed once, by its shortest path.
func (g *Graph) impact(roots []uuid.UUID, skipTable uuid.UUID) api.Impact {
	out := api.Impact{Direct: []api.DependencyImpact{}, Transitive: []api.DependencyImpact{}}
	seen := map[uuid.UUID]bool{}
	for _, root := range roots {
		seen[root] = true
	}
	skipped := func(id uuid.UUID) bool {
		return skipTable != uuid.Nil && g.nodes[id].field.TableID == skipTable
	}
	type step struct {
		id   uuid.UUID
		via  uuid.UUID
		path []uuid.UUID
	}
	var queue []step
	enqueue := func(e Edge, via uuid.UUID, path []uuid.UUID) {
		if seen[e.Field] || skipped(e.Field) {
			return
		}
		seen[e.Field] = true
		queue = append(queue, step{e.Field, via, path})
	}
	for _, root := range roots {
		for _, e := range g.readBy[root] {
			enqueue(e, root, []uuid.UUID{e.Field})
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		node := g.nodes[cur.id]
		item := api.DependencyImpact{
			FieldID: cur.id, Name: node.field.Name, Type: string(node.field.Type),
			TableID: node.field.TableID, TableName: node.tableName, Path: cur.path, Via: cur.via,
		}
		if len(cur.path) == 1 {
			out.Direct = append(out.Direct, item)
		} else {
			out.Transitive = append(out.Transitive, item)
		}
		for _, e := range g.readBy[cur.id] {
			enqueue(e, cur.id, append(slices.Clone(cur.path), e.Field))
		}
	}
	out.Total = len(out.Direct) + len(out.Transitive)
	return out
}

// impactOf is what a change to one field touches.
func (g *Graph) impactOf(fieldID uuid.UUID) api.Impact {
	return g.impact([]uuid.UUID{fieldID}, uuid.Nil)
}

// impactOfTable is what moving a table away touches: the links that point at
// it and the fields that read its fields, and what reads those. The table's
// own fields go with it and are not listed.
func (g *Graph) impactOfTable(tableID uuid.UUID) api.Impact {
	roots := append([]uuid.UUID{tableID}, g.fieldsOf(tableID)...)
	return g.impact(roots, tableID)
}

// cycle reports whether field, reading deps in place of its stored edges,
// would depend on itself through field-to-field edges, and returns the chain
// that closes the cycle, from the field back to it. A table has no outgoing
// edges, so a self-link never closes one.
func (g *Graph) cycle(field uuid.UUID, deps fieldtypes.Dependencies) []uuid.UUID {
	next := func(id uuid.UUID) []uuid.UUID {
		if id == field {
			return deps.Fields
		}
		var out []uuid.UUID
		for _, e := range g.reads[id] {
			if !e.Table {
				out = append(out, e.DependsOn)
			}
		}
		return out
	}
	done := map[uuid.UUID]bool{}
	var path []uuid.UUID
	var walk func(uuid.UUID) []uuid.UUID
	walk = func(id uuid.UUID) []uuid.UUID {
		if id == field {
			return append(slices.Clone(path), field)
		}
		if done[id] {
			return nil
		}
		done[id] = true
		path = append(path, id)
		for _, n := range next(id) {
			if found := walk(n); found != nil {
				return found
			}
		}
		path = path[:len(path)-1]
		return nil
	}
	for _, n := range deps.Fields {
		path = nil
		if n == uuid.Nil {
			continue
		}
		if found := walk(n); found != nil {
			return append([]uuid.UUID{field}, found...)
		}
	}
	return nil
}

// refs lists the live fields of the base for a Preparer or a Revalidator.
// When changed names a field of the graph, it stands in for that field with
// its proposed definition; when it names the field being prepared, it is
// left out.
func (g *Graph) refs(changed Field) []fieldtypes.FieldRef {
	out := make([]fieldtypes.FieldRef, 0, len(g.fields))
	for _, id := range g.fields {
		n := g.nodes[id]
		f := n.field
		if changed.ID != uuid.Nil && changed.ID == id {
			if changed.Type == "" {
				continue
			}
			f = Field{ID: id, TableID: f.TableID, Name: f.Name, Type: changed.Type, Options: changed.Options, PhysicalName: f.PhysicalName}
		}
		out = append(out, fieldtypes.FieldRef{
			ID: f.ID, TableID: f.TableID, Name: f.Name, Type: f.Type,
			PhysicalName: f.PhysicalName, Options: f.Options,
		})
	}
	return out
}

// lockBase takes the base schema lock for the transaction. Schema changes
// are serialised per base, because a dependency crosses tables: a link on
// one table reads another, and a lookup reads a field of it. It is taken
// before any table row is locked, so every path takes locks in the same
// order.
func lockBase(ctx context.Context, tx pgx.Tx, baseID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"base:"+baseID.String()); err != nil {
		return fmt.Errorf("tables: lock base: %w", err)
	}
	return nil
}

// baseOfTable reads the base of a table without locking anything. A table
// never moves between bases, so the answer stays good while the lock is
// taken.
func baseOfTable(ctx context.Context, q db.Querier, tableID uuid.UUID) (uuid.UUID, error) {
	var baseID uuid.UUID
	err := q.QueryRow(ctx, `SELECT base_id FROM deskdb.tables WHERE id = $1`, tableID).Scan(&baseID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, kernel.NotFound("table")
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("tables: read base of table: %w", err)
	}
	return baseID, nil
}
