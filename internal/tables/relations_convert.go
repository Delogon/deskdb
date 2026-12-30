package tables

// M8-P17: the two conversions a relation suggestion asks for. Both go through
// the field conversion endpoints (TABLES.md section 8):
//
//   - text, email or number to link: every value is looked up in a key field
//     of another table and becomes a link. The field keeps its id; the old
//     column stays as a field in the trash.
//   - the same to lookup: a column that copies a field of the linked record
//     becomes a lookup of it. Nothing is stored, so it is instant.
//
// A link stores no column, so the inline path writes the links in one
// transaction and the background path (conversion_run.go) writes them batch
// by batch before the swap.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/detect"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/trash"
)

const (
	// relationMaxNew bounds the records one conversion creates in the target.
	relationMaxNew = 5000
	// relationMaxListed bounds the unmatched values a preview lists.
	relationMaxListed = 50

	relationCreate = "create"
	relationEmpty  = "empty"
)

// RecordCreator creates records inside a transaction (records.CreateTx).
type RecordCreator func(ctx context.Context, tx pgx.Tx, actor auth.Actor, t Table, inputs []api.RecordInput) (int, error)

// SetRelationCreator lets a conversion into a link create the records that
// are missing in the target. Call it while the app is built.
func (s *Service) SetRelationCreator(create RecordCreator) { s.relationCreator = create }

// RelationSource reports whether a field of this type can name records.
func RelationSource(t fieldtypes.ID) bool {
	return t == fieldtypes.Text || t == fieldtypes.Email || t == fieldtypes.Number
}

// RelationKeyField reports whether values can be looked up in a field: the
// primary field, or a unique one.
func RelationKeyField(f Field) bool {
	if !f.IsPrimary && !f.Unique {
		return false
	}
	switch f.Type {
	case fieldtypes.Text, fieldtypes.Email, fieldtypes.URL, fieldtypes.Phone, fieldtypes.Number:
		return true
	}
	return false
}

// RelationValues calls fn with up to limit filled values of a field, as text.
// The caller decides who may see them.
func RelationValues(ctx context.Context, q db.Querier, t Table, f Field, limit int64, fn func(id uuid.UUID, value string)) error {
	column := sqlbuilder.New().Ident(f.PhysicalName).Text()
	rows, err := q.Query(ctx, "SELECT id, "+column+"::text FROM "+qualified(t.SchemaName, t.PhysicalName)+
		" WHERE "+column+" IS NOT NULL LIMIT $1", limit)
	if err != nil {
		return fmt.Errorf("tables: read values: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var value string
		if err := rows.Scan(&id, &value); err != nil {
			return fmt.Errorf("tables: read values: %w", err)
		}
		fn(id, value)
	}
	return rows.Err()
}

// relationSpec is the options of a conversion into a link, and what a
// background conversion stores as its target options.
type relationSpec struct {
	TargetTableID uuid.UUID `json:"targetTableId"`
	// KeyFieldID is the field of the target the values are looked up in.
	KeyFieldID uuid.UUID `json:"keyFieldId"`
	// Separated reads a cell as a list separated by commas or semicolons.
	Separated bool `json:"separated,omitempty"`
	// Unmatched is what happens to values with no record: create or empty.
	Unmatched string `json:"unmatched,omitempty"`
}

type relationLookupSpec struct {
	LinkFieldID   uuid.UUID `json:"linkFieldId"`
	TargetFieldID uuid.UUID `json:"targetFieldId"`
}

// relationLinkOptions turns the spec into the options the link field keeps.
func (s *Service) relationLinkOptions(raw json.RawMessage) (json.RawMessage, error) {
	var spec relationSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, kernel.Invalid("The link options are not valid.")
	}
	options, err := json.Marshal(map[string]any{"targetTableId": spec.TargetTableID.String(), "relation": fieldtypes.RelationManyToMany})
	if err != nil {
		return nil, err
	}
	return s.mustType(fieldtypes.Link).ValidateOptions(options)
}

// relationResolver finds the records that values name.
type relationResolver struct {
	spec      relationSpec
	source    Table
	field     Field
	target    Table
	key       Field
	number    bool
	ids       map[string]uuid.UUID // wanted key to record; Nil when several share it
	names     map[string]string    // wanted key to its first spelling
	order     []string
	matched   int
	unmatched []string // keys with no record
}

func (r *relationResolver) keyOf(value string) string {
	if r.number {
		return detect.RelationNumberKey(value)
	}
	return detect.RelationKey(value)
}

func (r *relationResolver) parts(value string) []string {
	if r.spec.Separated {
		return detect.RelationItems(value)
	}
	return []string{value}
}

// load reads the distinct values of the source and the records of the target
// they name.
func (r *relationResolver) load(ctx context.Context, q db.Querier) error {
	r.ids, r.names, r.order, r.unmatched, r.matched = map[string]uuid.UUID{}, map[string]string{}, nil, nil, 0
	err := RelationValues(ctx, q, r.source, r.field, 1<<62, func(_ uuid.UUID, value string) {
		for _, part := range r.parts(value) {
			key := r.keyOf(part)
			if _, seen := r.names[key]; key != "" && !seen {
				r.names[key] = strings.Join(strings.Fields(part), " ")
				r.order = append(r.order, key)
			}
		}
	})
	if err != nil {
		return err
	}
	err = RelationValues(ctx, q, r.target, r.key, 1<<62, func(id uuid.UUID, value string) {
		key := r.keyOf(value)
		if _, wanted := r.names[key]; !wanted {
			return
		}
		if _, twice := r.ids[key]; twice {
			r.ids[key] = uuid.Nil
			return
		}
		r.ids[key] = id
	})
	if err != nil {
		return err
	}
	for _, key := range r.order {
		if id, ok := r.ids[key]; ok && id != uuid.Nil {
			r.matched++
		} else if !ok {
			r.unmatched = append(r.unmatched, key)
		}
	}
	return nil
}

// currentUnder reports whether what load read in an earlier snapshot, whose
// oldest running transaction was since, still holds. The caller has locked the
// target, so writers wait: only the records written since then are read, not
// the whole table. deleted also looks for records that are gone.
func (r *relationResolver) currentUnder(ctx context.Context, tx pgx.Tx, since string, deleted bool) (bool, error) {
	matched := make(map[uuid.UUID]bool, len(r.ids))
	for _, id := range r.ids {
		if id != uuid.Nil {
			matched[id] = true
		}
	}
	column := sqlbuilder.New().Ident(r.key.PhysicalName).Text()
	table := qualified(r.target.SchemaName, r.target.PhysicalName)
	rows, err := tx.Query(ctx, "SELECT id, "+column+"::text FROM "+table+" WHERE "+writtenSince, since)
	if err != nil {
		return false, fmt.Errorf("tables: read what changed: %w", err)
	}
	current := true
	var id uuid.UUID
	var value *string
	if _, err := pgx.ForEachRow(rows, []any{&id, &value}, func() error {
		key := ""
		if value != nil {
			key = r.keyOf(*value)
		}
		_, wanted := r.names[key]
		known, found := r.ids[key]
		switch {
		case wanted && found && (known == id || known == uuid.Nil): // as it was, or no record's own name
		case wanted, matched[id]:
			current = false
		}
		return nil
	}); err != nil {
		return false, fmt.Errorf("tables: read what changed: %w", err)
	}
	if !current || !deleted || len(matched) == 0 {
		return current, nil
	}
	ids := make([]string, 0, len(matched))
	for id := range matched {
		ids = append(ids, id.String())
	}
	var live int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE id = ANY($1::uuid[])", ids).Scan(&live); err != nil {
		return false, fmt.Errorf("tables: read what changed: %w", err)
	}
	return live == len(ids), nil
}

// writtenSince is the condition that a row version was written by the
// transaction $1 or a later one. It may also hold for older ones, never the
// other way round.
const writtenSince = "age(xmin) <= age($1::text::xid)"

// resolve returns the records a cell names and how many of its names have
// none, or no room: a record holds MaxLinksPerRecord links. A name two records
// share names neither.
func (r *relationResolver) resolve(value string) (ids []string, missing int) {
	for _, part := range r.parts(value) {
		key := r.keyOf(part)
		if key == "" {
			continue
		}
		id := r.ids[key]
		if id == uuid.Nil {
			missing++
			continue
		}
		switch text := id.String(); {
		case slices.Contains(ids, text):
		case len(ids) == fieldtypes.MaxLinksPerRecord:
			missing++
		default:
			ids = append(ids, text)
		}
	}
	return ids, missing
}

func (s *Service) relationResolverFor(ctx context.Context, q db.Querier, t Table, field Field, raw json.RawMessage) (*relationResolver, error) {
	var spec relationSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, kernel.Invalid("The link options are not valid.")
	}
	target, err := loadTable(ctx, q, spec.TargetTableID, "")
	if err != nil {
		return nil, err
	}
	key, ok := target.Field(spec.KeyFieldID)
	if !ok {
		return nil, kernel.NotFound("field")
	}
	r := &relationResolver{spec: spec, source: t, field: field, target: target, key: key, number: field.Type == fieldtypes.Number}
	return r, r.load(ctx, q)
}

// relationValue is one record of a conversion into a link.
type relationValue struct {
	id  uuid.UUID
	ids []string
}

// relationWriteLinks replaces the links of the records.
func relationWriteLinks(ctx context.Context, tx pgx.Tx, fieldID uuid.UUID, values []relationValue) error {
	var records, sources, targets []string
	var ordinals []int32
	for _, v := range values {
		records = append(records, v.id.String())
		for i, target := range v.ids {
			sources, targets, ordinals = append(sources, v.id.String()), append(targets, target), append(ordinals, int32(i))
		}
	}
	if len(records) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM deskdb.links WHERE field_id = $1 AND source_record_id = ANY($2::uuid[])`, fieldID, records); err != nil {
		return fmt.Errorf("tables: write links: %w", err)
	}
	if len(sources) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO deskdb.links (field_id, source_record_id, target_record_id, ordinal)
		SELECT $1, s, t, o FROM unnest($2::uuid[], $3::uuid[], $4::int[]) AS u(s, t, o)`,
		fieldID, sources, targets, ordinals); err != nil {
		return fmt.Errorf("tables: write links: %w", err)
	}
	return nil
}

// relationPlan is a checked request for one of the two conversions.
type relationPlan struct {
	table    Table
	field    Field
	to       fieldtypes.ID
	options  json.RawMessage
	target   Table
	key      Field // the key field, or the field looked up
	link     Field // the link a lookup goes through
	spec     relationSpec
	impact   api.Impact
	blocked  string
	personal bool
	large    bool
}

func (s *Service) relationPlanOf(ctx context.Context, tx pgx.Tx, actor auth.Actor, t Table, fieldID uuid.UUID, to fieldtypes.ID, raw json.RawMessage) (relationPlan, error) {
	p := relationPlan{to: to}
	seen, err := s.authorize(ctx, tx, actor, t, authz.ActionSchemaEdit)
	if err != nil {
		return p, err
	}
	p.table = t
	field, found := t.Field(fieldID)
	if !found {
		return p, kernel.NotFound("field")
	}
	p.field = field
	if err := refuseConverting(field); err != nil {
		return p, err
	}
	if err := refuseStorageField(t, field.ID); err != nil {
		return p, err
	}
	if !RelationSource(field.Type) || field.IsPrimary {
		return p, kernel.Invalid("This field type conversion is unavailable.")
	}
	var targetID, keyID uuid.UUID
	var lookup relationLookupSpec
	if to == fieldtypes.Link {
		if err := json.Unmarshal(raw, &p.spec); err != nil {
			return p, kernel.Invalid("The link options are not valid.")
		}
		targetID, keyID = p.spec.TargetTableID, p.spec.KeyFieldID
		if targetID == t.ID {
			return p, kernel.Invalid("Choose another table to link to.")
		}
		if p.spec.Separated && field.Type == fieldtypes.Number {
			return p, kernel.Invalid("A number is not a list.")
		}
		switch p.spec.Unmatched {
		case "", relationCreate, relationEmpty:
		default:
			return p, kernel.Invalid("Values without a record are created or left empty.")
		}
	} else {
		if err := json.Unmarshal(raw, &lookup); err != nil {
			return p, kernel.Invalid("The lookup options are not valid.")
		}
		link, ok := t.Field(lookup.LinkFieldID)
		if !ok || link.Type != fieldtypes.Link || !seen.Access.FieldVisible(link.ID) {
			return p, kernel.NotFound("field")
		}
		p.link = link
		cfg, err := LinkConfig(link)
		if err != nil {
			return p, err
		}
		targetID, keyID = cfg.TargetTableID, lookup.TargetFieldID
	}
	target, err := loadTable(ctx, tx, targetID, "")
	if err != nil {
		return p, err
	}
	if target.BaseID != t.BaseID {
		return p, kernel.NotFound("table")
	}
	visible, err := s.authorize(ctx, tx, actor, target, authz.ActionRead)
	if err != nil {
		return p, err
	}
	if keyID == uuid.Nil {
		if i := slices.IndexFunc(target.Fields, func(f Field) bool { return f.IsPrimary }); i >= 0 {
			keyID = target.Fields[i].ID
		}
	}
	key, ok := target.Field(keyID)
	if !ok || !visible.Access.FieldVisible(key.ID) {
		return p, kernel.NotFound("field")
	}
	p.target, p.key = target, key
	p.personal = t.PersonalData || field.PersonalData || target.PersonalData || key.PersonalData ||
		seen.Access.IsPersonal(field.ID) || visible.Access.IsPersonal(key.ID)

	if to == fieldtypes.Link {
		if !RelationKeyField(key) || (key.Type == fieldtypes.Number) != (field.Type == fieldtypes.Number) {
			return p, kernel.Invalid("Values are looked up in the primary field or a unique field of a matching type.")
		}
		p.spec.KeyFieldID = key.ID
		stored := p.spec
		stored.Unmatched = ""
		if p.options, err = json.Marshal(stored); err != nil {
			return p, err
		}
		linkOptions, err := s.relationLinkOptions(p.options)
		if err != nil {
			return p, err
		}
		if _, err := s.validateLinkReferences(ctx, tx, t, s.mustType(fieldtypes.Link), linkOptions); err != nil {
			return p, err
		}
		if err := s.checkNewFieldStorage(ctx, tx, t, fieldtypes.Link, false, linkOptions); err != nil {
			return p, err
		}
	} else {
		if key.Type != field.Type {
			return p, kernel.Invalid("A lookup replaces a field of the same type as the one it shows.")
		}
		options, err := json.Marshal(map[string]any{"linkFieldId": lookup.LinkFieldID, "targetFieldId": key.ID, "mode": "first"})
		if err != nil {
			return p, err
		}
		if options, err = s.mustType(fieldtypes.Lookup).ValidateOptions(options); err != nil {
			return p, err
		}
		if p.options, err = s.checkNewField(ctx, tx, t, field.ID, field.Name, s.mustType(fieldtypes.Lookup), options); err != nil {
			return p, err
		}
	}
	g, err := s.loadGraph(ctx, tx, t.BaseID)
	if err != nil {
		return p, err
	}
	p.impact = g.impactOf(field.ID)
	switch err := s.checkReaders(g, field, to, p.options); {
	case err != nil:
		p.blocked = err.Error()
	case field.Required:
		p.blocked = "Turn off the required rule before converting this field."
	case field.Unique:
		p.blocked = "Turn off the unique rule before converting this field."
	}
	if to == fieldtypes.Link && s.background.ready.Load() {
		p.large, err = rowCountOver(ctx, tx, t, s.backfillThreshold())
	}
	return p, err
}

// digest starts the fingerprint of a preview: the field, the target and the
// readers. What happens to unmatched values is chosen after the preview.
func (p relationPlan) digest() (func(any) error, func() string, error) {
	digest := sha256.New()
	encoder := json.NewEncoder(digest)
	encode := func(v any) error { return encoder.Encode(v) }
	readers := []uuid.UUID{}
	for _, d := range slices.Concat(p.impact.Direct, p.impact.Transitive) {
		readers = append(readers, d.FieldID)
	}
	err := encode([]any{p.field.ID, p.field.Type, p.field.Options, p.field.Required, p.field.Unique, p.to, p.options, readers, p.large})
	return encode, func() string { return hex.EncodeToString(digest.Sum(nil)) }, err
}

// relationRows walks the records of the source in batches.
func relationRows(ctx context.Context, tx pgx.Tx, query string, args []any, fn func(id uuid.UUID, own, linked string, links int) error) error {
	var after uuid.UUID
	for {
		rows, err := tx.Query(ctx, query, append([]any{after, conversionBatch}, args...)...)
		if err != nil {
			return fmt.Errorf("tables: read values for conversion: %w", err)
		}
		type row struct {
			id          uuid.UUID
			own, linked *string
			links       int
		}
		batch, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
			var v row
			return v, r.Scan(&v.id, &v.own, &v.linked, &v.links)
		})
		if err != nil {
			return fmt.Errorf("tables: read values for conversion: %w", err)
		}
		for _, v := range batch {
			var own, linked string
			if v.own != nil {
				own = *v.own
			}
			if v.linked != nil {
				linked = *v.linked
			}
			if err := fn(v.id, own, linked, v.links); err != nil {
				return err
			}
		}
		if len(batch) < conversionBatch {
			return nil
		}
		after = batch[len(batch)-1].id
	}
}

// relationEvaluate counts what the conversion does. With write it also
// stores the links.
func (s *Service) relationEvaluate(ctx context.Context, tx pgx.Tx, p *relationPlan, r *relationResolver, write bool) (api.FieldConversionPreview, error) {
	preview := api.FieldConversionPreview{Samples: []api.FieldConversionSample{}, Impact: p.impact, BlockedReason: p.blocked, Background: p.large}
	encode, sum, err := p.digest()
	if err != nil {
		return preview, err
	}
	column := sqlbuilder.New().Ident(p.field.PhysicalName).Text()
	table := qualified(p.table.SchemaName, p.table.PhysicalName)
	var lost []api.FieldConversionSample
	sample := func(list *[]api.FieldConversionSample, id uuid.UUID, before, after string) {
		if p.personal || len(*list) >= 5 {
			return
		}
		v := api.FieldConversionSample{RecordID: id, Before: &before}
		if after != "" {
			v.After = &after
		}
		*list = append(*list, v)
	}
	if p.to == fieldtypes.Lookup {
		shown := sqlbuilder.New().Ident(p.key.PhysicalName).Text()
		query := "SELECT s.id, s." + column + "::text, (array_agg(g." + shown + "::text ORDER BY l.ordinal))[1], count(l.field_id)::int FROM " +
			table + " s LEFT JOIN deskdb.links l ON l.field_id = $3 AND l.source_record_id = s.id LEFT JOIN " +
			qualified(p.target.SchemaName, p.target.PhysicalName) + " g ON g.id = l.target_record_id WHERE s.id > $1 GROUP BY s.id ORDER BY s.id LIMIT $2"
		err = relationRows(ctx, tx, query, []any{p.link.ID}, func(id uuid.UUID, own, linked string, _ int) error {
			switch {
			case own == "" && linked == "":
				preview.EmptyRows++
			case detect.RelationKey(own) == detect.RelationKey(linked):
				preview.ConvertedRows++
			default:
				preview.LossyRows++
				sample(&lost, id, own, linked)
			}
			return encode([]any{id, own, linked})
		})
	} else {
		var pending []relationValue
		flush := func() error {
			defer func() { pending = pending[:0] }()
			if !write {
				return nil
			}
			return relationWriteLinks(ctx, tx, p.field.ID, pending)
		}
		query := "SELECT id, " + column + "::text, NULL::text, 0 FROM " + table + " WHERE id > $1 ORDER BY id LIMIT $2"
		err = relationRows(ctx, tx, query, nil, func(id uuid.UUID, own, _ string, _ int) error {
			ids, missing := r.resolve(own)
			switch {
			case strings.TrimSpace(own) == "":
				preview.EmptyRows++
			case missing > 0:
				preview.LossyRows++
				sample(&lost, id, own, "")
			default:
				preview.ConvertedRows++
				sample(&preview.Samples, id, own, own)
			}
			if pending = append(pending, relationValue{id, ids}); len(pending) >= conversionBatch {
				if err := flush(); err != nil {
					return err
				}
			}
			if p.large {
				return nil
			}
			// What the values are and what they name: a record added to the
			// target since the preview changes the token.
			return encode([]any{id, own, ids})
		})
		if err == nil {
			err = flush()
		}
	}
	if err != nil {
		return preview, err
	}
	preview.Samples = append(preview.Samples, lost...)
	preview.Token = sum()
	return preview, nil
}

// relationCreateBlocked says why the missing records cannot be created, or "".
func (s *Service) relationCreateBlocked(ctx context.Context, tx pgx.Tx, actor auth.Actor, p *relationPlan, missing int) string {
	switch {
	case s.relationCreator == nil || p.target.IsTimeSeries():
		return "Records cannot be created in this table from here."
	case missing > relationMaxNew:
		return fmt.Sprintf("More than %d values have no record. Import them into the table first.", relationMaxNew)
	}
	if _, err := s.authorize(ctx, tx, actor, p.target, authz.ActionRecordWrite); err != nil {
		return "You may not add records to this table."
	}
	for _, f := range p.target.Fields {
		if f.ID != p.key.ID && f.Required && len(f.DefaultValue) == 0 {
			return fmt.Sprintf("The field %q is required, so records cannot be created from the values alone.", f.Name)
		}
	}
	return ""
}

func (s *Service) relationLinkInfo(ctx context.Context, tx pgx.Tx, actor auth.Actor, p *relationPlan, r *relationResolver) *api.FieldConversionLink {
	info := &api.FieldConversionLink{
		TargetTableID: p.target.ID, TargetTableName: p.target.Name, KeyFieldID: p.key.ID, KeyFieldName: p.key.Name,
		MatchedValues: r.matched, UnmatchedValues: len(r.order) - r.matched, Unmatched: []string{}, Personal: p.personal,
	}
	if !p.personal {
		for _, key := range r.order {
			if r.ids[key] == uuid.Nil && len(info.Unmatched) < relationMaxListed {
				info.Unmatched = append(info.Unmatched, r.names[key])
			}
		}
	}
	info.NewRecords = len(r.unmatched)
	info.CreateBlockedReason = s.relationCreateBlocked(ctx, tx, actor, p, len(r.unmatched))
	return info
}

func (s *Service) relationResolverOf(ctx context.Context, tx pgx.Tx, p *relationPlan) (*relationResolver, error) {
	r := &relationResolver{spec: p.spec, source: p.table, field: p.field, target: p.target, key: p.key, number: p.field.Type == fieldtypes.Number}
	return r, r.load(ctx, tx)
}

// previewRelation reads one snapshot and holds no lock.
func (s *Service) previewRelation(ctx context.Context, actor auth.Actor, fieldID uuid.UUID, to fieldtypes.ID, options json.RawMessage) (api.FieldConversionPreview, error) {
	var preview api.FieldConversionPreview
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		t, err := loadTable(ctx, tx, tableOfField(ctx, tx, fieldID), "")
		if err != nil {
			return err
		}
		p, err := s.relationPlanOf(ctx, tx, actor, t, fieldID, to, options)
		if err != nil {
			return err
		}
		var r *relationResolver
		if to == fieldtypes.Link {
			if r, err = s.relationResolverOf(ctx, tx, &p); err != nil {
				return err
			}
		}
		if preview, err = s.relationEvaluate(ctx, tx, &p, r, false); err != nil {
			return err
		}
		if r != nil {
			preview.Link = s.relationLinkInfo(ctx, tx, actor, &p, r)
		}
		return nil
	})
	return preview, err
}

// relationPrepared is what a confirmation reads before it locks anything.
type relationPrepared struct {
	plan relationPlan
	head string // the fingerprint of the plan, without the values
	// since is the oldest transaction that the snapshot did not see the end of.
	since    string
	resolver *relationResolver
}

func errRelationStale() error {
	return kernel.Conflict("The field or its records changed. Preview the conversion again.")
}

// planHead is the fingerprint of a plan without the values.
func (p relationPlan) planHead() (string, error) {
	_, sum, err := p.digest()
	return sum(), err
}

// needsResolver says whether the confirmation itself looks values up: for a
// large table only the job does, unless missing records are to be created.
func (p relationPlan) needsResolver() bool {
	return p.to == fieldtypes.Link && (!p.large || p.spec.Unmatched == relationCreate)
}

// prepareRelation reads what takes long, all values of the field and of the
// field they are looked up in, from a snapshot, while everybody can write.
func (s *Service) prepareRelation(ctx context.Context, actor auth.Actor, fieldID uuid.UUID, to fieldtypes.ID, options json.RawMessage, token string) (relationPrepared, error) {
	var out relationPrepared
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT pg_snapshot_xmin(pg_current_snapshot())::xid::text`).Scan(&out.since); err != nil {
			return fmt.Errorf("tables: read snapshot: %w", err)
		}
		t, err := s.unlocked(ctx, tx, tableOfField(ctx, tx, fieldID))
		if err != nil {
			return err
		}
		if out.plan, err = s.relationPlanOf(ctx, tx, actor, t, fieldID, to, options); err != nil {
			return err
		}
		if out.head, err = out.plan.planHead(); err != nil {
			return err
		}
		if out.plan.blocked != "" {
			return kernel.Conflict(out.plan.blocked)
		}
		if out.plan.needsResolver() {
			out.resolver, err = s.relationResolverOf(ctx, tx, &out.plan)
			return err
		}
		if to == fieldtypes.Lookup {
			preview, err := s.relationEvaluate(ctx, tx, &out.plan, nil, false)
			if err != nil {
				return err
			}
			if preview.Token != token {
				return errRelationStale()
			}
		}
		return nil
	})
	if db.IsUndefined(err) {
		err = errRelationStale()
	}
	return out, err
}

// writtenIn reports whether a record of the table was written since.
func writtenIn(ctx context.Context, tx pgx.Tx, t Table, since string) (bool, error) {
	var written bool
	err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+qualified(t.SchemaName, t.PhysicalName)+" WHERE "+writtenSince+")", since).Scan(&written)
	if err != nil {
		return false, fmt.Errorf("tables: read what changed: %w", err)
	}
	return written, nil
}

// confirmRelation applies a previewed conversion, or starts it in the
// background for a large table. Under the locks it reads only what changed
// since prepareRelation, and the values of a table small enough to convert at
// once.
func (s *Service) confirmRelation(ctx context.Context, actor auth.Actor, fieldID uuid.UUID, to fieldtypes.ID, options json.RawMessage, token string) (api.Field, error) {
	var updated api.Field
	before, err := s.prepareRelation(ctx, actor, fieldID, to, options, token)
	if err != nil {
		return updated, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, tableOfField(ctx, tx, fieldID))
		if err != nil {
			return err
		}
		p, err := s.relationPlanOf(ctx, tx, actor, t, fieldID, to, options)
		if err != nil {
			return err
		}
		if p.blocked != "" {
			return kernel.Conflict(p.blocked)
		}
		head, err := p.planHead()
		if err != nil {
			return err
		}
		if head != before.head || p.field.PhysicalName != before.plan.field.PhysicalName ||
			p.key.PhysicalName != before.plan.key.PhysicalName || p.key.Type != before.plan.key.Type {
			return errRelationStale()
		}
		r := before.resolver
		if r != nil {
			// Writers of the target wait, so what the preview counted is what
			// is linked.
			if _, err := s.locked(ctx, tx, p.target.ID); err != nil {
				return err
			}
			// The job looks for records again, so there a deleted one is no matter.
			current, err := r.currentUnder(ctx, tx, before.since, !p.large)
			if err != nil {
				return err
			}
			if !current {
				return errRelationStale()
			}
		}
		if p.large {
			if head != token {
				return errRelationStale()
			}
			if err := s.relationCreateMissing(ctx, tx, actor, &p, r); err != nil {
				return err
			}
			plan := conversion{field: p.field, from: s.mustType(p.field.Type), to: s.mustType(to), options: p.options}
			updated, err = s.expandConversion(ctx, tx, actor, t, p.field, plan, nil)
			return err
		}
		// prepareRelation compared the values that a lookup replaces; they are
		// read again only when a record was written since.
		again := to == fieldtypes.Link
		if !again {
			if again, err = writtenIn(ctx, tx, t, before.since); err != nil {
				return err
			}
		}
		if again {
			preview, err := s.relationEvaluate(ctx, tx, &p, r, false)
			if err != nil {
				return err
			}
			if preview.Token != token {
				return errRelationStale()
			}
		}
		options := p.options
		if to == fieldtypes.Link {
			if err := s.relationCreateMissing(ctx, tx, actor, &p, r); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM deskdb.links WHERE field_id = $1`, p.field.ID); err != nil {
				return fmt.Errorf("tables: write links: %w", err)
			}
			if _, err := s.relationEvaluate(ctx, tx, &p, r, true); err != nil {
				return err
			}
			if options, err = s.relationLinkOptions(p.options); err != nil {
				return err
			}
		}
		if err := s.dropFieldIndexes(ctx, tx, t, p.field.ID); err != nil {
			return err
		}
		field := p.field
		if err := s.relationMoveColumn(ctx, tx, t, field, to, options, nil, "", actor); err != nil {
			return err
		}
		field.Type, field.Options, field.DefaultValue, field.PhysicalName = to, options, nil, ""
		updated = s.fieldsToAPI([]Field{field})[0]
		if err := s.fieldChanged(ctx, tx, actor, t, audit.FieldConvert, field); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: t.WorkspaceID, Topic: outbox.TopicRecords, Key: t.ID, Name: outbox.EventRecordsChanged,
			Payload: map[string]any{"tableId": t.ID, "kind": "upsert"},
		})
	})
	return updated, err
}

// relationCreateMissing creates a record in the target for every value that
// has none, when the person asked for it.
func (s *Service) relationCreateMissing(ctx context.Context, tx pgx.Tx, actor auth.Actor, p *relationPlan, r *relationResolver) error {
	if p.spec.Unmatched != relationCreate || r == nil || len(r.unmatched) == 0 {
		return nil
	}
	if reason := s.relationCreateBlocked(ctx, tx, actor, p, len(r.unmatched)); reason != "" {
		return kernel.Conflict(reason)
	}
	target, err := s.authorize(ctx, tx, actor, p.target, authz.ActionRecordWrite)
	if err != nil {
		return err
	}
	inputs := make([]api.RecordInput, len(r.unmatched))
	for i, key := range r.unmatched {
		id := kernel.NewID()
		var value any = r.names[key]
		if r.number {
			value = json.Number(key)
		}
		inputs[i] = api.RecordInput{ID: &id, Values: map[string]any{p.key.ID.String(): value}}
		r.ids[key] = id
	}
	_, err = s.relationCreator(ctx, tx, actor, target, inputs)
	return err
}

// relationMoveColumn points the field at its new type and column (empty for a
// link or a lookup) and keeps the old column as a field in the trash, so that
// restoring it brings the old values back.
func (s *Service) relationMoveColumn(ctx context.Context, tx pgx.Tx, t Table, field Field, to fieldtypes.ID,
	options, newDefault json.RawMessage, newColumn string, starter auth.Actor,
) error {
	if _, err := tx.Exec(ctx, `
		UPDATE deskdb.fields SET type = $2, options = $3, default_value = $4, physical_name = $5 WHERE id = $1`,
		field.ID, string(to), options, nullable(newDefault), newColumn); err != nil {
		return fmt.Errorf("tables: swap: %w", err)
	}
	keep := kernel.NewID()
	keepName := field.Name
	if r := []rune(keepName); len(r) > 100 {
		keepName = string(r[:100])
	}
	keepName += " (before conversion)"
	var by any
	if starter.UserID != uuid.Nil {
		by = starter.UserID
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO deskdb.fields
			(id, table_id, physical_name, name, description, type, options, ordinal, is_primary, is_required, is_unique,
			 default_value, deleted_at, deleted_by, personal_data, personal_handling, not_personal)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, FALSE, FALSE, FALSE, $9, now(), $10, $11, $12, $13)`,
		keep, t.ID, field.PhysicalName, keepName, field.Description, string(field.Type), field.Options,
		field.Ordinal, nullable(field.DefaultValue), by,
		field.PersonalData, field.PersonalHandling, field.NotPersonal); err != nil {
		return fmt.Errorf("tables: keep the old column: %w", err)
	}
	return trash.Add(ctx, tx, t.WorkspaceID, starter, trash.Entry{
		Kind: trash.KindField, ObjectID: keep, ParentID: &t.ID, Label: keepName,
	})
}
