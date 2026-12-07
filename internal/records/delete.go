package records

// Deleting records moves them to the trash, each with its values and links,
// so that a restore puts them back exactly as they were.

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/timeseries"
	"github.com/Delogon/deskdb/internal/trash"
)

// snapshot is one record as it was when it was deleted.
type snapshot struct {
	record api.Record
	// raw holds every field's value in canonical JSON.
	raw                  map[uuid.UUID]json.RawMessage
	createdBy, updatedBy *uuid.UUID
}

// snapshotData is the JSON form of a snapshot, as the trash stores it.
type snapshotData struct {
	CreatedAt time.Time      `json:"createdAt"`
	CreatedBy *uuid.UUID     `json:"createdBy"`
	UpdatedAt time.Time      `json:"updatedAt"`
	UpdatedBy *uuid.UUID     `json:"updatedBy"`
	Values    map[string]any `json:"values"`
}

func (snap snapshot) data() snapshotData {
	return snapshotData{
		CreatedAt: snap.record.CreatedAt, CreatedBy: snap.createdBy,
		UpdatedAt: snap.record.UpdatedAt, UpdatedBy: snap.updatedBy,
		Values: snap.record.Values,
	}
}

// label is what the record is called in the trash: the value of its primary
// field, when that is text, or else its id.
func (snap snapshot) label(t tables.Table) string {
	for _, f := range t.Fields {
		if !f.IsPrimary {
			continue
		}
		var label string
		if err := json.Unmarshal(snap.raw[f.ID], &label); err == nil {
			return label
		}
	}
	return snap.record.ID.String()
}

// Delete moves records to the trash. Each one is stored with its values, so
// it can be put back exactly as it was.
func (s *Service) Delete(ctx context.Context, actor auth.Actor, tableID uuid.UUID, ids []uuid.UUID) ([]uuid.UUID, error) {
	if n := len(ids); n == 0 || n > maxDeleteBatch {
		return nil, kernel.Invalid(fmt.Sprintf("Delete between 1 and %d records in one request.", maxDeleteBatch))
	}
	ctx, _ = history.EnsureChange(ctx, history.KindDelete, tableID)
	if err := s.safeguard(ctx, actor, tableID, authz.ActionRecordDelete, len(ids)); err != nil {
		return nil, err
	}
	var trashIDs []uuid.UUID
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRecordDelete)
		if err != nil {
			return err
		}
		trashIDs, err = s.deleteInTx(ctx, tx, actor, t, ids)
		return err
	})
	return trashIDs, err
}

// deleteInTx moves the records to the trash in the transaction of a request
// that holds the table's metadata lock and checked the caller's right to
// delete. It returns the trash entries.
func (s *Service) deleteInTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, ids []uuid.UUID) ([]uuid.UUID, error) {
	t = t.Unrestricted()
	found, trashIDs, cleared, err := s.trashRowsTx(ctx, tx, actor, t, ids)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, kernel.NotFound("record")
	}
	if err := s.announce(ctx, tx, actor, t, audit.RecordsDelete, "delete", found); err != nil {
		return nil, err
	}
	// Records that lost a link changed too, and their viewers must see it.
	if err := announceLinks(ctx, tx, t.WorkspaceID, cleared); err != nil {
		return nil, err
	}
	return trashIDs, nil
}

// trashRowsTx moves the records of t that exist among ids to the trash, with
// every value, and deletes them, in a transaction that holds the table's
// metadata lock. t is the unrestricted table: the trash keeps also the values
// the member may not see, so a restore brings the whole record back, and
// nothing read here goes back to the member. It writes the records' history;
// the audit entry and events are the caller's. It returns the records it
// trashed, their trash entries, and the records of other tables that lost a
// link to them, by table.
func (s *Service) trashRowsTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, ids []uuid.UUID) (found, trashIDs []uuid.UUID, cleared map[uuid.UUID][]uuid.UUID, err error) {
	snapshots, err := s.snapshot(ctx, tx, t, ids)
	if err != nil || len(snapshots) == 0 {
		return nil, nil, nil, err
	}
	// The trash keeps the record's links as well, so a restore brings back
	// exactly what the record held.
	records := make([]api.Record, len(snapshots))
	for i := range snapshots {
		records[i] = snapshots[i].record
	}
	if err := s.attachLinks(ctx, tx, t, records); err != nil {
		return nil, nil, nil, err
	}
	found = make([]uuid.UUID, len(snapshots))
	entries := make([]trash.ManyEntry, len(snapshots))
	for i, snap := range snapshots {
		snap.record = records[i]
		raw, err := json.Marshal(snap.data())
		if err != nil {
			return nil, nil, nil, fmt.Errorf("records: trash: %w", err)
		}
		found[i] = snap.record.ID
		entries[i] = trash.ManyEntry{ObjectID: snap.record.ID, Label: snap.label(t), Data: raw}
	}

	h, err := s.beginHistory(ctx, tx, t, found, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	// A link to a record that is going away is settled by the field's delete
	// behaviour: cleared, or the delete is refused before anything changes.
	if cleared, err = s.clearReferencesTo(ctx, tx, actor, t, found); err != nil {
		return nil, nil, nil, err
	}
	// One statement puts every record in the trash.
	if trashIDs, err = trash.AddMany(ctx, tx, t.WorkspaceID, actor, trash.KindRecord, t.ID, entries); err != nil {
		return nil, nil, nil, err
	}
	// The links that start at the deleted records go with them; the trash
	// snapshot above is what a restore puts back.
	if err := dropLinksOf(ctx, tx, t, found); err != nil {
		return nil, nil, nil, err
	}
	deleteSQL := sqlbuilder.New().SQL("DELETE FROM ").QualIdent(t.SchemaName, t.PhysicalName).
		SQL(" WHERE ").SQL(column(t, colID)).SQL(" = ANY($1)").Text()
	if _, err := tx.Exec(ctx, deleteSQL, found); err != nil {
		return nil, nil, nil, fmt.Errorf("records: delete: %w", err)
	}
	if err := h.commit(ctx, tx, actor, history.SourceFrom(ctx), found, historyDelete); err != nil {
		return nil, nil, nil, err
	}
	return found, trashIDs, cleared, nil
}

// snapshot reads the records to delete and locks their rows until the
// transaction ends, so nobody changes them between the snapshot and the delete.
func (s *Service) snapshot(ctx context.Context, tx pgx.Tx, t tables.Table, ids []uuid.UUID) ([]snapshot, error) {
	fields := dataFields(t.Fields)
	b := sqlbuilder.New().
		SQL("SELECT ").SQL(column(t, colID)).
		SQL(", ").SQL(column(t, colCreatedAt)).SQL(", ").SQL(column(t, colCreatedBy)).
		SQL(", ").SQL(column(t, colUpdatedAt)).SQL(", ").SQL(column(t, colUpdatedBy))
	for _, f := range fields {
		expr, err := fieldExpression(b, t, f)
		if err != nil {
			return nil, err
		}
		b.SQL(", ").SQL(expr)
	}
	b.SQL(" FROM ").QualIdent(t.SchemaName, t.PhysicalName).
		SQL(" WHERE ").SQL(column(t, colID)).SQL(" = ANY(").Param(ids).SQL(")").
		SQL(" ORDER BY ").SQL(column(t, colID)).
		SQL(" FOR UPDATE")

	sql, args := b.Build()
	rows, err := tx.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("records: snapshot: %w", err)
	}
	defer rows.Close()

	var out []snapshot
	for rows.Next() {
		var (
			id                   uuid.UUID
			createdAt, updatedAt time.Time
			createdBy, updatedBy *uuid.UUID
		)
		values := make([]any, len(fields))
		targets := make([]any, len(values))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(append([]any{&id, &createdAt, &createdBy, &updatedAt, &updatedBy}, targets...)...); err != nil {
			return nil, fmt.Errorf("records: snapshot: %w", err)
		}
		record, raw, err := s.decode(t, fields, id, createdAt, createdBy, updatedAt, updatedBy, values)
		if err != nil {
			return nil, err
		}
		out = append(out, snapshot{record: record, raw: raw, createdBy: createdBy, updatedBy: updatedBy})
	}
	return out, rows.Err()
}

// RegisterTrash wires restore and purge of records into the trash service.
// The row left the table when the record was trashed, so purging only drops
// the record's history; dropping the trash entry is what the trash service
// does.
func (s *Service) RegisterTrash(t *trash.Service) {
	t.RegisterKind(trash.KindRecord, trash.Hooks{Restore: s.restore, Purge: s.purge})
}

// restore puts a record back as it was. Fields the table no longer has are
// skipped, and every value is validated again, because a field may have
// changed while the record was in the trash.
func (s *Service) restore(ctx context.Context, tx pgx.Tx, snap trash.Snapshot) error {
	var tableID uuid.UUID
	if snap.ParentID != nil {
		tableID = *snap.ParentID
	}
	ctx, _ = history.EnsureChange(ctx, history.KindRestore, tableID)
	if snap.ParentID == nil {
		return kernel.Invalid("The record cannot be restored: its table is unknown.")
	}
	// The table has to be back first, and so does its base.
	state, err := tables.RestoreStateOf(ctx, tx, *snap.ParentID)
	if err != nil {
		return err
	}
	switch {
	case state.TableGone, state.TableTrashed:
		return kernel.Invalid("Restore the record's table before the record itself.")
	case state.BaseTrashed:
		return kernel.Invalid("Restore the table's base before the record itself.")
	}
	t, err := s.tables.LoadWithSchemaLock(ctx, tx, *snap.ParentID)
	if err != nil {
		return err
	}
	// A table being rewritten (a conversion) takes no record back: it would
	// land in the old physical table only.
	if err := s.tables.CheckWritable(ctx, t); err != nil {
		return err
	}

	// A number in the snapshot stays as it was, digit for digit.
	var data snapshotData
	if err := kernel.Unmarshal(snap.Data, &data); err != nil {
		return fmt.Errorf("records: restore: read snapshot: %w", err)
	}

	if t.IsTimeSeries() && s.series != nil { // M7-D07: the reading's partition, in the restore's transaction
		at := timeseries.TimeOf(snap.ObjectID)
		if err := s.series.EnsureAtTx(ctx, tx, t, []time.Time{at}); err != nil {
			return err
		}
	}
	b := sqlbuilder.New().SQL("INSERT INTO ").QualIdent(t.SchemaName, t.PhysicalName).
		SQL(" (").Ident(colID).SQL(", ").Ident(colCreatedAt).SQL(", ").Ident(colCreatedBy).
		SQL(", ").Ident(colUpdatedAt).SQL(", ").Ident(colUpdatedBy)
	args := []any{snap.ObjectID, data.CreatedAt, data.CreatedBy, data.UpdatedAt, data.UpdatedBy}
	hasIdentity := false

	for _, f := range t.Fields {
		if isSystem(f.Type) || isLink(f.Type) || f.Type == fieldtypes.Formula || f.Type == fieldtypes.Lookup || f.Type == fieldtypes.Rollup {
			continue
		}
		value, ok := data.Values[f.ID.String()]
		if !ok {
			continue
		}
		typ := s.mustType(f.Type)
		raw, err := json.Marshal(value)
		if err != nil {
			return fmt.Errorf("records: restore: %w", err)
		}
		var param any
		if f.Type == fieldtypes.AutoNumber {
			// Identity columns refuse normal writes, so restore passes the
			// original number with OVERRIDING SYSTEM VALUE.
			param, err = typ.SortParam(f.Options, raw)
			if err != nil {
				return kernel.Invalid(fmt.Sprintf(
					"The record cannot be restored: its value for \"%s\" is no longer allowed.", f.Name))
			}
			hasIdentity = true
		} else {
			canonical, err := typ.ValidateValue(f.Options, raw)
			if err != nil {
				return kernel.Invalid(fmt.Sprintf(
					"The record cannot be restored: its value for \"%s\" is no longer allowed.", f.Name))
			}
			param, err = typ.Param(f.Options, canonical)
			if err != nil {
				return fmt.Errorf("records: restore: %w", err)
			}
		}
		b.SQL(", ").Ident(f.PhysicalName)
		args = append(args, param)
	}

	b.SQL(")")
	if hasIdentity {
		b.SQL(" OVERRIDING SYSTEM VALUE")
	}
	b.SQL(" VALUES (").Params(args...).SQL(")")
	sql, _ := b.Build()
	if _, err := tx.Exec(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...); err != nil {
		if db.UniqueConstraintName(err) != "" {
			return uniqueConflictError(t, err, "A record with the same ID already exists.")
		}
		return fmt.Errorf("records: restore: %w", err)
	}
	// The links come back after the record itself, once there is something to
	// link from.
	if err := s.restoreLinks(ctx, tx, t, snap.ObjectID, data.Values); err != nil {
		return err
	}
	actor, _ := auth.ActorFrom(ctx)
	if err := s.recordRestored(ctx, tx, actor, history.SourceFrom(ctx), t, snap.ObjectID); err != nil {
		return err
	}
	return announceRecordChange(ctx, tx, t, "upsert", outbox.ChangeCreate, []uuid.UUID{snap.ObjectID})
}
