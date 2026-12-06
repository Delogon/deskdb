package records

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/tables"
)

// Links are stored as one row per edge in deskdb.links, never in a column of
// the record's own row. Reading a record reads its edges; writing one replaces
// them. Both happen in the transaction of the request, next to the record and
// its outbox event, so a reader never sees a record without the links it was
// written with.
//
// The database keeps two rules that no client can talk its way around:
//
//   - A record cannot link to the same record twice through one field (the
//     primary key of deskdb.links).
//   - A one-to-many link keeps each linked record in one list only (a trigger
//     that reads the field's relation).

// isLink reports the field type that keeps its values in the links table.
func isLink(id fieldtypes.ID) bool { return id == fieldtypes.Link }

// linkFieldsOf returns the link fields of a table, in display order.
func linkFieldsOf(t tables.Table) []tables.Field {
	out := make([]tables.Field, 0, 4)
	for _, f := range t.Fields {
		if isLink(f.Type) {
			out = append(out, f)
		}
	}
	return out
}

// linkIDs reads a validated link value.
func linkIDs(value json.RawMessage) ([]uuid.UUID, error) {
	var list []string
	if err := json.Unmarshal(value, &list); err != nil {
		return nil, kernel.Invalid("A link value is a list of record ids.")
	}
	out := make([]uuid.UUID, 0, len(list))
	for _, entry := range list {
		id, err := uuid.Parse(entry)
		if err != nil {
			return nil, kernel.Invalid("A link names a record by its id.")
		}
		out = append(out, id)
	}
	return out, nil
}

// attachLinks puts the linked records into the values of the given records,
// keyed by field id and in the order they were written. A link without any
// value is left out, like every other empty value.
func (s *Service) attachLinks(ctx context.Context, q db.Querier, t tables.Table, records []api.Record) error {
	fields := linkFieldsOf(t)
	if len(fields) == 0 || len(records) == 0 {
		return nil
	}
	fieldIDs := make([]uuid.UUID, 0, len(fields))
	for _, f := range fields {
		fieldIDs = append(fieldIDs, f.ID)
	}
	recordIDs := make([]uuid.UUID, 0, len(records))
	for _, record := range records {
		recordIDs = append(recordIDs, record.ID)
	}

	b := sqlbuilder.New().
		SQL("SELECT field_id, source_record_id, target_record_id FROM deskdb.links").
		SQL(" WHERE field_id = ANY(").Param(fieldIDs).SQL(") AND source_record_id = ANY(").Param(recordIDs).SQL(")").
		SQL(" ORDER BY field_id, source_record_id, ordinal")
	sql, args := b.Build()
	rows, err := q.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
	if err != nil {
		return fmt.Errorf("records: read links: %w", err)
	}
	defer rows.Close()

	type key struct{ field, source uuid.UUID }
	found := make(map[key][]string, len(records)*len(fields))
	for rows.Next() {
		var fieldID, sourceID, targetID uuid.UUID
		if err := rows.Scan(&fieldID, &sourceID, &targetID); err != nil {
			return fmt.Errorf("records: read links: %w", err)
		}
		k := key{field: fieldID, source: sourceID}
		found[k] = append(found[k], targetID.String())
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("records: read links: %w", err)
	}

	for _, record := range records {
		for _, f := range fields {
			ids := found[key{field: f.ID, source: record.ID}]
			if len(ids) == 0 {
				continue
			}
			if record.Values == nil {
				record.Values = make(map[string]any, len(fields))
			}
			record.Values[f.ID.String()] = ids
		}
	}
	return nil
}

// linkTarget is the table a link field points at, with the field's own rules.
type linkTarget struct {
	field  tables.Field
	config api.LinkFieldOptions
	table  tables.Table
}

// linkTargets resolves the tables the link fields of a table point at, once
// per request. A table in the trash is refused: its records cannot be linked
// while nobody can see them.
func (s *Service) linkTargets(ctx context.Context, tx pgx.Tx, t tables.Table, wanted map[uuid.UUID]bool) (map[uuid.UUID]linkTarget, error) {
	out := make(map[uuid.UUID]linkTarget, len(wanted))
	for _, f := range linkFieldsOf(t) {
		if !wanted[f.ID] {
			continue
		}
		cfg, err := tables.LinkConfig(f)
		if err != nil {
			return nil, err
		}
		target, err := s.tables.LoadWithSchemaLock(ctx, tx, cfg.TargetTableID)
		if err != nil {
			if kernel.AsNotFound(err) {
				return nil, kernel.Invalid(fmt.Sprintf(
					"The table the field \"%s\" links to is gone or in the trash.", f.Name))
			}
			return nil, err
		}
		out[f.ID] = linkTarget{field: f, config: cfg, table: target}
	}
	return out, nil
}

// requireLinkedRecords checks that every record a field links to exists, and
// locks each of them for the rest of the transaction so it cannot be deleted
// between this check and the write.
func requireLinkedRecords(ctx context.Context, tx pgx.Tx, owner tables.Field, target tables.Table, ids []uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	b := sqlbuilder.New().
		SQL("SELECT ").SQL(column(target, colID)).
		SQL(" FROM ").QualIdent(target.SchemaName, target.PhysicalName).
		SQL(" WHERE ").SQL(column(target, colID)).SQL(" = ANY(").Param(ids).SQL(")").
		SQL(" FOR KEY SHARE")
	sql, args := b.Build()
	rows, err := tx.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
	if err != nil {
		return fmt.Errorf("records: check linked records: %w", err)
	}
	defer rows.Close()

	present := make(map[uuid.UUID]bool, len(ids))
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return fmt.Errorf("records: check linked records: %w", err)
		}
		present[id] = true
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("records: check linked records: %w", err)
	}
	for _, id := range ids {
		if !present[id] {
			return kernel.Invalid(fmt.Sprintf(
				"The field \"%s\" links to a record that does not exist.", owner.Name))
		}
	}
	return nil
}

// replaceLinks stores exactly the given linked records for one record in one
// field, in the order given. An empty list clears the field.
func replaceLinks(ctx context.Context, tx pgx.Tx, target linkTarget, sourceRecordID uuid.UUID, ids []uuid.UUID) error {
	if _, err := tx.Exec(ctx,
		`DELETE FROM deskdb.links WHERE field_id = $1 AND source_record_id = $2`,
		target.field.ID, sourceRecordID); err != nil {
		return fmt.Errorf("records: replace links: %w", err)
	}
	if len(ids) == 0 {
		return nil
	}
	// One-to-many: take the field's lock before anything else, exactly like the
	// database trigger, so two writers cannot claim the same linked record at
	// the same time.
	if target.config.Relation == fieldtypes.RelationOneToMany {
		if err := tables.ClaimLinkField(ctx, tx, target.field.ID); err != nil {
			return err
		}
	}
	// WITH ORDINALITY keeps the order the client wrote: it is the order the
	// picker shows and the order a lookup reports first, last and join.
	const statement = `INSERT INTO deskdb.links (field_id, source_record_id, target_record_id, ordinal)
		SELECT $1, $2, linked.target, linked.ordinal - 1
		FROM unnest($3::uuid[]) WITH ORDINALITY AS linked(target, ordinal)`
	if _, err := tx.Exec(ctx, statement, target.field.ID, sourceRecordID, ids); err != nil {
		if db.UniqueConstraintName(err) == "links_one_to_many_claim" {
			return kernel.Conflict(fmt.Sprintf(
				"The field \"%s\" is one to many: a record that already belongs to another record cannot be linked.", target.field.Name))
		}
		return fmt.Errorf("records: write links: %w", err)
	}
	return nil
}

// writePreparedLinks stores the links of every prepared record. The targets of
// every field are checked before anything is written, so one unknown record
// leaves the whole request unchanged.
func (s *Service) writePreparedLinks(ctx context.Context, tx pgx.Tx, t tables.Table, rows []prepared) error {
	wanted := make(map[uuid.UUID]bool, 4)
	for _, row := range rows {
		for fieldID := range row.links {
			wanted[fieldID] = true
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	targets, err := s.linkTargets(ctx, tx, t, wanted)
	if err != nil {
		return err
	}
	for _, row := range rows {
		for _, f := range t.Fields {
			ids, ok := row.links[f.ID]
			if !ok {
				continue
			}
			target, known := targets[f.ID]
			if !known {
				return kernel.Invalid(fmt.Sprintf("The field \"%s\" no longer links records.", f.Name))
			}
			if err := requireLinkedRecords(ctx, tx, f, target.table, ids); err != nil {
				return err
			}
		}
	}
	for _, row := range rows {
		for _, f := range t.Fields {
			ids, ok := row.links[f.ID]
			if !ok {
				continue
			}
			if err := s.refuseHierarchyLoop(ctx, tx, t, targets[f.ID], row.id, ids); err != nil { // M7-D05
				return err
			}
			if err := replaceLinks(ctx, tx, targets[f.ID], row.id, ids); err != nil {
				return err
			}
		}
	}
	return nil
}

// linkPredicate builds the predicate of a filter on a link field. The
// emptiness of the link and the records it names are filterable; a filter value
// that is empty means "has no link", like every other field.
func linkPredicate(b *sqlbuilder.Builder, t tables.Table, field tables.Field, op fieldtypes.Operator, value json.RawMessage) (string, error) {
	links := func(extra string) string {
		return "EXISTS (SELECT 1 FROM deskdb.links l WHERE l.field_id = " +
			b.Placeholder(field.ID) + " AND l.source_record_id = " + column(t, colID) + extra + ")"
	}
	var text string
	if !fieldtypes.IsNull(value) {
		_ = json.Unmarshal(value, &text)
	}
	text = strings.TrimSpace(text)
	switch op {
	case fieldtypes.OpIsEmpty:
		return "NOT " + links(""), nil
	case fieldtypes.OpIsNotEmpty:
		return links(""), nil
	case fieldtypes.OpEq, fieldtypes.OpNeq:
		if text == "" {
			if op == fieldtypes.OpEq {
				return "NOT " + links(""), nil
			}
			return links(""), nil
		}
		id, err := uuid.Parse(text)
		if err != nil || id == uuid.Nil {
			return "", kernel.Invalid("The filter value must be the id of a linked record.")
		}
		predicate := links(" AND l.target_record_id = " + b.Placeholder(id))
		if op == fieldtypes.OpEq {
			return predicate, nil
		}
		return "NOT " + predicate, nil
	case fieldtypes.OpDescendantOf, fieldtypes.OpAncestorOf, fieldtypes.OpWithinLinksOf:
		return graphPredicate(b, t, field, op, value) // M7-D05: links_graph.go
	default:
		return "", kernel.Invalid(fmt.Sprintf(
			"The operator %q does not apply to the field %q.", op, field.Name))
	}
}

// clearReferencesTo settles what deleting records does to the links that point
// at them. A field that blocks deletion refuses the whole delete and names
// itself; every other field loses the links to the records that are going,
// because a link to a record nobody can see is not a value.
//
// It returns the records that lost a link, by table, so their change is
// announced as well.
func (s *Service) clearReferencesTo(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, ids []uuid.UUID) (map[uuid.UUID][]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `
		SELECT l.field_id, f.name, f.table_id, f.options ->> 'deleteBehavior', l.source_record_id
		FROM deskdb.links l
		JOIN deskdb.fields f ON f.id = l.field_id
		JOIN deskdb.tables ft ON ft.id = f.table_id
		WHERE l.target_record_id = ANY($1)
		  AND f.deleted_at IS NULL AND ft.deleted_at IS NULL
		ORDER BY l.field_id, l.source_record_id`, ids)
	if err != nil {
		return nil, fmt.Errorf("records: read links to deleted records: %w", err)
	}
	defer rows.Close()

	type reference struct {
		table   uuid.UUID
		field   uuid.UUID
		name    string
		blocked bool
	}
	references := make(map[uuid.UUID]reference, 8)
	changed := make(map[uuid.UUID][]uuid.UUID, 8)
	seen := make(map[uuid.UUID]map[uuid.UUID]bool, 8)
	// A record that is being deleted in this request does not block anything:
	// its own links go with it.
	deleted := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		deleted[id] = true
	}
	for rows.Next() {
		var fieldID, tableID, sourceID uuid.UUID
		var fieldName string
		var behavior *string
		if err := rows.Scan(&fieldID, &fieldName, &tableID, &behavior, &sourceID); err != nil {
			return nil, fmt.Errorf("records: read links to deleted records: %w", err)
		}
		if tableID == t.ID && deleted[sourceID] {
			continue
		}
		blocked := behavior != nil && *behavior == fieldtypes.DeleteBlockDelete
		references[fieldID] = reference{table: tableID, field: fieldID, name: fieldName, blocked: blocked}
		if blocked {
			continue
		}
		if seen[fieldID] == nil {
			seen[fieldID] = make(map[uuid.UUID]bool, 8)
		}
		if seen[fieldID][sourceID] {
			continue
		}
		seen[fieldID][sourceID] = true
		changed[tableID] = append(changed[tableID], sourceID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("records: read links to deleted records: %w", err)
	}

	for _, ref := range references {
		if ref.blocked {
			return nil, kernel.Conflict(fmt.Sprintf(
				"The field \"%s\" in another table blocks deleting a record that is linked to it.", ref.name))
		}
	}
	var clearing []uuid.UUID
	clearedFields := make(map[uuid.UUID]uuid.UUID, len(references))
	for fieldID, ref := range references {
		if !ref.blocked {
			clearing = append(clearing, fieldID)
			clearedFields[fieldID] = ref.table
		}
	}
	if len(clearing) > 0 {
		// Each record that loses a link remembers what it linked to.
		var sources []uuid.UUID
		for _, list := range changed {
			sources = append(sources, list...)
		}
		if err := s.unlinkHistory(ctx, tx, actor, t.WorkspaceID, t.ID, clearedFields, sources, ids); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx,
			`DELETE FROM deskdb.links WHERE field_id = ANY($1) AND target_record_id = ANY($2)`,
			clearing, ids); err != nil {
			return nil, fmt.Errorf("records: clear links to deleted records: %w", err)
		}
	}
	return changed, nil
}

// dropLinksOf removes the links that start at the given records. Their values
// were kept in the trash snapshot first, so restoring a record restores them.
func dropLinksOf(ctx context.Context, tx pgx.Tx, t tables.Table, ids []uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM deskdb.links
		WHERE source_record_id = ANY($1)
		  AND field_id IN (SELECT id FROM deskdb.fields WHERE table_id = $2)`, ids, t.ID); err != nil {
		return fmt.Errorf("records: drop links of deleted records: %w", err)
	}
	return nil
}

// restoreLinks puts the links of a restored record back, skipping the ones
// whose record or table is gone. A link is validated again, because the field
// may have changed while the record was in the trash.
func (s *Service) restoreLinks(ctx context.Context, tx pgx.Tx, t tables.Table, recordID uuid.UUID, values map[string]any) error {
	for _, f := range linkFieldsOf(t) {
		value, ok := values[f.ID.String()]
		if !ok {
			continue
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return fmt.Errorf("records: restore links: %w", err)
		}
		canonical, err := s.mustType(f.Type).ValidateValue(f.Options, raw)
		if err != nil {
			return kernel.Invalid(fmt.Sprintf(
				"The record cannot be restored: its value for \"%s\" is no longer allowed.", f.Name))
		}
		ids, err := linkIDs(canonical)
		if err != nil || len(ids) == 0 {
			continue
		}
		cfg, err := tables.LinkConfig(f)
		if err != nil {
			return err
		}
		kept, err := s.survivingLinks(ctx, tx, cfg.TargetTableID, ids)
		if err != nil {
			return err
		}
		if len(kept) == 0 {
			continue
		}
		target := linkTarget{field: f, config: cfg}
		if err := s.refuseHierarchyLoop(ctx, tx, t, target, recordID, kept); err != nil { // M7-D05
			return err
		}
		if err := replaceLinks(ctx, tx, target, recordID, kept); err != nil {
			return err
		}
	}
	return nil
}

// survivingLinks returns the records of a table that still exist. A table that
// is only in the trash keeps its rows, so its records survive; a table that was
// purged leaves nothing to link to.
func (s *Service) survivingLinks(ctx context.Context, q db.Querier, tableID uuid.UUID, ids []uuid.UUID) ([]uuid.UUID, error) {
	var schemaName, physical string
	err := q.QueryRow(ctx, `
		SELECT b.schema_name, t.physical_name
		FROM deskdb.tables t JOIN deskdb.bases b ON b.id = t.base_id
		WHERE t.id = $1`, tableID).Scan(&schemaName, &physical)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("records: read linked table: %w", err)
	}
	b := sqlbuilder.New().
		SQL("SELECT ").SQL(column(tables.Table{SchemaName: schemaName, PhysicalName: physical}, colID)).
		SQL(" FROM ").QualIdent(schemaName, physical).
		SQL(" WHERE ").SQL(column(tables.Table{SchemaName: schemaName, PhysicalName: physical}, colID)).
		SQL(" = ANY(").Param(ids).SQL(")")
	sql, args := b.Build()
	rows, err := q.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("records: read linked records: %w", err)
	}
	defer rows.Close()
	present := make(map[uuid.UUID]bool, len(ids))
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		present[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if present[id] {
			out = append(out, id)
		}
	}
	return out, nil
}

// announceLinks reports the records of other tables that lost a link because
// records were deleted.
func announceLinks(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID, changed map[uuid.UUID][]uuid.UUID) error {
	for tableID, ids := range changed {
		if len(ids) == 0 {
			continue
		}
		if len(ids) > eventIDLimit {
			ids = nil
		}
		err := outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: workspaceID, Topic: outbox.TopicRecords, Key: tableID,
			Name:    outbox.EventRecordsChanged,
			Payload: map[string]any{"tableId": tableID, "kind": "upsert", "ids": ids},
		})
		if err != nil {
			return err
		}
	}
	return nil
}
