package embeddings

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/outbox"
)

// Collect is the outbox consumer (a durable relay handler). It is quick: it
// looks up which of the changed tables have embedding fields and queues jobs
// for those; the provider is called by the jobs, never here, and never by the
// write of a record.
//
//   - records.changed: an update job with the record ids (or "all" when the
//     event lists none).
//   - schema.changed (a table's fields changed) and permissions.changed (a
//     base's rules or personal flags changed): a check of the fields, which
//     drops the vectors of a deleted or converted field and of a personal
//     field the workspace may not send.
func (s *Service) Collect(ctx context.Context, events []outbox.Stored) error {
	type change struct {
		ids []uuid.UUID
		all bool
	}
	changed := map[uuid.UUID]*change{}
	var tableIDs []uuid.UUID
	checkTables, checkBases := map[uuid.UUID]bool{}, map[uuid.UUID]bool{}
	for _, ev := range events {
		switch ev.Name {
		case outbox.EventRecordsChanged:
			var p struct {
				TableID uuid.UUID   `json:"tableId"`
				IDs     []uuid.UUID `json:"ids"`
			}
			if err := json.Unmarshal(ev.Payload, &p); err != nil || p.TableID == uuid.Nil {
				p.TableID = ev.Key
			}
			c := changed[p.TableID]
			if c == nil {
				c = &change{}
				changed[p.TableID] = c
				tableIDs = append(tableIDs, p.TableID)
			}
			if len(p.IDs) == 0 {
				c.all = true
			}
			c.ids = append(c.ids, p.IDs...)
		case outbox.EventSchemaChanged:
			checkTables[ev.Key] = true
			tableIDs = append(tableIDs, ev.Key)
		case outbox.EventPermissionsChanged:
			checkBases[ev.Key] = true
		}
	}
	if len(tableIDs) == 0 && len(checkBases) == 0 {
		return nil
	}
	var bases []uuid.UUID
	for id := range checkBases {
		bases = append(bases, id)
	}
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT table_id, base_id FROM deskdb.embedding_fields WHERE table_id = ANY($1) OR base_id = ANY($2)`, tableIDs, bases)
	if err != nil {
		return fmt.Errorf("embeddings: look for embedding fields: %w", err)
	}
	type tb struct{ table, base uuid.UUID }
	found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (tb, error) {
		var x tb
		err := r.Scan(&x.table, &x.base)
		return x, err
	})
	if err != nil {
		return fmt.Errorf("embeddings: look for embedding fields: %w", err)
	}
	if len(found) == 0 {
		return nil
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		basesQueued := map[uuid.UUID]bool{}
		for _, x := range found {
			if c := changed[x.table]; c != nil {
				args := updateArgs{TableID: x.table, IDs: c.ids, All: c.all}
				if c.all {
					args.IDs = nil
				}
				if _, err := s.update.Enqueue(ctx, tx, args); err != nil {
					return err
				}
			}
			if checkTables[x.table] {
				t := x.table
				if _, err := s.check.Enqueue(ctx, tx, checkArgs{TableID: &t}); err != nil {
					return err
				}
			}
			if checkBases[x.base] && !basesQueued[x.base] {
				basesQueued[x.base] = true
				b := x.base
				if _, err := s.check.Enqueue(ctx, tx, checkArgs{BaseID: &b}); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
