package records

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// recKey names a record of a table.
type recKey struct{ table, record uuid.UUID }

// fieldNet is what a change did to one field of one record in the end: the
// value before the first write and the value after the last.
type fieldNet struct {
	change   historyChange
	old, new json.RawMessage
}

// recNet is what a change did to one record in the end.
type recNet struct {
	key                     recKey
	firstAction, lastAction string
	lastID                  int64
	fields                  map[uuid.UUID]*fieldNet
	order                   []uuid.UUID
}

func (n *recNet) existedBefore() bool {
	return n.firstAction != historyCreate && n.firstAction != historyRestore
}

func (n *recNet) existsAfter() bool { return n.lastAction != historyDelete }

// changes returns the net field changes of the record as history changes.
func (n *recNet) changes() []historyChange {
	out := make([]historyChange, 0, len(n.order))
	for _, id := range n.order {
		f := n.fields[id]
		c := f.change
		c.Old, c.New = f.old, f.new
		out = append(out, c)
	}
	return out
}

// undoPlan is what an undo does, record by record.
type undoPlan struct {
	tables     map[uuid.UUID]tables.Table
	tableOrder []uuid.UUID
	trash      map[uuid.UUID][]*recNet
	restore    map[uuid.UUID][]*recNet
	write      map[uuid.UUID][]*recNet
	conflicts  []api.UndoConflict
	// conflicted lists the nets that have a conflict, for their labels.
	conflicted map[recKey]*recNet
}

// readNets reads the history entries of a change and folds them into what the
// change did to each record.
func (s *Service) readNets(ctx context.Context, tx pgx.Tx, changeID uuid.UUID) ([]*recNet, int, error) {
	// M7-D13: a batch of readings kept only its ids.
	if nets, ok, err := s.ingestNets(ctx, tx, changeID); err != nil || ok {
		return nets, len(nets), err
	}
	var out []*recNet
	entries := 0
	byKey := map[recKey]*recNet{}
	var after int64
	for {
		rows, err := tx.Query(ctx, `
			SELECT id, table_id, record_id, action, changes FROM deskdb.record_history
			WHERE change_id = $1 AND id > $2 ORDER BY id LIMIT $3`, changeID, after, undoPage)
		if err != nil {
			return nil, 0, fmt.Errorf("records: undo: read history: %w", err)
		}
		n := 0
		for rows.Next() {
			var id int64
			var key recKey
			var action string
			var raw []byte
			if err := rows.Scan(&id, &key.table, &key.record, &action, &raw); err != nil {
				rows.Close()
				return nil, 0, fmt.Errorf("records: undo: read history: %w", err)
			}
			var changes []historyChange
			if err := json.Unmarshal(raw, &changes); err != nil {
				rows.Close()
				return nil, 0, fmt.Errorf("records: undo: history entry %d: %w", id, err)
			}
			n++
			entries++
			after = id
			net, ok := byKey[key]
			if !ok {
				net = &recNet{key: key, firstAction: action, fields: map[uuid.UUID]*fieldNet{}}
				byKey[key] = net
				out = append(out, net)
			}
			net.lastAction, net.lastID = action, id
			for _, c := range changes {
				f, ok := net.fields[c.Field]
				if !ok {
					f = &fieldNet{old: c.Old}
					net.fields[c.Field] = f
					net.order = append(net.order, c.Field)
				}
				f.change, f.new = c, c.New
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, 0, fmt.Errorf("records: undo: read history: %w", err)
		}
		if n < undoPage {
			return out, entries, nil
		}
	}
}

// chainOf returns the change and the changes that undid it, redid it and so on:
// their history entries are not conflicts for an undo of the change.
func chainOf(ctx context.Context, tx pgx.Tx, changeID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `
		WITH RECURSIVE chain(id) AS (
			SELECT $1::uuid
			UNION
			SELECT c.id FROM deskdb.changes c JOIN chain ON c.undo_of = chain.id)
		SELECT id FROM chain`, changeID)
	if err != nil {
		return nil, fmt.Errorf("records: undo: chain: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// planUndo decides, for every record the change touched, what undoing it does
// or why it cannot be done.
func (s *Service) planUndo(ctx context.Context, tx pgx.Tx, actor auth.Actor, caller baseCaller, changeID uuid.UUID, partial bool, recordCount int) (*undoPlan, error) {
	nets, entries, err := s.readNets(ctx, tx, changeID)
	if err != nil {
		return nil, err
	}
	// Entries that are gone were pruned with the retention, or went with a
	// record purged from the trash. What is left can be undone only on request.
	if entries < recordCount && !partial {
		return nil, kernel.Conflict(fmt.Sprintf(
			"The history of %d of the %d records of this change is gone (older than the retention, or purged from the trash). Undo the rest with partial.",
			recordCount-entries, recordCount))
	}
	chain, err := chainOf(ctx, tx, changeID)
	if err != nil {
		return nil, err
	}
	plan := &undoPlan{
		tables: map[uuid.UUID]tables.Table{}, conflicted: map[recKey]*recNet{},
		trash: map[uuid.UUID][]*recNet{}, restore: map[uuid.UUID][]*recNet{}, write: map[uuid.UUID][]*recNet{},
	}
	byTable := map[uuid.UUID][]*recNet{}
	for _, n := range nets {
		if _, ok := byTable[n.key.table]; !ok {
			plan.tableOrder = append(plan.tableOrder, n.key.table)
		}
		byTable[n.key.table] = append(byTable[n.key.table], n)
	}
	deleteErr := caller.m.Allow(ctx, authz.ActionRecordDelete)
	if deleteErr != nil && actor.ViaToken() && caller.m.Can(authz.ActionRecordDelete) {
		// A token undoes only its own changes (undoVerdict). Taking back the
		// records its own change created, which nobody changed since, needs
		// no capability to delete: every change of an agent can be undone.
		deleteErr = nil
	}
	for _, tableID := range plan.tableOrder {
		group := byTable[tableID]
		conflict := func(n *recNet, reason, field string) {
			plan.conflicts = append(plan.conflicts, api.UndoConflict{
				RecordID: n.key.record, TableID: tableID, Reason: reason, FieldName: field,
			})
			plan.conflicted[n.key] = n
		}
		t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRecordWrite)
		if err != nil {
			if kernel.AsNotFound(err) || kernel.AsForbidden(err) {
				for _, n := range group {
					conflict(n, "The table of this record is gone or not available to you.", "")
				}
				continue
			}
			return nil, err
		}
		plan.tables[tableID] = t
		for start := 0; start < len(group); start += undoChunk {
			chunk := group[start:min(start+undoChunk, len(group))]
			if err := s.planChunk(ctx, tx, plan, t, chunk, chain, deleteErr, conflict); err != nil {
				return nil, err
			}
		}
	}
	return plan, nil
}

// planChunk plans the records of one table that a change touched.
func (s *Service) planChunk(ctx context.Context, tx pgx.Tx, plan *undoPlan, t tables.Table, chunk []*recNet, chain []uuid.UUID, deleteErr error, conflict func(*recNet, string, string)) error {
	ids := make([]uuid.UUID, len(chunk))
	var lowest int64
	for i, n := range chunk {
		ids[i] = n.key.record
		if i == 0 || n.lastID < lowest {
			lowest = n.lastID
		}
	}
	// What was written to these records after the change, by someone else.
	later := map[uuid.UUID][]historyEntry{}
	rows, err := tx.Query(ctx, `
		SELECT id, record_id, action, changes FROM deskdb.record_history
		WHERE table_id = $1 AND record_id = ANY($2) AND id > $3 AND action <> 'comment'
		  AND (change_id IS NULL OR change_id <> ALL($4))
		ORDER BY id`, t.ID, ids, lowest, chain)
	if err != nil {
		return fmt.Errorf("records: undo: later history: %w", err)
	}
	lastOf := map[uuid.UUID]int64{}
	for _, n := range chunk {
		lastOf[n.key.record] = n.lastID
	}
	for rows.Next() {
		var id int64
		var record uuid.UUID
		var action string
		var raw []byte
		if err := rows.Scan(&id, &record, &action, &raw); err != nil {
			rows.Close()
			return fmt.Errorf("records: undo: later history: %w", err)
		}
		if id <= lastOf[record] {
			continue
		}
		e := historyEntry{record: record, action: action}
		if err := json.Unmarshal(raw, &e.changes); err != nil {
			rows.Close()
			return fmt.Errorf("records: undo: later history entry %d: %w", id, err)
		}
		later[record] = append(later[record], e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("records: undo: later history: %w", err)
	}

	// The records that exist now, and for those a change writes back, the
	// values they have.
	missing, err := s.missingRecords(ctx, tx, t, ids)
	if err != nil {
		return err
	}
	gone := map[uuid.UUID]bool{}
	for _, id := range missing {
		gone[id] = true
	}
	var writers []*recNet
	for _, n := range chunk {
		switch {
		case !n.existedBefore() && !n.existsAfter():
			// Created and deleted again in the same change: nothing to undo.
		case !n.existedBefore():
			switch {
			case deleteErr != nil:
				conflict(n, "Your role does not allow deleting records, which undoing a create does.", "")
			case gone[n.key.record]:
				conflict(n, "The record no longer exists.", "")
			case len(later[n.key.record]) > 0:
				conflict(n, "The record was changed again after this change.", laterField(t, later[n.key.record]))
			default:
				plan.trash[t.ID] = append(plan.trash[t.ID], n)
			}
		case !n.existsAfter():
			switch {
			case !gone[n.key.record]:
				conflict(n, "The record exists again.", "")
			case len(later[n.key.record]) > 0:
				conflict(n, "The record was changed again after this change.", laterField(t, later[n.key.record]))
			default:
				plan.restore[t.ID] = append(plan.restore[t.ID], n)
			}
		default:
			if len(n.fields) == 0 {
				continue
			}
			if gone[n.key.record] {
				conflict(n, "The record no longer exists.", "")
				continue
			}
			if name := touchedLater(t, n, later[n.key.record]); name != "" {
				conflict(n, "The field was changed again after this change.", name)
				continue
			}
			writers = append(writers, n)
		}
	}
	if len(writers) > 0 {
		if err := s.planWrites(ctx, tx, plan, t, writers, conflict); err != nil {
			return err
		}
	}
	// A record to restore must still have its trash entry.
	if restoring := plan.restore[t.ID]; len(restoring) > 0 {
		have, err := trashedRecords(ctx, tx, t.ID, recordIDs(restoring))
		if err != nil {
			return err
		}
		kept := restoring[:0]
		for _, n := range restoring {
			if have[n.key.record] {
				kept = append(kept, n)
				continue
			}
			conflict(n, "The record is no longer in the trash.", "")
		}
		plan.restore[t.ID] = kept
	}
	return nil
}

func recordIDs(nets []*recNet) []uuid.UUID {
	out := make([]uuid.UUID, len(nets))
	for i, n := range nets {
		out[i] = n.key.record
	}
	return out
}

// trashedRecords tells which of the records are in the trash, as records of
// the table.
func trashedRecords(ctx context.Context, tx pgx.Tx, tableID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
	rows, err := tx.Query(ctx, `
		SELECT object_id FROM deskdb.trash WHERE kind = 'record' AND parent_id = $1 AND object_id = ANY($2)`, tableID, ids)
	if err != nil {
		return nil, fmt.Errorf("records: undo: read the trash: %w", err)
	}
	present, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("records: undo: read the trash: %w", err)
	}
	out := make(map[uuid.UUID]bool, len(present))
	for _, id := range present {
		out[id] = true
	}
	return out, nil
}

// hiddenFieldName is what a conflict says instead of the name of a field the
// requester may not see: the name of a hidden field is hidden too.
const hiddenFieldName = "a field you may not see"

// conflictFieldName names a field for the conflict list, as t (the table as
// the requester sees it) allows.
func conflictFieldName(t tables.Table, id uuid.UUID) (string, bool) {
	f, ok := t.Unrestricted().Field(id)
	if !ok {
		return "", false
	}
	if !t.Access.FieldVisible(id) {
		return hiddenFieldName, true
	}
	return f.Name, true
}

// laterField names a field a later entry changed, for the conflict list.
func laterField(t tables.Table, entries []historyEntry) string {
	for _, e := range entries {
		for _, c := range e.changes {
			if name, ok := conflictFieldName(t, c.Field); ok {
				return name
			}
		}
	}
	return ""
}

// touchedLater returns the name of a field of the net that a later entry
// changed, or "".
func touchedLater(t tables.Table, n *recNet, entries []historyEntry) string {
	for _, e := range entries {
		for _, c := range e.changes {
			if _, ok := n.fields[c.Field]; !ok {
				continue
			}
			if name, ok := conflictFieldName(t, c.Field); ok {
				return name
			}
			return c.Field.String()
		}
	}
	return ""
}

// planWrites checks the records whose fields an undo writes back: the field
// still has the value the change wrote, the caller may write it, the value is
// still valid.
func (s *Service) planWrites(ctx context.Context, tx pgx.Tx, plan *undoPlan, t tables.Table, nets []*recNet, conflict func(*recNet, string, string)) error {
	all := t.Unrestricted()
	set := map[uuid.UUID]bool{}
	var fields []tables.Field
	for _, n := range nets {
		for id := range n.fields {
			if f, ok := all.Field(id); ok && !set[id] {
				set[id] = true
				fields = append(fields, f)
			}
		}
	}
	current, err := s.readStored(ctx, tx, all, recordIDs(nets), fields, true)
	if err != nil {
		return err
	}
	for _, n := range nets {
		bad := false
		values := make(map[string]any, len(n.fields))
		for _, id := range n.order {
			fn := n.fields[id]
			f, ok := all.Field(id)
			switch {
			case !ok:
				conflict(n, "The field was deleted since.", id.String())
			case f.Type != fn.change.Type:
				conflict(n, "The type of the field changed since.", f.Name)
			case f.Type == fieldtypes.Attachment:
				conflict(n, "Changes to files cannot be undone.", f.Name)
			case !t.Access.FieldVisible(f.ID):
				// Not named: a hidden field's name is hidden too.
				conflict(n, "You may not see or change this field.", hiddenFieldName)
			case !t.Access.FieldWritable(f.ID):
				conflict(n, "You may not change this field.", f.Name)
			case !sameJSON(emptyAsNil(current[n.key.record][id]), emptyAsNil(fn.new)):
				conflict(n, "The field has another value now.", f.Name)
			default:
				if len(fn.old) == 0 {
					values[id.String()] = nil
				} else {
					values[id.String()] = json.RawMessage(fn.old)
				}
				continue
			}
			bad = true
			break
		}
		if bad {
			continue
		}
		// The old values must be valid today: an option may be gone, a
		// required field must not be emptied.
		if _, _, _, err := s.prepare(t, values); err != nil {
			var reason string
			var invalid *kernel.InvalidError
			var forbidden *kernel.ForbiddenError
			switch {
			case errors.As(err, &invalid):
				reason = invalid.Reason
			case errors.As(err, &forbidden):
				reason = forbidden.Reason
			default:
				return err
			}
			conflict(n, reason, "")
			continue
		}
		plan.write[t.ID] = append(plan.write[t.ID], n)
	}
	return nil
}

// patchOf builds the update that writes the old values back.
func patchOf(n *recNet) api.RecordPatch {
	values := make(map[string]any, len(n.fields))
	for _, id := range n.order {
		fn := n.fields[id]
		if len(fn.old) == 0 {
			values[id.String()] = nil
		} else {
			values[id.String()] = json.RawMessage(fn.old)
		}
	}
	return api.RecordPatch{ID: n.key.record, Values: values}
}
