package records

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/history"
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
	cleared := map[uuid.UUID][]uuid.UUID{}
	for start := 0; start < len(allIDs); start += maxDeleteBatch {
		found, _, lost, err := s.trashRowsTx(ctx, tx, actor, t, allIDs[start:min(start+maxDeleteBatch, len(allIDs))])
		if err != nil {
			return 0, err
		}
		deleted = append(deleted, found...)
		for tableID, ids := range lost {
			cleared[tableID] = append(cleared[tableID], ids...)
		}
	}
	if len(deleted) > 0 {
		if err := s.announce(ctx, tx, actor, t, audit.RecordsDelete, "delete", deleted); err != nil {
			return 0, err
		}
	}
	// Records that lost a link changed too, and their viewers must see it.
	if err := announceLinks(ctx, tx, t.WorkspaceID, cleared); err != nil {
		return 0, err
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
	type written struct {
		rows     []prepared
		replaced int
	}
	done := make([]written, len(batches))
	for i, batch := range batches {
		if len(batch.Inputs) == 0 {
			continue
		}
		rows, replaced, err := s.createRowsTx(ctx, tx, actor, batch.Table, batch.Inputs, true)
		if err != nil {
			return 0, fmt.Errorf("records: import: records of %q: %w", batch.Table.Name, err)
		}
		done[i] = written{rows, replaced}
	}
	total := 0
	for i, w := range done {
		if len(w.rows) == 0 {
			continue
		}
		t := batches[i].Table
		if err := s.createdTx(ctx, ctx, tx, actor, history.SourceFrom(ctx), t, w.rows, w.replaced); err != nil {
			return 0, fmt.Errorf("records: import: records of %q: %w", t.Name, err)
		}
		total += len(w.rows)
	}
	return total, nil
}

// UpdateTx updates records inside an existing transaction without the 500-row
// HTTP batch cap. Used by bulk import upsert and by undo.
func (s *Service) UpdateTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, patches []api.RecordPatch) (int, error) {
	ctx, _ = history.EnsureChange(ctx, history.KindUpdate, t.ID)
	updated, err := s.updateRowsTx(ctx, tx, actor, t, patches, false)
	return len(updated), err
}
