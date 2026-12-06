package advisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
)

// Finding kinds and action kinds of the advisor.
const (
	FindingMissing = "index.missing"
	FindingUnused  = "index.unused"

	ActionBuild = "index.build"
	ActionDrop  = "index.drop"
)

// What makes advice worth giving.
const (
	minUses          = 20  // a shape used this often
	minUsesFromView  = 3   // or by a saved view, used this often
	maxSelectivity   = 0.1 // an index is worth it when a filter keeps at most this share
	unusedFindingAge = 14 * 24 * time.Hour
	buildBytesPerSec = 20 << 20 // an estimate for the build time shown to people
)

type source struct{ s *Service }

func (source) Kind() string { return "index" }

func (x source) Findings(ctx context.Context, snap tablehealth.Snapshot) []tablehealth.Finding {
	out, err := x.s.findings(ctx, snap)
	if err != nil {
		x.s.log.Warn("advisor: findings", "table", snap.Table.ID, "err", err)
	}
	return out
}

func (x source) Apply(ctx context.Context, actor auth.Actor, f tablehealth.Finding) error {
	var by *uuid.UUID
	if actor.UserID != uuid.Nil {
		by = &actor.UserID
	}
	switch f.Kind {
	case FindingMissing:
		return x.s.applyMissing(ctx, by, f)
	case FindingUnused:
		return x.s.applyUnused(ctx, by, f)
	}
	return kernel.Invalid("The advisor does not know this kind of advice.")
}

// column is one column of a proposed index.
type column struct {
	field tables.Field
	desc  bool
}

// candidate is an index some queries would use.
type candidate struct {
	cols   []column
	withID bool
	// filterSel is the share of rows the shape's filter keeps, 1 when none.
	filterSel float64
	uses      int64
	totalMS   float64
	maxMS     float64
	shapes    []string
}

func (c candidate) fieldIDs() []uuid.UUID {
	ids := make([]uuid.UUID, len(c.cols))
	for i, col := range c.cols {
		ids[i] = col.field.ID
	}
	return ids
}

func (c candidate) key() string {
	var b strings.Builder
	for _, col := range c.cols {
		b.WriteString(col.field.ID.String())
		if col.desc {
			b.WriteByte('d')
		}
		b.WriteByte(',')
	}
	if c.withID {
		b.WriteString("id")
	}
	return b.String()
}

func (c candidate) spec(t tables.Table, reason string, by *uuid.UUID) IndexSpec {
	dirs := make([]string, len(c.cols))
	for i, col := range c.cols {
		dirs[i] = "asc"
		if col.desc {
			dirs[i] = "desc"
		}
	}
	return IndexSpec{Table: t, Kind: KindBTree, FieldIDs: c.fieldIDs(), Directions: dirs, WithID: c.withID, Reason: reason, By: by}
}

// directFilter lists the field types whose "is" and range conditions compare
// the column itself, so that a plain B-tree index serves them.
var directFilter = map[fieldtypes.ID]bool{
	fieldtypes.Text: true, fieldtypes.Email: true, fieldtypes.URL: true, fieldtypes.Phone: true,
	fieldtypes.SingleSelect: true, fieldtypes.Number: true, fieldtypes.Date: true, fieldtypes.DateTime: true,
	fieldtypes.Rating: true, fieldtypes.AutoNumber: true, fieldtypes.CreatedTime: true, fieldtypes.LastModifiedTime: true,
}

// directSort lists the field types that are sorted by their column as it is:
// text is sorted with the workspace's collation and single selects by the
// position of the option, which no index over the column serves.
var directSort = map[fieldtypes.ID]bool{
	fieldtypes.Number: true, fieldtypes.Date: true, fieldtypes.DateTime: true, fieldtypes.Rating: true,
	fieldtypes.AutoNumber: true, fieldtypes.Checkbox: true, fieldtypes.CreatedTime: true, fieldtypes.LastModifiedTime: true,
}

type stats map[uuid.UUID]tablehealth.ColumnStats

// distinct is the estimated number of distinct values.
func (st stats) distinct(id uuid.UUID, rows float64) float64 {
	c, ok := st[id]
	if !ok || c.Distinct == 0 {
		return 0
	}
	if c.Distinct > 0 {
		return c.Distinct
	}
	return -c.Distinct * rows
}

// selectivity is the share of rows a condition keeps; 1 when nothing is known.
func (st stats) selectivity(id uuid.UUID, op string, rows float64) float64 {
	d := st.distinct(id, rows)
	if d <= 0 {
		return 1
	}
	null := st[id].NullFrac
	if op == OpEq {
		return math.Min(1, (1-null)/math.Max(d, 1))
	}
	// A range: unknown without the histogram, which holds values. A column
	// with many distinct values is assumed to be cut to a tenth, others to a
	// third.
	if d >= 100 {
		return 0.1
	}
	return 0.33
}

// views returns the names of the saved shared views of a table by the shape
// they sort and filter by.
func (s *Service) viewNames(ctx context.Context, tableID uuid.UUID) (map[string][]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT name, config FROM deskdb.views WHERE table_id = $1 AND deleted_at IS NULL AND kind = 'grid' AND owner_user_id IS NULL ORDER BY name`, tableID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var (
			name string
			raw  []byte
		)
		if err := rows.Scan(&name, &raw); err != nil {
			return nil, err
		}
		var cfg struct {
			Filter *api.Filter `json:"filter"`
			Sorts  []struct {
				FieldID   string `json:"fieldId"`
				Direction string `json:"direction"`
			} `json:"sorts"`
		}
		if json.Unmarshal(raw, &cfg) != nil {
			continue
		}
		var sorts []api.Sort
		for _, so := range cfg.Sorts {
			if id, err := uuid.Parse(so.FieldID); err == nil {
				sorts = append(sorts, api.Sort{FieldID: id, Direction: so.Direction})
			}
		}
		if _, key, ok := ShapeOf(sorts, cfg.Filter); ok {
			out[key] = append(out[key], name)
		}
	}
	return out, rows.Err()
}

// candidates turns the stored shapes of a table into the indexes that would
// serve them, most used first.
func (s *Service) candidates(ctx context.Context, snap tablehealth.Snapshot) ([]candidate, error) {
	t := snap.Table
	shapes, err := s.storedShapes(ctx, t.ID)
	if err != nil || len(shapes) == 0 {
		return nil, err
	}
	views, err := s.viewNames(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	st := stats{}
	for _, c := range snap.Columns {
		st[c.FieldID] = c
	}
	rows := float64(max(snap.Rows, 1))
	byKey := map[string]*candidate{}
	var order []string
	for _, sh := range shapes {
		// The stored key is a hash; the view lookup needs the canonical key,
		// so recompute it from the shape.
		names := views[canonicalKey(sh.Shape)]
		if sh.Uses < minUses && (len(names) == 0 || sh.Uses < minUsesFromView) {
			continue
		}
		c, ok := candidateFor(t, st, rows, sh.Shape)
		if !ok {
			continue
		}
		k := c.key()
		have := byKey[k]
		if have == nil {
			have = &c
			byKey[k] = have
			order = append(order, k)
			have.uses, have.totalMS, have.maxMS, have.shapes, have.filterSel = 0, 0, 0, nil, c.filterSel
		}
		have.uses += sh.Uses
		have.totalMS += sh.TotalMS
		have.maxMS = math.Max(have.maxMS, sh.MaxMS)
		for _, n := range names {
			if !slices.Contains(have.shapes, n) {
				have.shapes = append(have.shapes, n)
			}
		}
	}
	out := make([]candidate, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].uses > out[j].uses })
	return out, nil
}

func canonicalKey(sh Shape) string {
	sorts := make([]api.Sort, len(sh.Sorts))
	for i, so := range sh.Sorts {
		sorts[i] = api.Sort{FieldID: so.FieldID, Direction: so.Dir}
	}
	var args []api.Filter
	for _, f := range sh.Filters {
		id := f.FieldID
		op := "eq"
		if f.Op == OpRange {
			op = "gte"
		}
		args = append(args, api.Filter{Operator: op, FieldID: &id})
	}
	var filter *api.Filter
	if len(args) > 0 {
		filter = &api.Filter{Operator: "and", Args: args}
	}
	_, key, _ := ShapeOf(sorts, filter)
	return key
}

// candidateFor decides which index serves one shape, if any is worth it.
func candidateFor(t tables.Table, st stats, rows float64, sh Shape) (candidate, bool) {
	type term struct {
		f   tables.Field
		sel float64
	}
	var eqs, rngs []term
	sel := 1.0
	for _, ft := range sh.Filters {
		f, ok := t.Field(ft.FieldID)
		if !ok || !directFilter[f.Type] {
			continue
		}
		x := term{f, st.selectivity(f.ID, ft.Op, rows)}
		if ft.Op == OpEq {
			eqs = append(eqs, x)
		} else {
			rngs = append(rngs, x)
		}
		sel *= x.sel
	}
	sort.SliceStable(eqs, func(i, j int) bool { return eqs[i].sel < eqs[j].sel })
	sort.SliceStable(rngs, func(i, j int) bool { return rngs[i].sel < rngs[j].sel })

	var sorts []column
	sortOK := len(sh.Sorts) > 0
	for _, so := range sh.Sorts {
		f, ok := t.Field(so.FieldID)
		if !ok || !directSort[f.Type] {
			sortOK = false
			break
		}
		sorts = append(sorts, column{f, so.Dir == "desc"})
	}

	if sortOK {
		// The list's keyset order: the sort fields, then the id. Equality
		// conditions in front of them let the index serve both.
		var cols []column
		inSort := map[uuid.UUID]bool{}
		for _, c := range sorts {
			inSort[c.field.ID] = true
		}
		for _, e := range eqs {
			if len(cols) == 2 || e.sel > 0.5 || inSort[e.f.ID] {
				continue
			}
			cols = append(cols, column{field: e.f})
		}
		cols = append(cols, sorts...)
		if len(cols) > 6 {
			return candidate{}, false
		}
		return candidate{cols: cols, withID: true, filterSel: sel}, true
	}

	// No usable sort: the index has to cut the rows down.
	var cols []column
	comb := 1.0
	for _, e := range eqs {
		if len(cols) == 3 || comb <= 0.02 {
			break
		}
		cols = append(cols, column{field: e.f})
		comb *= e.sel
	}
	if comb > maxSelectivity && len(rngs) > 0 && len(cols) < 3 {
		cols = append(cols, column{field: rngs[0].f})
		comb *= rngs[0].sel
	}
	if len(cols) == 0 || comb > maxSelectivity {
		return candidate{}, false
	}
	if len(cols) == 1 && cols[0].field.Unique {
		return candidate{}, false // a unique field has its index already
	}
	return candidate{cols: cols, filterSel: comb}, true
}

func (s *Service) findings(ctx context.Context, snap tablehealth.Snapshot) ([]tablehealth.Finding, error) {
	t := snap.Table
	var out []tablehealth.Finding
	managed, err := s.List(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	for _, x := range managed {
		if x.State != StateReady || x.Kind != KindBTree {
			continue
		}
		last := x.CreatedAt
		if x.LastUsedAt != nil {
			last = *x.LastUsedAt
		}
		if now.Sub(last) < unusedFindingAge {
			continue
		}
		ev := map[string]any{
			"indexId": x.ID.String(), "unusedDays": int(now.Sub(last).Hours() / 24), "bytes": x.Bytes, "madeBy": byWho(x.CreatedBy),
		}
		if x.CreatedBy == nil {
			ev["dropsOn"] = last.Add(UnusedAfter).UTC().Format("2006-01-02")
		}
		out = append(out, tablehealth.Finding{
			Kind: FindingUnused, Severity: tablehealth.Info, BaseID: t.BaseID, TableID: t.ID,
			FieldIDs: x.FieldIDs, Evidence: ev, Action: &tablehealth.Action{Kind: ActionDrop},
		})
	}
	if snap.Class < tablehealth.Medium {
		return out, nil
	}
	cands, err := s.candidates(ctx, snap)
	if err != nil || len(cands) == 0 {
		return out, err
	}
	limit := s.maxIndexes(ctx)
	count, used := 0, int64(0)
	have := map[string]Index{}
	for _, x := range managed {
		have[x.Name] = x
		if x.Kind == KindBTree && (x.State == StateReady || x.State == StateBuilding) {
			count++
			used += max(x.Bytes, x.EstimatedBytes)
		}
	}
	for _, c := range cands {
		spec := c.spec(t, "", nil)
		p, err := s.plan(spec)
		if err != nil {
			continue
		}
		ex, exists := have[p.name]
		if exists && (ex.State == StateReady || ex.State == StateBuilding || ex.State == StateDropping) {
			continue
		}
		if count >= limit {
			break
		}
		est := s.estimateBytes(ctx, t, p.columns, c.withID)
		auto := true
		ev := map[string]any{
			"uses": c.uses, "avgMs": round1(c.totalMS / math.Max(float64(c.uses), 1)), "maxMs": round1(c.maxMS),
			"views": c.shapes, "estimatedIndexBytes": est,
			"estimatedBuildSeconds": int(est/buildBytesPerSec) + 1, "filterSelectivity": round3(c.filterSel),
			"columns": columnsEvidence(c), "withId": c.withID,
		}
		if len(c.shapes) == 0 {
			ev["views"] = []string{}
		}
		if snap.Bytes > 0 && used+est > snap.Bytes {
			auto = false
			ev["blocked"] = "The indexes would take more disk than the table; it needs a click."
		}
		if exists && ex.State == StateFailed {
			auto = false
			ev["lastError"] = ex.Error
		}
		out = append(out, tablehealth.Finding{
			Kind: FindingMissing, Severity: tablehealth.Advice, BaseID: t.BaseID, TableID: t.ID,
			FieldIDs: c.fieldIDs(), Evidence: ev, Action: &tablehealth.Action{Kind: ActionBuild, Auto: auto},
		})
	}
	return out, nil
}

func columnsEvidence(c candidate) []map[string]any {
	out := make([]map[string]any, len(c.cols))
	for i, col := range c.cols {
		dir := "asc"
		if col.desc {
			dir = "desc"
		}
		out[i] = map[string]any{"fieldId": col.field.ID.String(), "direction": dir}
	}
	return out
}

func round1(f float64) float64 { return math.Round(f*10) / 10 }
func round3(f float64) float64 { return math.Round(f*1000) / 1000 }

// reasonFor says why DeskDB builds an index, for the health view and the audit
// log.
func reasonFor(c candidate, t tables.Table) string {
	var b strings.Builder
	b.WriteString("Used by ")
	if len(c.shapes) > 0 {
		b.WriteString("the ")
		if len(c.shapes) == 1 {
			b.WriteString("view '" + c.shapes[0] + "'")
		} else {
			fmt.Fprintf(&b, "views '%s'", strings.Join(c.shapes, "', '"))
		}
		b.WriteString(" and ")
	}
	fmt.Fprintf(&b, "%d list queries", c.uses)
	var names []string
	for _, col := range c.cols {
		names = append(names, col.field.Name)
	}
	b.WriteString(" on " + strings.Join(names, ", "))
	return b.String()
}

// pick finds the candidate of a table whose fields are exactly ids, in order.
func (s *Service) pick(ctx context.Context, t tables.Table, ids []uuid.UUID) (candidate, bool) {
	snap, err := s.snapshot(ctx, t)
	if err != nil {
		return candidate{}, false
	}
	snap.Table = t
	cands, err := s.candidates(ctx, snap)
	if err != nil {
		return candidate{}, false
	}
	for _, c := range cands {
		if slices.Equal(c.fieldIDs(), ids) {
			return c, true
		}
	}
	return candidate{}, false
}

func (s *Service) applyMissing(ctx context.Context, by *uuid.UUID, f tablehealth.Finding) error {
	t, err := s.tables.Load(ctx, f.TableID)
	if err != nil {
		return err
	}
	c, ok := s.pick(ctx, t, f.FieldIDs)
	if !ok {
		// The shapes changed since the advice was made: build what it said.
		c = fromEvidence(t, f)
	}
	if len(c.cols) == 0 {
		return kernel.Conflict("This advice no longer applies.")
	}
	_, err = s.Ensure(ctx, c.spec(t, reasonFor(c, t), by))
	return err
}

// fromEvidence rebuilds a candidate from a finding's evidence, or from its
// fields in ascending order when the evidence is gone.
func fromEvidence(t tables.Table, f tablehealth.Finding) candidate {
	var c candidate
	dirs := map[uuid.UUID]bool{}
	if raw, ok := f.Evidence["columns"]; ok {
		data, _ := json.Marshal(raw)
		var list []struct {
			FieldID   string `json:"fieldId"`
			Direction string `json:"direction"`
		}
		if json.Unmarshal(data, &list) == nil {
			for _, e := range list {
				if id, err := uuid.Parse(e.FieldID); err == nil {
					dirs[id] = e.Direction == "desc"
				}
			}
		}
		_, c.withID = f.Evidence["withId"]
	}
	for _, id := range f.FieldIDs {
		fld, ok := t.Field(id)
		if !ok {
			return candidate{}
		}
		c.cols = append(c.cols, column{field: fld, desc: dirs[id]})
	}
	return c
}

func (s *Service) applyUnused(ctx context.Context, by *uuid.UUID, f tablehealth.Finding) error {
	var id uuid.UUID
	if raw, ok := f.Evidence["indexId"].(string); ok {
		id, _ = uuid.Parse(raw)
	}
	if id == uuid.Nil {
		list, err := s.List(ctx, f.TableID)
		if err != nil {
			return err
		}
		for _, x := range list {
			if x.State == StateReady && slices.Equal(x.FieldIDs, f.FieldIDs) {
				id = x.ID
			}
		}
	}
	x, err := s.Get(ctx, id)
	if err != nil {
		if errors.Is(err, errNotFound) {
			return nil // already gone
		}
		return err
	}
	if x.TableID != f.TableID {
		return kernel.NotFound("index")
	}
	return s.DropBy(ctx, id, by, "dropped by a person")
}
