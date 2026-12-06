package records

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/history"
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
	ctx, _ = history.EnsureChange(ctx, history.KindDelete, t.ID)
	// The trash keeps every value, also those the member may not see.
	t = t.Unrestricted()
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
		h, err := s.beginHistory(ctx, tx, t, found, nil)
		if err != nil {
			return 0, err
		}
		if _, err := s.clearReferencesTo(ctx, tx, actor, t, found); err != nil {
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
		if err := h.commit(ctx, tx, actor, history.SourceFrom(ctx), found, historyDelete); err != nil {
			return 0, err
		}
		deleted = append(deleted, found...)
	}
	if len(deleted) > 0 {
		if err := s.announce(ctx, tx, actor, t, audit.RecordsDelete, "delete", deleted); err != nil {
			return 0, err
		}
	}
	return len(deleted), nil
}

// CreateTx inserts records inside an existing transaction without the 500-row
// HTTP batch cap. Used by bulk import.
func (s *Service) CreateTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, inputs []api.RecordInput) (int, error) {
	return s.CreateBatchesTx(ctx, tx, actor, []tables.RecordBatch{{Table: t, Inputs: inputs}})
}

// CreateBatchesTx validates and inserts rows for every table before writing
// any links. The caller rolls back tx on error so rows, links and events are
// committed together.
func (s *Service) CreateBatchesTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, batches []tables.RecordBatch) (int, error) {
	var first uuid.UUID
	if len(batches) > 0 {
		first = batches[0].Table.ID
	}
	ctx, _ = history.EnsureChange(ctx, history.KindCreate, first)
	preparedRows := make([][]prepared, len(batches))
	for i, batch := range batches {
		if len(batch.Inputs) == 0 {
			continue
		}
		rows, err := s.insertCreateRowsTx(ctx, tx, actor, batch.Table, batch.Inputs)
		if err != nil {
			return 0, fmt.Errorf("records: import: records of %q: %w", batch.Table.Name, err)
		}
		preparedRows[i] = rows
	}
	total := 0
	for i, rows := range preparedRows {
		if len(rows) == 0 {
			continue
		}
		t := batches[i].Table
		if err := s.writePreparedLinks(ctx, tx, t, rows); err != nil {
			return 0, fmt.Errorf("records: import: links of %q: %w", t.Name, err)
		}
		ids := make([]uuid.UUID, len(rows))
		for j, row := range rows {
			ids[j] = row.id
		}
		if err := s.recordCreated(ctx, tx, actor, history.SourceFrom(ctx), t.Unrestricted(), rows); err != nil {
			return 0, err
		}
		if err := s.announceCreated(ctx, tx, actor, t, rows, ids); err != nil {
			return 0, err
		}
		total += len(rows)
	}
	return total, nil
}

func (s *Service) insertCreateRowsTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, inputs []api.RecordInput) ([]prepared, error) {
	rows := make([]prepared, len(inputs))
	seen := make(map[uuid.UUID]bool, len(inputs))
	var memberIDs []uuid.UUID
	var fields []tables.Field
	set := make(map[uuid.UUID]bool)

	for i, input := range inputs {
		canonical := make(map[uuid.UUID]json.RawMessage, len(input.Values))
		values, links, members, err := s.prepareCreate(t, input.Values, canonical)
		if err != nil {
			return nil, err
		}
		memberIDs = append(memberIDs, members...)
		id := kernel.NewID()
		if input.ID != nil && !t.IsTimeSeries() {
			if *input.ID == uuid.Nil {
				return nil, kernel.Invalid("A record id must not be the zero id.")
			}
			id = *input.ID
		}
		if seen[id] {
			return nil, kernel.Invalid("Two records in the request have the same id.")
		}
		seen[id] = true
		rows[i] = prepared{id: id, values: values, links: links, canonical: canonical}
		for _, f := range t.Unrestricted().Fields {
			if _, ok := values[f.ID]; ok && !set[f.ID] {
				set[f.ID] = true
				fields = append(fields, f)
			}
		}
	}
	if err := s.tables.ValidateMembers(ctx, tx, t.WorkspaceID, memberIDs); err != nil {
		return nil, err
	}
	if t.IsTimeSeries() { // M7-D07: ids from the times, partitions in the caller's transaction
		var from, to time.Time
		var err error
		if rows, from, to, err = s.seriesIDs(ctx, t, rows); err != nil {
			return nil, err
		}
		if err := s.checkReferences(ctx, tx, actor, t, rows); err != nil {
			return nil, err
		}
		if err := s.series.EnsureTx(ctx, tx, t, from, to); err != nil {
			return nil, err
		}
	}
	for start := 0; start < len(rows); start += statementChunk {
		end := min(start+statementChunk, len(rows))
		sql, args := insertStatement(t, fields, rows[start:end], &actor.UserID)
		if _, err := tx.Exec(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...); err != nil {
			if db.IsUniqueViolation(err) {
				return nil, uniqueConflictError(t, err, "A record with this value already exists.")
			}
			return nil, fmt.Errorf("records: import create: %w", err)
		}
	}
	return rows, nil
}

// UpdateTx updates records inside an existing transaction without the 500-row
// HTTP batch cap. Used by bulk import upsert.
func (s *Service) UpdateTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, patches []api.RecordPatch) (int, error) {
	ctx, _ = history.EnsureChange(ctx, history.KindUpdate, t.ID)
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
		if err := refuseTimeChange(t, patch.Values); err != nil { // M7-D07
			return 0, err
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
	h, err := s.beginUpdateHistory(ctx, tx, t, groups)
	if err != nil {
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
	if err := h.commit(ctx, tx, actor, history.SourceFrom(ctx), updated, historyUpdate); err != nil {
		return 0, err
	}
	if len(updated) > 0 {
		if err := s.announce(ctx, tx, actor, t, audit.RecordsUpdate, "upsert", updated); err != nil {
			return 0, err
		}
	}
	return len(updated), nil
}
