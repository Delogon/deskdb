package records

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// diffSource is one history entry to show as a diff: what a dry run computed,
// or what a change wrote.
type diffSource struct {
	table, record uuid.UUID
	action        string
	changes       []historyChange
}

// renderDiffs turns history entries into what the API shows, for a caller who
// reads the entries' tables: only the fields the caller can see, named as they
// are now, with the linked records and members named. An entry of a table the
// caller may not read is left out (its slot in the answer is nil).
func (s *Service) renderDiffs(ctx context.Context, tx pgx.Tx, actor auth.Actor, items []diffSource) ([]*api.ChangeDiff, error) {
	out := make([]*api.ChangeDiff, len(items))
	byTable := map[uuid.UUID][]int{}
	var order []uuid.UUID
	for i, it := range items {
		if _, ok := byTable[it.table]; !ok {
			order = append(order, it.table)
		}
		byTable[it.table] = append(byTable[it.table], i)
	}
	for _, tableID := range order {
		t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRead)
		if err != nil {
			if kernel.AsNotFound(err) || kernel.AsForbidden(err) {
				continue
			}
			return nil, err
		}
		visible := s.visibleFields(t)
		r := newHistoryRenderer(t)
		idx := byTable[tableID]
		entries := make([]api.RecordHistoryEntry, len(idx))
		for k, i := range idx {
			it := items[i]
			var shown []api.RecordHistoryChange
			for _, c := range it.changes {
				if f, ok := visible[c.Field]; ok {
					shown = append(shown, r.change(f, c))
				}
			}
			if shown == nil {
				shown = []api.RecordHistoryChange{}
			}
			entries[k] = api.RecordHistoryEntry{Action: it.action, Changes: shown}
		}
		if err := r.name(ctx, tx, s, entries); err != nil {
			return nil, err
		}
		labels := s.recordLabels(ctx, tx, t, items, idx)
		for k, i := range idx {
			it := items[i]
			out[i] = &api.ChangeDiff{
				RecordID: it.record, TableID: tableID, TableName: t.Name,
				Label: labels[it.record], Action: it.action, Changes: entries[k].Changes,
			}
		}
	}
	return out, nil
}

// recordLabels names the records of a table by their primary value: as it is
// now when the record exists, else as the entry says it was (a deleted record)
// or became (a created one, when a dry run rolled it back).
func (s *Service) recordLabels(ctx context.Context, tx pgx.Tx, t tables.Table, items []diffSource, idx []int) map[uuid.UUID]string {
	ids := make(map[uuid.UUID]bool, len(idx))
	for _, i := range idx {
		ids[items[i].record] = true
	}
	now := map[string]string{}
	_ = s.linkLabels(ctx, tx, t, t.ID, ids, now)
	out := make(map[uuid.UUID]string, len(idx))
	var primary uuid.UUID
	for _, f := range dataFields(t.Fields) {
		if f.IsPrimary && t.Access.FieldVisible(f.ID) {
			primary = f.ID
		}
	}
	for _, i := range idx {
		it := items[i]
		if label, ok := now[it.record.String()]; ok && label != "" {
			out[it.record] = label
			continue
		}
		for _, c := range it.changes {
			if c.Field != primary {
				continue
			}
			raw := c.New
			if it.action == historyDelete {
				raw = c.Old
			}
			var text string
			if json.Unmarshal(raw, &text) == nil && text != "" {
				out[it.record] = text
			} else if len(raw) > 0 && c.Type != fieldtypes.Link {
				out[it.record] = string(raw)
			}
		}
	}
	return out
}
