// Package health holds the table health sources of shape detection (M7-D17):
// a self-link that could be a hierarchy, a long text that could be searched by
// meaning, and a field that looks like personal data. Findings hold numbers
// and names, never a value. Where a source looks at values (the personal data
// sample, the length sample), it reads at most 200 of them on the server,
// keeps counts and drops them.
package health

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/detect"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
)

// Finding kinds.
const (
	FindingHierarchy = "links.hierarchy_candidate"
	FindingEmbedding = "embedding.candidate"
	FindingPersonal  = "personal.candidate"

	// ActionSetHierarchy marks the self-link as a hierarchy.
	ActionSetHierarchy = "set_hierarchy"
)

const (
	sampleSize       = 200
	sampleTimeout    = 3 * time.Second
	cacheTTL         = 10 * time.Minute
	maxLinksChecked  = 50_000
	minLinks         = 3
	embeddingMinRows = 200
	embeddingMinChar = 100
	embeddingMinSamp = 50
	maxSampledFields = 6
)

// Deps are what the sources need.
type Deps struct {
	Pool   *pgxpool.Pool
	Tables *tables.Service
	// VectorReady and ProviderReady say whether search by meaning could be
	// switched on: pgvector is usable and an AI provider is set.
	VectorReady   func() bool
	ProviderReady func(context.Context) bool
}

// Register adds the three sources to table health.
func Register(d Deps) {
	c := &cache{m: map[uuid.UUID]cached{}}
	tablehealth.Register(&linksSource{d: d, c: c})
	tablehealth.Register(&personalSource{d: d, c: c})
	tablehealth.Register(&embeddingSource{d: d, c: c})
}

type cached struct {
	at   time.Time
	data any
}

// cache keeps what a sample found for a while, so that a health page that is
// opened often does not read the table each time.
type cache struct {
	mu sync.Mutex
	m  map[uuid.UUID]cached
}

func (c *cache) get(id uuid.UUID) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[id]
	if !ok || time.Since(e.at) > cacheTTL {
		return nil, false
	}
	return e.data, true
}

func (c *cache) put(id uuid.UUID, v any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) > 5000 {
		clear(c.m)
	}
	c.m[id] = cached{at: time.Now(), data: v}
}

// ---- links.hierarchy_candidate ------------------------------------------

type linksSource struct {
	d Deps
	c *cache
}

func (*linksSource) Kind() string { return "links" }

type hierarchyFacts struct {
	ok          bool
	links, from int64
}

func (s *linksSource) Findings(ctx context.Context, snap tablehealth.Snapshot) []tablehealth.Finding {
	var out []tablehealth.Finding
	for _, f := range snap.Table.Fields {
		if f.Type != fieldtypes.Link || fieldtypes.IsHierarchy(f.Options) {
			continue
		}
		var opts api.LinkFieldOptions
		if json.Unmarshal(f.Options, &opts) != nil || opts.TargetTableID != snap.Table.ID {
			continue
		}
		if ctx.Err() != nil {
			break // out of time: the next request continues from the cache
		}
		facts := s.facts(ctx, f.ID)
		if !facts.ok {
			continue
		}
		out = append(out, tablehealth.Finding{
			Kind: FindingHierarchy, Severity: tablehealth.Advice, FieldIDs: []uuid.UUID{f.ID},
			Evidence: map[string]any{"links": facts.links, "records": facts.from},
			Action:   &tablehealth.Action{Kind: ActionSetHierarchy},
		})
	}
	return out
}

// facts says whether the links of a field are a forest: at least three,
// at most one per record, no loop.
func (s *linksSource) facts(ctx context.Context, fieldID uuid.UUID) hierarchyFacts {
	if v, ok := s.c.get(fieldID); ok {
		return v.(hierarchyFacts)
	}
	ctx, cancel := context.WithTimeout(ctx, sampleTimeout)
	defer cancel()
	var f hierarchyFacts
	var links, sources, most int64
	err := s.d.Pool.QueryRow(ctx, `
		SELECT count(*), count(DISTINCT source_record_id), coalesce(max(c), 0) FROM (
			SELECT source_record_id, count(*) OVER (PARTITION BY source_record_id) AS c
			FROM (SELECT source_record_id FROM deskdb.links WHERE field_id = $1 LIMIT $2) l) x`,
		fieldID, maxLinksChecked+1).Scan(&links, &sources, &most)
	if err == nil && links >= minLinks && links <= maxLinksChecked && most <= 1 {
		var trail []uuid.UUID
		err = s.d.Pool.QueryRow(ctx, `
			WITH RECURSIVE up(start, id, trail) AS (
				SELECT source_record_id, target_record_id, ARRAY[source_record_id, target_record_id]
				FROM deskdb.links WHERE field_id = $1
				UNION ALL
				SELECT up.start, l.target_record_id, up.trail || l.target_record_id
				FROM up JOIN deskdb.links l ON l.field_id = $1 AND l.source_record_id = up.id
				WHERE up.id <> up.start AND NOT l.target_record_id = ANY(up.trail[2:]) AND cardinality(up.trail) < 10000
			)
			SELECT trail FROM up WHERE id = start LIMIT 1`, fieldID).Scan(&trail)
		if err == pgx.ErrNoRows {
			f = hierarchyFacts{ok: true, links: links, from: sources}
		}
	}
	if ctx.Err() == nil {
		s.c.put(fieldID, f)
	}
	return f
}

// Apply turns the hierarchy option on; the table service checks the data
// again and refuses when it changed to something that is not a forest.
func (s *linksSource) Apply(ctx context.Context, actor auth.Actor, f tablehealth.Finding) error {
	if f.Kind != FindingHierarchy || len(f.FieldIDs) != 1 || f.Action == nil || f.Action.Kind != ActionSetHierarchy {
		return kernel.Invalid("This finding has nothing to apply.")
	}
	field, err := s.d.Tables.GetField(ctx, actor, f.FieldIDs[0])
	if err != nil {
		return err
	}
	if field.Link == nil {
		return kernel.Invalid("This field is not a link.")
	}
	opts := *field.Link
	opts.Hierarchy = true
	raw, err := json.Marshal(opts)
	if err != nil {
		return err
	}
	if _, err := s.d.Tables.UpdateField(ctx, actor, field.ID, tables.FieldChanges{Options: raw}); err != nil {
		return err
	}
	s.c.mu.Lock()
	delete(s.c.m, field.ID)
	s.c.mu.Unlock()
	return nil
}

// ---- sampling -------------------------------------------------------------

// sample reads up to sampleSize filled values of a field. The values stay in
// this function's caller and are never returned further than a detector.
func sample(ctx context.Context, pool *pgxpool.Pool, t tables.Table, f tables.Field) []string {
	if f.PhysicalName == "" || t.PhysicalName == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, sampleTimeout)
	defer cancel()
	col := sqlbuilder.New().Ident(f.PhysicalName).Text()
	sql := `SELECT ` + col + `::text FROM ` + pgx.Identifier{t.SchemaName, t.PhysicalName}.Sanitize() +
		` WHERE ` + col + ` IS NOT NULL AND ` + col + `::text <> '' LIMIT ` + "200"
	rows, err := pool.Query(ctx, sql)
	if err != nil {
		return nil
	}
	vals, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil
	}
	return vals
}

func isPersonal(t tables.Table, f tables.Field) bool { return f.PersonalData || t.PersonalData }

func textual(f tables.Field) bool {
	return f.Type == fieldtypes.Text || f.Type == fieldtypes.LongText || f.Type == fieldtypes.Email || f.Type == fieldtypes.Phone
}

// ---- personal.candidate ---------------------------------------------------

type personalSource struct {
	d Deps
	c *cache
}

func (*personalSource) Kind() string { return "personal" }

// Apply has nothing to do: marking a field has consequences for who sees it,
// so it is done in the field's own settings, where the impact is shown.
func (*personalSource) Apply(context.Context, auth.Actor, tablehealth.Finding) error {
	return kernel.Invalid("This finding has nothing to apply.")
}

type personalFacts struct {
	kind, by string
	sampled  int
}

func (s *personalSource) Findings(ctx context.Context, snap tablehealth.Snapshot) []tablehealth.Finding {
	t := snap.Table
	if t.PersonalData {
		return nil
	}
	hits := map[uuid.UUID]personalFacts{}
	var undecided []tables.Field
	var hitsByName int
	for _, f := range t.Fields {
		if isPersonal(t, f) || f.NotPersonal {
			continue
		}
		switch {
		case f.Type == fieldtypes.Email:
			hits[f.ID] = personalFacts{kind: detect.PersonalEmail, by: "type"}
		case f.Type == fieldtypes.Phone:
			hits[f.ID] = personalFacts{kind: detect.PersonalPhone, by: "type"}
		case detect.PersonalByName(f.Name) != "" && !detect.IsNameAlone(detect.PersonalByName(f.Name)):
			hits[f.ID] = personalFacts{kind: detect.PersonalByName(f.Name), by: detect.ByName}
			hitsByName++
		case textual(f):
			undecided = append(undecided, f)
		}
	}
	// Values decide for columns whose name says nothing; a few per table.
	for i, f := range undecided {
		if i >= maxSampledFields {
			break
		}
		if v, ok := s.c.get(f.ID); ok {
			if pf := v.(personalFacts); pf.kind != "" {
				hits[f.ID] = pf
			}
			continue
		}
		if ctx.Err() != nil {
			break // out of time: nothing is cached from a cut-off query
		}
		vals := sample(ctx, s.d.Pool, t, f)
		pf := personalFacts{sampled: len(vals)}
		if kind := detect.PersonalByContent(vals); kind != "" {
			pf.kind, pf.by = kind, detect.ByContent
			hits[f.ID] = pf
		}
		if ctx.Err() == nil {
			s.c.put(f.ID, pf)
		}
	}
	// A column called only "Name" counts next to other personal ones.
	if len(hits) > 0 {
		for _, f := range t.Fields {
			if _, done := hits[f.ID]; !done && !isPersonal(t, f) && !f.NotPersonal && detect.IsNameAlone(detect.PersonalByName(f.Name)) {
				hits[f.ID] = personalFacts{kind: detect.PersonalName, by: detect.ByName}
			}
		}
	}
	var out []tablehealth.Finding
	for _, f := range t.Fields {
		h, ok := hits[f.ID]
		if !ok {
			continue
		}
		ev := map[string]any{"kind": h.kind, "by": h.by}
		if h.sampled > 0 {
			ev["sampled"] = h.sampled
		}
		out = append(out, tablehealth.Finding{
			Kind: FindingPersonal, Severity: tablehealth.Advice, FieldIDs: []uuid.UUID{f.ID}, Evidence: ev,
		})
	}
	return out
}

// ---- embedding.candidate --------------------------------------------------

// embeddingSource advises on long texts that could be searched by meaning. It
// has its own kind so that it does not replace the source of embedding fields;
// its finding is advice only (the action costs money and sends text out).
type embeddingSource struct {
	d Deps
	c *cache
}

func (*embeddingSource) Kind() string { return "embedding_advice" }

func (*embeddingSource) Apply(context.Context, auth.Actor, tablehealth.Finding) error {
	return kernel.Invalid("This finding has nothing to apply.")
}

type lengthFacts struct {
	n   int
	avg float64
}

func (s *embeddingSource) Findings(ctx context.Context, snap tablehealth.Snapshot) []tablehealth.Finding {
	if snap.Rows < embeddingMinRows || s.d.VectorReady == nil || !s.d.VectorReady() || s.d.ProviderReady == nil || !s.d.ProviderReady(ctx) {
		return nil
	}
	t := snap.Table
	embedded := map[uuid.UUID]bool{}
	if rows, err := s.d.Pool.Query(ctx, `SELECT field_id FROM deskdb.embedding_fields WHERE table_id = $1`, t.ID); err == nil {
		ids, _ := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		for _, id := range ids {
			embedded[id] = true
		}
	}
	var out []tablehealth.Finding
	checked := 0
	for _, f := range t.Fields {
		if (f.Type != fieldtypes.LongText && f.Type != fieldtypes.Text) || isPersonal(t, f) || embedded[f.ID] || checked >= maxSampledFields {
			continue
		}
		checked++
		var lf lengthFacts
		if v, ok := s.c.get(f.ID); ok {
			lf = v.(lengthFacts)
		} else {
			if ctx.Err() != nil {
				break
			}
			lf = s.lengths(ctx, t, f)
			if ctx.Err() == nil {
				s.c.put(f.ID, lf)
			}
		}
		if lf.n >= embeddingMinSamp && lf.avg >= embeddingMinChar {
			out = append(out, tablehealth.Finding{
				Kind: FindingEmbedding, Severity: tablehealth.Info, FieldIDs: []uuid.UUID{f.ID},
				Evidence: map[string]any{"records": snap.Rows, "averageChars": int(lf.avg), "sampled": lf.n},
			})
		}
	}
	return out
}

// lengths asks the database for the number and average length of up to 200
// filled values: no value leaves it.
func (s *embeddingSource) lengths(ctx context.Context, t tables.Table, f tables.Field) lengthFacts {
	if f.PhysicalName == "" || t.PhysicalName == "" {
		return lengthFacts{}
	}
	ctx, cancel := context.WithTimeout(ctx, sampleTimeout)
	defer cancel()
	col := sqlbuilder.New().Ident(f.PhysicalName).Text()
	var lf lengthFacts
	err := s.d.Pool.QueryRow(ctx, `SELECT count(*), coalesce(avg(char_length(v)), 0)::float8 FROM (SELECT `+col+`::text AS v FROM `+
		pgx.Identifier{t.SchemaName, t.PhysicalName}.Sanitize()+` WHERE `+col+` IS NOT NULL AND `+col+`::text <> '' LIMIT 200) s`).Scan(&lf.n, &lf.avg)
	if err != nil {
		return lengthFacts{}
	}
	return lf
}
