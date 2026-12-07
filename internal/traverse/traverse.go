package traverse

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/bases"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
)

// StatementTimeout is how long the queries of one walk may run in all.
const StatementTimeout = 2 * time.Second

// maxStart is how many start records one question may name.
const maxStart = 100

// defaultLimit is the number of records returned when none is asked for.
const defaultLimit = 200

// defaultNeighbourDepth is how deep a neighbours walk goes when not told.
const defaultNeighbourDepth = 2

// maxLabelRunes cuts a label.
const maxLabelRunes = 120

// Service walks the links of a base.
type Service struct {
	pool     *pgxpool.Pool
	bases    *bases.Service
	tables   *tables.Service
	records  *records.Service
	settings IntSettings
}

// New creates the service. settings may be nil (the defaults then apply).
func New(pool *pgxpool.Pool, basesSvc *bases.Service, tablesSvc *tables.Service, recordsSvc *records.Service, settings IntSettings) *Service {
	return &Service{pool: pool, bases: basesSvc, tables: tablesSvc, records: recordsSvc, settings: settings}
}

// walkField is a link field a walk may follow.
type walkField struct {
	id        uuid.UUID
	table     uuid.UUID // the table that holds the field
	target    uuid.UUID // the table it links to
	hierarchy bool
}

// plan is one question resolved against what the caller may see.
type plan struct {
	req      Request
	tables   map[uuid.UUID]tables.Table // visible tables, as the caller sees them
	fields   map[uuid.UUID]*walkField   // fields the walk may follow
	order    []uuid.UUID                // the same, in a fixed order
	skipped  []uuid.UUID                // link fields not walked: hidden, or into a hidden table
	maxDepth int
	limit    int
	maxNodes int
}

// Run answers a request about the base. See Request and Result.
func (s *Service) Run(ctx context.Context, actor auth.Actor, baseID uuid.UUID, req Request, opts Options) (Result, error) {
	maxNodes := s.setting(ctx, KeyMaxNodes, fieldtypes.DefaultMaxNodes)
	if err := validate(&req, maxNodes, opts); err != nil {
		return Result{}, err
	}
	base, err := s.bases.Get(ctx, actor, baseID)
	if err != nil {
		return Result{}, err
	}
	var result Result
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		timedOut, err := db.WithinTimeout(ctx, tx, StatementTimeout, func(tx pgx.Tx) error {
			return s.walk(ctx, tx, actor, base, baseID, req, maxNodes, &result)
		})
		if timedOut {
			return kernel.Invalid(fmt.Sprintf(
				"The walk took longer than %d seconds and was stopped. Lower maxDepth, name fewer link fields or start nearer to what you look for.",
				int(StatementTimeout/time.Second)))
		}
		return err
	})
	if err != nil {
		return Result{}, err
	}
	if result.Truncated {
		result.Hint = truncatedHint
	}
	return result, nil
}

// validate checks the shape of a request and fills the defaults that need no
// data.
func validate(req *Request, maxNodes int, opts Options) error {
	switch req.Mode {
	case ModeNeighbours, ModeSubtree, ModeAncestors, ModePath:
	default:
		return kernel.Invalid("The mode is one of neighbours, subtree, ancestors and path.")
	}
	switch req.Direction {
	case "", DirectionOut, DirectionIn, DirectionBoth:
	default:
		return kernel.Invalid("The direction is one of out, in and both.")
	}
	if req.TableID == uuid.Nil {
		return kernel.Invalid("Name the table of the start records (tableId).")
	}
	if len(req.Start) == 0 || len(req.Start) > maxStart {
		return kernel.Invalid(fmt.Sprintf("Name between 1 and %d start records.", maxStart))
	}
	if req.Mode == ModePath {
		if len(req.Start) != 1 {
			return kernel.Invalid("A path starts at one record: name one start record.")
		}
		if req.To == nil || *req.To == uuid.Nil {
			return kernel.Invalid("A path needs the record to find a connection to (to).")
		}
	} else if req.To != nil {
		return kernel.Invalid("Only the mode path takes a record to find a connection to (to).")
	}
	if req.MaxDepth < 0 {
		return kernel.Invalid("maxDepth cannot be negative.")
	}
	limit := maxNodes
	if opts.MaxLimit > 0 && opts.MaxLimit < limit {
		limit = opts.MaxLimit
	}
	switch {
	case req.Limit == 0:
		req.Limit = min(defaultLimit, limit)
	case req.Limit < 0 || req.Limit > limit:
		return kernel.Invalid(fmt.Sprintf("limit is between 1 and %d.", limit))
	}
	return nil
}

// resolve decides which link fields the walk may follow, from what the caller
// may see. A field the caller may not see is not named by anything here.
func (s *Service) resolve(ctx context.Context, req Request, all []tables.Table, access *tables.Access) (*plan, error) {
	p := &plan{req: req, tables: map[uuid.UUID]tables.Table{}, fields: map[uuid.UUID]*walkField{}}
	for _, t := range all {
		if access.TableVisible(t.ID) {
			p.tables[t.ID] = access.Narrow(t)
		}
	}
	if _, ok := p.tables[req.TableID]; !ok {
		return nil, kernel.NotFound("table")
	}
	live := map[uuid.UUID]bool{}
	for _, t := range all {
		live[t.ID] = true
	}
	for _, t := range all {
		visible, seen := p.tables[t.ID]
		inView := map[uuid.UUID]bool{}
		if seen {
			for _, f := range visible.Fields {
				inView[f.ID] = true
			}
		}
		for _, f := range t.Fields {
			if f.Type != fieldtypes.Link {
				continue
			}
			cfg, err := tables.LinkConfig(f)
			if err != nil {
				return nil, err
			}
			_, targetVisible := p.tables[cfg.TargetTableID]
			if !seen || !inView[f.ID] || !targetVisible || !live[cfg.TargetTableID] {
				p.skipped = append(p.skipped, f.ID)
				continue
			}
			p.fields[f.ID] = &walkField{id: f.ID, table: t.ID, target: cfg.TargetTableID, hierarchy: fieldtypes.IsHierarchy(f.Options)}
			p.order = append(p.order, f.ID)
		}
	}
	if len(req.LinkFieldIDs) > 0 {
		// Only the fields named; one that cannot be walked looks like one that
		// does not exist.
		chosen := make(map[uuid.UUID]*walkField, len(req.LinkFieldIDs))
		var order []uuid.UUID
		for _, id := range req.LinkFieldIDs {
			f, ok := p.fields[id]
			if !ok {
				return nil, kernel.Invalid("A named link field does not exist, is not a link field of this base or cannot be walked by you.")
			}
			if _, dup := chosen[id]; !dup {
				chosen[id] = f
				order = append(order, id)
			}
		}
		p.fields, p.order, p.skipped = chosen, order, nil
	}
	if len(req.LinkFieldIDs) == 0 && (req.Mode == ModeSubtree || req.Mode == ModeAncestors) {
		// Below and above mean something only along a direction. When the start
		// table has a hierarchy, that is what "below" is, and the other link
		// fields (a person's department, say) are not mixed in; name them in
		// linkFieldIds to walk them as well.
		var keep []uuid.UUID
		for _, id := range p.order {
			if f := p.fields[id]; f.hierarchy && f.table == req.TableID {
				keep = append(keep, id)
			}
		}
		if len(keep) > 0 {
			chosen := make(map[uuid.UUID]*walkField, len(keep))
			for _, id := range keep {
				chosen[id] = p.fields[id]
			}
			p.fields, p.order = chosen, keep
		}
	}
	if len(p.fields) == 0 {
		return nil, kernel.Invalid("There is no link field to walk: this base has none you may see.")
	}

	depthCap := s.setting(ctx, KeyMaxDepth, fieldtypes.DefaultMaxDepth)
	allHierarchy := true
	for _, f := range p.fields {
		allHierarchy = allHierarchy && f.hierarchy
	}
	if allHierarchy {
		depthCap *= fieldtypes.HierarchyDepthFactor
	}
	switch {
	case req.MaxDepth == 0 && req.Mode == ModeNeighbours:
		p.maxDepth = min(defaultNeighbourDepth, depthCap)
	case req.MaxDepth == 0:
		p.maxDepth = depthCap
	case req.MaxDepth > depthCap:
		return nil, kernel.Invalid(fmt.Sprintf("maxDepth is at most %d for these link fields.", depthCap))
	default:
		p.maxDepth = req.MaxDepth
	}
	p.limit = req.Limit
	return p, nil
}

// direction is the way a field is followed for the mode and the request: out
// follows the link from the record that holds it to the record it names.
func (p *plan) direction(f *walkField) string {
	if d := p.req.Direction; d != "" {
		return d
	}
	switch p.req.Mode {
	case ModeSubtree, ModeAncestors:
		// A hierarchy field holds the parent, so below is "in". Any other link
		// field is read as "contains": below is the way it points.
		down := DirectionOut
		if f.hierarchy {
			down = DirectionIn
		}
		if p.req.Mode == ModeSubtree {
			return down
		}
		if down == DirectionOut {
			return DirectionIn
		}
		return DirectionOut
	}
	return DirectionBoth
}

// label fills the labels of the nodes. A table whose primary value the caller
// may not see labels its records by id.
func (s *Service) label(ctx context.Context, tx pgx.Tx, p *plan, r *Result) error {
	byTable := map[uuid.UUID][]uuid.UUID{}
	for _, n := range r.Nodes {
		byTable[n.TableID] = append(byTable[n.TableID], n.ID)
	}
	labels := map[uuid.UUID]string{}
	for tableID, ids := range byTable {
		t, ok := p.tables[tableID]
		if !ok {
			continue
		}
		got, err := s.records.Labels(ctx, tx, t, ids)
		if err != nil {
			return err
		}
		for id, l := range got {
			labels[id] = l
		}
	}
	for i := range r.Nodes {
		l := cutLabel(labels[r.Nodes[i].ID])
		if l == "" {
			l = r.Nodes[i].ID.String()
		}
		r.Nodes[i].Label = l
	}
	return nil
}

func cutLabel(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= maxLabelRunes {
		return s
	}
	return string([]rune(s)[:maxLabelRunes-1]) + "…"
}

// sortedIDs returns ids in a fixed order.
func sortedIDs(ids []uuid.UUID) []uuid.UUID {
	out := slices.Clone(ids)
	slices.SortFunc(out, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return out
}

// walk answers the request inside the transaction of Run.
func (s *Service) walk(ctx context.Context, tx pgx.Tx, actor auth.Actor, base api.Base, baseID uuid.UUID, req Request, maxNodes int, result *Result) error {
	m, err := authz.New(tx).RequireIn(ctx, actor.UserID, base.WorkspaceID, baseID, authz.ActionRead)
	if err != nil {
		return err
	}
	all, err := s.tables.LockTables(ctx, tx, baseID)
	if err != nil {
		return err
	}
	for i := range all {
		if all[i].Fields, err = s.tables.FieldsOf(ctx, tx, all[i].ID); err != nil {
			return err
		}
	}
	access, err := s.tables.AccessForMember(ctx, tx, baseID, m)
	if err != nil {
		return err
	}
	p, err := s.resolve(ctx, req, all, access)
	if err != nil {
		return err
	}
	p.maxNodes = maxNodes
	w := &walker{svc: s, tx: tx, p: p, tableOf: map[uuid.UUID]uuid.UUID{}}
	if *result, err = w.run(ctx); err != nil {
		return err
	}
	return s.label(ctx, tx, p, result)
}
