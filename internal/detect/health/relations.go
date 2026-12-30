package health

// M8-P17: links.reference_candidate (a column that names records of another
// table) and links.lookup_candidate (a column that copies a field of the
// linked record). Finding them reads whole columns, so it never happens inside
// a request: the daily sample job does it, and a request that finds nothing
// cached starts it in the background and answers with what there is. The
// values that do not match are not part of a finding; the conversion preview
// lists them for a person who may read them.

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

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

// Finding kinds of the relation suggestions.
const (
	FindingReference = "links.reference_candidate"
	FindingLookup    = "links.lookup_candidate"
)

const (
	// relationSample bounds the records of a table that are read for one
	// column.
	relationSample  = 50_000
	relationTTL     = 10 * time.Minute
	relationTimeout = 2 * time.Minute
)

// RelationDeps are what the relation suggestions need.
type RelationDeps struct {
	Pool   *pgxpool.Pool
	Tables *tables.Service
	// MaxRecords is the largest table that is looked at, or looked into.
	MaxRecords int64
	Log        *slog.Logger
}

// RegisterRelations adds the source to table health. It has a kind of its own,
// so that it does not replace the source of the hierarchy suggestion; its
// findings are applied through the field conversion, not through Apply.
func RegisterRelations(d RelationDeps) {
	tablehealth.Register(&relationsSource{d: d, found: map[uuid.UUID]cached{}, running: map[uuid.UUID]bool{}, slot: make(chan struct{}, 1)})
}

type relationsSource struct {
	d       RelationDeps
	mu      sync.Mutex
	found   map[uuid.UUID]cached
	running map[uuid.UUID]bool
	slot    chan struct{}
}

func (*relationsSource) Kind() string { return "relations" }

func (*relationsSource) Apply(context.Context, auth.Actor, tablehealth.Finding) error {
	return kernel.Invalid("This finding has nothing to apply.")
}

func (s *relationsSource) Findings(ctx context.Context, snap tablehealth.Snapshot) []tablehealth.Finding {
	if snap.Rows > s.d.MaxRecords {
		return nil
	}
	t := snap.Table
	if tablehealth.InJob(ctx) {
		s.refresh(ctx, t)
	}
	s.mu.Lock()
	c, ok := s.found[t.ID]
	start := (!ok || time.Since(c.at) > relationTTL) && !s.running[t.ID] && !tablehealth.InJob(ctx)
	if start {
		s.running[t.ID] = true
	}
	s.mu.Unlock()
	if start {
		go func() {
			s.slot <- struct{}{}
			defer func() { <-s.slot }()
			ctx, cancel := context.WithTimeout(context.Background(), relationTimeout)
			defer cancel()
			s.refresh(ctx, t)
			s.mu.Lock()
			delete(s.running, t.ID)
			s.mu.Unlock()
		}()
	}
	all, _ := c.data.([]tablehealth.Finding)
	// A field converted since is no longer a candidate.
	return slices.DeleteFunc(slices.Clone(all), func(f tablehealth.Finding) bool {
		field, ok := t.Field(f.FieldIDs[0])
		return !ok || !tables.RelationSource(field.Type)
	})
}

func (s *relationsSource) refresh(ctx context.Context, t tables.Table) {
	found, err := s.find(ctx, t)
	if err != nil {
		if s.d.Log != nil && ctx.Err() == nil {
			s.d.Log.Warn("relation suggestions", "table", t.ID, "err", err)
		}
		// Keep what is there and try again later.
		s.mu.Lock()
		c := s.found[t.ID]
		s.found[t.ID] = cached{at: time.Now(), data: c.data}
		s.mu.Unlock()
		return
	}
	s.mu.Lock()
	if len(s.found) > 5000 {
		clear(s.found)
	}
	s.found[t.ID] = cached{at: time.Now(), data: found}
	s.mu.Unlock()
}

// others loads the tables of the base of t, without t.
func (s *relationsSource) others(ctx context.Context, t tables.Table) ([]tables.Table, error) {
	rows, err := s.d.Pool.Query(ctx,
		`SELECT id FROM deskdb.tables WHERE base_id = $1 AND id <> $2 AND deleted_at IS NULL ORDER BY ordinal, id`, t.BaseID, t.ID)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	out := make([]tables.Table, 0, len(ids))
	for _, id := range ids {
		other, err := s.d.Tables.Load(ctx, id)
		if kernel.AsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, other)
	}
	return out, nil
}

func relationSources(t tables.Table) []tables.Field {
	var out []tables.Field
	for _, f := range t.Fields {
		if !f.IsPrimary && !f.Required && !f.Unique && f.PhysicalName != "" && f.Conversion == nil &&
			tables.RelationSource(f.Type) && !t.IsTimeField(f.ID) &&
			(!t.IsTimeSeries() || !slices.Contains(t.Storage.SeriesFieldIDs, f.ID)) {
			out = append(out, f)
		}
	}
	return out
}

type referenceChoice struct {
	ref     detect.Reference
	table   tables.Table
	key     tables.Field
	named   bool
	primary bool
}

// better says whether a is the more likely target than b.
func (a referenceChoice) better(b referenceChoice) bool {
	switch {
	case a.ref.Share() != b.ref.Share():
		return a.ref.Share() > b.ref.Share()
	case a.named != b.named:
		return a.named
	}
	return a.primary && !b.primary
}

func (s *relationsSource) find(ctx context.Context, t tables.Table) ([]tablehealth.Finding, error) {
	others, err := s.others(ctx, t)
	if err != nil {
		return nil, err
	}
	out := []tablehealth.Finding{}
	sources := relationSources(t)
	sample := min(relationSample, s.d.MaxRecords)

	columns := map[uuid.UUID]*detect.RelationColumn{}
	for _, f := range sources {
		c := detect.NewRelationColumn(f.Type == fieldtypes.Number)
		if err := tables.RelationValues(ctx, s.d.Pool, t, f, sample, func(_ uuid.UUID, v string) { c.Add(v) }); err != nil {
			return nil, err
		}
		if c.Candidate() {
			columns[f.ID] = c
		}
	}
	best := map[uuid.UUID]referenceChoice{}
	for _, other := range others {
		if len(columns) == 0 || other.IsTimeSeries() {
			continue
		}
		var large bool
		if err := s.d.Pool.QueryRow(ctx, `SELECT count(*) > $1 FROM (SELECT 1 FROM `+
			sqlbuilder.Ident(other.SchemaName, other.PhysicalName)+` LIMIT $2) x`, s.d.MaxRecords, s.d.MaxRecords+1).Scan(&large); err != nil {
			return nil, fmt.Errorf("count records: %w", err)
		}
		if large {
			continue
		}
		for _, key := range other.Fields {
			if !tables.RelationKeyField(key) || key.PhysicalName == "" {
				continue
			}
			matches := map[uuid.UUID]*detect.RelationMatch{}
			for _, f := range sources {
				c := columns[f.ID]
				if c == nil || (f.Type == fieldtypes.Number) != (key.Type == fieldtypes.Number) {
					continue
				}
				if f.Type == fieldtypes.Number && !detect.RelationNamed(f.Name, other.Name, key.Name) {
					continue
				}
				matches[f.ID] = c.Match()
			}
			if len(matches) == 0 {
				continue
			}
			err := tables.RelationValues(ctx, s.d.Pool, other, key, s.d.MaxRecords, func(_ uuid.UUID, v string) {
				for _, m := range matches {
					m.Add(v)
				}
			})
			if err != nil {
				return nil, err
			}
			for id, m := range matches {
				ref, ok := m.Result()
				if !ok {
					continue
				}
				f, _ := t.Field(id)
				choice := referenceChoice{ref: ref, table: other, key: key, primary: key.IsPrimary,
					named: detect.RelationNamed(f.Name, other.Name, key.Name)}
				if old, seen := best[id]; !seen || choice.better(old) {
					best[id] = choice
				}
			}
		}
	}
	for _, f := range sources {
		c, ok := best[f.ID]
		if !ok {
			continue
		}
		out = append(out, tablehealth.Finding{
			Kind: FindingReference, Severity: tablehealth.Advice, FieldIDs: []uuid.UUID{f.ID, c.key.ID},
			Evidence: map[string]any{
				"targetTableId": c.table.ID, "targetTableName": c.table.Name, "keyFieldId": c.key.ID, "keyFieldName": c.key.Name,
				"distinct": c.ref.Distinct, "matched": c.ref.Matched, "unmatched": c.ref.Distinct - c.ref.Matched,
				"percent": int(math.Floor(c.ref.Share() * 100)), "list": c.ref.List,
			},
		})
	}
	copies, err := s.copies(ctx, t, others, sources, sample)
	if err != nil {
		return nil, err
	}
	return append(out, copies...), nil
}

// copies compares each column with the fields of the record its record links
// to, for records that link to exactly one.
func (s *relationsSource) copies(ctx context.Context, t tables.Table, others []tables.Table, sources []tables.Field, sample int64) ([]tablehealth.Finding, error) {
	var out []tablehealth.Finding
	done := map[uuid.UUID]bool{}
	for _, link := range t.Fields {
		if link.Type != fieldtypes.Link {
			continue
		}
		cfg, err := tables.LinkConfig(link)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(others, func(o tables.Table) bool { return o.ID == cfg.TargetTableID })
		if i < 0 {
			continue
		}
		target := others[i]
		type pair struct {
			own, linked tables.Field
			count       detect.CopyCount
		}
		var pairs []*pair
		var columns []string
		for _, own := range sources {
			for _, linked := range target.Fields {
				if done[own.ID] || linked.Type != own.Type || linked.PhysicalName == "" {
					continue
				}
				pairs = append(pairs, &pair{own: own, linked: linked})
				columns = append(columns,
					"s."+sqlbuilder.New().Ident(own.PhysicalName).Text()+"::text",
					"g."+sqlbuilder.New().Ident(linked.PhysicalName).Text()+"::text")
			}
		}
		if len(pairs) == 0 {
			continue
		}
		rows, err := s.d.Pool.Query(ctx, "SELECT "+strings.Join(columns, ", ")+
			" FROM (SELECT source_record_id, (array_agg(target_record_id))[1] AS target_record_id FROM deskdb.links WHERE field_id = $1"+
			" GROUP BY source_record_id HAVING count(*) = 1 LIMIT $2) l JOIN "+
			sqlbuilder.Ident(t.SchemaName, t.PhysicalName)+" s ON s.id = l.source_record_id JOIN "+
			sqlbuilder.Ident(target.SchemaName, target.PhysicalName)+" g ON g.id = l.target_record_id", link.ID, sample)
		if err != nil {
			return nil, fmt.Errorf("compare linked records: %w", err)
		}
		values := make([]*string, len(columns))
		dest := make([]any, len(columns))
		for i := range values {
			dest[i] = &values[i]
		}
		_, err = pgx.ForEachRow(rows, dest, func() error {
			for i, p := range pairs {
				var own, linked string
				if values[2*i] != nil {
					own = *values[2*i]
				}
				if values[2*i+1] != nil {
					linked = *values[2*i+1]
				}
				p.count.Add(own, linked)
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("compare linked records: %w", err)
		}
		for _, own := range sources {
			var found *pair
			var share detect.Copy
			for _, p := range pairs {
				if c, ok := p.count.Result(); p.own.ID == own.ID && ok && (found == nil || c.Share() > share.Share()) {
					found, share = p, c
				}
			}
			if found == nil {
				continue
			}
			done[own.ID] = true
			out = append(out, tablehealth.Finding{
				Kind: FindingLookup, Severity: tablehealth.Advice, FieldIDs: []uuid.UUID{own.ID, link.ID, found.linked.ID},
				Evidence: map[string]any{
					"linkFieldId": link.ID, "linkFieldName": link.Name, "targetFieldId": found.linked.ID, "targetFieldName": found.linked.Name,
					"records": share.Records, "equal": share.Equal, "percent": int(math.Floor(share.Share() * 100)),
				},
			})
		}
	}
	return out, nil
}
