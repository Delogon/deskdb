package records

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// CanonicalMatchKey converts a field value (in canonical JSON) to a stable map
// key for upsert matching. Empty / null values return "".
func CanonicalMatchKey(field tables.Field, canonical json.RawMessage) string {
	if fieldtypes.IsNull(canonical) {
		return ""
	}
	if field.Type == fieldtypes.Number {
		if r, ok := new(big.Rat).SetString(string(canonical)); ok {
			return r.RatString()
		}
	}
	return string(canonical)
}

// LookupByFieldTx returns existing record ids keyed by CanonicalMatchKey for
// the given match field inside an active transaction.
func (s *Service) LookupByFieldTx(ctx context.Context, tx pgx.Tx, t tables.Table, field tables.Field) (map[string][]uuid.UUID, error) {
	typ := s.mustType(field.Type)
	col := column(t, field.PhysicalName)
	b := sqlbuilder.New().
		SQL("SELECT ").SQL(column(t, colID)).SQL(", ").SQL(col).
		SQL(" FROM ").QualIdent(t.SchemaName, t.PhysicalName).
		SQL(" WHERE ").SQL(col).SQL(" IS NOT NULL")
	sql, args := b.Build()
	rows, err := tx.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("records: lookup by field: %w", err)
	}
	defer rows.Close()

	out := make(map[string][]uuid.UUID)
	for rows.Next() {
		var id uuid.UUID
		var raw any
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, fmt.Errorf("records: scan match row: %w", err)
		}
		decoded, err := typ.Decode(field.Options, raw)
		if err != nil {
			return nil, fmt.Errorf("records: decode match value: %w", err)
		}
		if key := CanonicalMatchKey(field, decoded); key != "" {
			out[key] = append(out[key], id)
		}
	}
	return out, rows.Err()
}

// TrashAllTx moves every existing record in t into the trash inside tx and
// deletes them from the physical table. It returns the number of removed rows.
func (s *Service) TrashAllTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table) (int, error) {
	idSQL := sqlbuilder.New().
		SQL("SELECT ").SQL(column(t, colID)).
		SQL(" FROM ").QualIdent(t.SchemaName, t.PhysicalName).
		SQL(" ORDER BY ").SQL(column(t, colID)).Text()
	rows, err := tx.Query(ctx, idSQL)
	if err != nil {
		return 0, fmt.Errorf("records: list for replace: %w", err)
	}
	allIDs, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, fmt.Errorf("records: collect ids for replace: %w", err)
	}
	if len(allIDs) == 0 {
		return 0, nil
	}

	deleted := make([]uuid.UUID, 0, len(allIDs))
	for start := 0; start < len(allIDs); start += maxDeleteBatch {
		end := min(start+maxDeleteBatch, len(allIDs))
		batch := allIDs[start:end]
		snapshots, err := s.snapshot(ctx, tx, t, batch)
		if err != nil {
			return 0, err
		}
		if len(snapshots) == 0 {
			continue
		}
		records := make([]api.Record, len(snapshots))
		for i := range snapshots {
			records[i] = snapshots[i].record
		}
		if err := s.attachLinks(ctx, tx, t, records); err != nil {
			return 0, err
		}
		for i := range snapshots {
			snapshots[i].record = records[i]
		}
		found := make([]uuid.UUID, 0, len(snapshots))
		labels := make([]string, 0, len(snapshots))
		data := make([]string, 0, len(snapshots))
		for _, snap := range snapshots {
			raw, err := json.Marshal(snap.data())
			if err != nil {
				return 0, fmt.Errorf("records: trash replace: %w", err)
			}
			found = append(found, snap.record.ID)
			labels = append(labels, clipLabel(snap.label(t)))
			data = append(data, string(raw))
		}
		b := sqlbuilder.New().SQL(`
			INSERT INTO deskdb.trash
				(workspace_id, kind, object_id, parent_id, label, snapshot, deleted_by)
			SELECT `).
			Param(t.WorkspaceID).SQL(", 'record', r.id, ").Param(t.ID).
			SQL(", r.label, r.data, ").Param(actor.UserID).
			SQL(" FROM unnest(").Param(found).SQL("::uuid[], ").Param(labels).
			SQL("::text[], ").Param(data).SQL("::jsonb[]) AS r(id, label, data)")
		sql, args := b.Build()
		if _, err := tx.Exec(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...); err != nil {
			return 0, fmt.Errorf("records: trash replace insert: %w", err)
		}
		if _, err := s.clearReferencesTo(ctx, tx, t, found); err != nil {
			return 0, err
		}
		if err := dropLinksOf(ctx, tx, t, found); err != nil {
			return 0, err
		}
		deleteSQL := sqlbuilder.New().SQL("DELETE FROM ").QualIdent(t.SchemaName, t.PhysicalName).
			SQL(" WHERE ").SQL(column(t, colID)).SQL(" = ANY($1)").Text()
		if _, err := tx.Exec(ctx, deleteSQL, found); err != nil {
			return 0, fmt.Errorf("records: delete replace: %w", err)
		}
		deleted = append(deleted, found...)
	}
	if len(deleted) > 0 {
		if err := s.announce(ctx, tx, actor, t, "records.delete", "delete", deleted); err != nil {
			return 0, err
		}
	}
	return len(deleted), nil
}

// CreateTx inserts records inside an existing transaction without the 500-row
// HTTP batch cap. Used by bulk import.
func (s *Service) CreateTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, inputs []api.RecordInput) (int, error) {
	if len(inputs) == 0 {
		return 0, nil
	}
	rows := make([]prepared, len(inputs))
	ids := make([]uuid.UUID, len(inputs))
	seen := make(map[uuid.UUID]bool, len(inputs))
	var memberIDs []uuid.UUID
	var fields []tables.Field
	set := make(map[uuid.UUID]bool)

	for i, input := range inputs {
		values, links, members, err := s.prepare(t, input.Values)
		if err != nil {
			return 0, err
		}
		memberIDs = append(memberIDs, members...)
		for _, f := range t.Fields {
			if _, ok := values[f.ID]; ok {
				continue
			}
			typ := s.mustType(f.Type)
			if typ.ReadOnly() || typ.IsSystem() {
				continue
			}
			if len(f.DefaultValue) > 0 && !fieldtypes.IsNull(f.DefaultValue) {
				canonical, err := typ.ValidateValue(f.Options, f.DefaultValue)
				if err == nil && !fieldtypes.IsNull(canonical) {
					if param, err := typ.Param(f.Options, canonical); err == nil {
						values[f.ID] = param
						if f.Type == fieldtypes.Collaborator && param != nil {
							switch uid := param.(type) {
							case uuid.UUID:
								memberIDs = append(memberIDs, uid)
							case *uuid.UUID:
								if uid != nil {
									memberIDs = append(memberIDs, *uid)
								}
							}
						}
						continue
					}
				}
			}
			if f.Required {
				return 0, kernel.Invalid(fmt.Sprintf("The field \"%s\" is required.", f.Name))
			}
		}
		id := kernel.NewID()
		if input.ID != nil {
			if *input.ID == uuid.Nil {
				return 0, kernel.Invalid("A record id must not be the zero id.")
			}
			id = *input.ID
		}
		if seen[id] {
			return 0, kernel.Invalid("Two records in the request have the same id.")
		}
		seen[id] = true
		rows[i], ids[i] = prepared{id: id, values: values, links: links}, id
		for _, f := range t.Fields {
			if _, ok := values[f.ID]; ok && !set[f.ID] {
				set[f.ID] = true
				fields = append(fields, f)
			}
		}
	}
	if err := s.tables.ValidateMembers(ctx, tx, t.WorkspaceID, memberIDs); err != nil {
		return 0, err
	}
	for start := 0; start < len(rows); start += statementChunk {
		end := min(start+statementChunk, len(rows))
		sql, args := insertStatement(t, fields, rows[start:end], &actor.UserID)
		if _, err := tx.Exec(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...); err != nil {
			if db.IsUniqueViolation(err) {
				return 0, uniqueConflictError(t, err, "A record with this value already exists.")
			}
			return 0, fmt.Errorf("records: import create: %w", err)
		}
	}
	if err := s.writePreparedLinks(ctx, tx, t, rows); err != nil {
		return 0, err
	}
	if err := s.announce(ctx, tx, actor, t, "records.create", "upsert", ids); err != nil {
		return 0, err
	}
	return len(ids), nil
}

// UpdateTx updates records inside an existing transaction without the 500-row
// HTTP batch cap. Used by bulk import upsert.
func (s *Service) UpdateTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, patches []api.RecordPatch) (int, error) {
	if len(patches) == 0 {
		return 0, nil
	}
	var groups []*updateGroup
	byFields := make(map[string]*updateGroup)
	var memberIDs []uuid.UUID
	for _, patch := range patches {
		if len(patch.Values) == 0 {
			continue
		}
		values, links, members, err := s.prepare(t, patch.Values)
		if err != nil {
			return 0, err
		}
		memberIDs = append(memberIDs, members...)
		fieldIDs := make([]uuid.UUID, 0, len(values))
		for id := range values {
			fieldIDs = append(fieldIDs, id)
		}
		sort.Slice(fieldIDs, func(i, j int) bool { return fieldIDs[i].String() < fieldIDs[j].String() })
		key := ""
		for _, id := range fieldIDs {
			key += id.String() + ","
		}
		g, ok := byFields[key]
		if !ok {
			g = &updateGroup{fields: fieldsInOrder(t, fieldIDs)}
			byFields[key] = g
			groups = append(groups, g)
		}
		g.rows = append(g.rows, prepared{id: patch.ID, values: values, links: links})
	}
	if len(groups) == 0 {
		return 0, nil
	}
	if err := s.tables.ValidateMembers(ctx, tx, t.WorkspaceID, memberIDs); err != nil {
		return 0, err
	}

	var updated []uuid.UUID
	var rowsWithLinks []prepared
	for _, g := range groups {
		sql := updateStatement(t, g.fields)
		for _, row := range g.rows {
			args := make([]any, 0, len(g.fields)+2)
			for _, f := range g.fields {
				args = append(args, row.values[f.ID])
			}
			args = append(args, actor.UserID, row.id)
			tag, err := tx.Exec(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
			if err != nil {
				if db.IsUniqueViolation(err) {
					return 0, uniqueConflictError(t, err, "This value must be unique.")
				}
				return 0, fmt.Errorf("records: import update: %w", err)
			}
			if tag.RowsAffected() == 1 {
				updated = append(updated, row.id)
				if len(row.links) > 0 {
					rowsWithLinks = append(rowsWithLinks, row)
				}
			}
		}
	}
	if err := s.writePreparedLinks(ctx, tx, t, rowsWithLinks); err != nil {
		return 0, err
	}
	if len(updated) > 0 {
		if err := s.announce(ctx, tx, actor, t, "records.update", "upsert", updated); err != nil {
			return 0, err
		}
	}
	return len(updated), nil
}
