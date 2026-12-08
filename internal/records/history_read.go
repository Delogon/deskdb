package records

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	kpage "github.com/Delogon/deskdb/internal/kernel/page"
	"github.com/Delogon/deskdb/internal/tables"
)

// Bounds of one page of history.
const (
	defaultHistoryPage = 50
	maxHistoryPage     = 200
)

// History returns a page of a record's history, newest first. It continues
// after the entry the cursor names. Only fields the caller can see appear,
// named as they are called now; a write that changed none of those is left
// out, unless it created, deleted or restored the record.
func (s *Service) History(ctx context.Context, actor auth.Actor, tableID, recordID uuid.UUID, limit int, cursor string) (api.RecordHistoryPage, error) {
	page := api.RecordHistoryPage{Entries: []api.RecordHistoryEntry{}}
	if limit < 0 || limit > maxHistoryPage {
		return page, kernel.Invalid(fmt.Sprintf("Ask for between 1 and %d history entries at once.", maxHistoryPage))
	}
	limit = kpage.Limit(limit, defaultHistoryPage, maxHistoryPage)
	var before *int64
	if cursor != "" {
		n, err := kpage.Decode[int64](cursor)
		if err != nil || n < 1 {
			return page, kernel.Invalid("The cursor is not valid.")
		}
		before = &n
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRead)
		if err != nil {
			return err
		}
		visible := s.visibleFields(t)
		rows, err := tx.Query(ctx, `
			SELECT h.id, h.action, h.source, h.actor_id, u.name, h.changes, h.created_at, h.change_id, ch.record_count
			FROM deskdb.record_history h
			LEFT JOIN deskdb.users u ON u.id = h.actor_id
			LEFT JOIN deskdb.changes ch ON ch.id = h.change_id
			WHERE h.table_id = $1 AND h.record_id = $2 AND ($3::bigint IS NULL OR h.id < $3)
			ORDER BY h.id DESC
			LIMIT $4`, t.ID, recordID, before, limit+1)
		if err != nil {
			return fmt.Errorf("records: history: %w", err)
		}
		r := newHistoryRenderer(t)
		read := 0
		var last int64
		for rows.Next() {
			read++
			if read > limit {
				page.NextCursor = kpage.Encode(last)
				break
			}
			var (
				id                int64
				action, source    string
				actorID           *uuid.UUID
				actorName         *string
				raw               []byte
				at                time.Time
				changes           []historyChange
				visibleChanges    []api.RecordHistoryChange
				keepWithoutChange bool
				changeID          *uuid.UUID
				changeRecords     *int
			)
			if err := rows.Scan(&id, &action, &source, &actorID, &actorName, &raw, &at, &changeID, &changeRecords); err != nil {
				rows.Close()
				return fmt.Errorf("records: history: %w", err)
			}
			last = id
			if err := json.Unmarshal(raw, &changes); err != nil {
				rows.Close()
				return fmt.Errorf("records: history: entry %d: %w", id, err)
			}
			for _, c := range changes {
				f, ok := visible[c.Field]
				if !ok {
					continue
				}
				visibleChanges = append(visibleChanges, r.change(f, c))
			}
			switch action {
			case historyCreate, historyDelete, historyRestore, historyComment:
				keepWithoutChange = true
			}
			if len(visibleChanges) == 0 && !keepWithoutChange {
				continue
			}
			entry := api.RecordHistoryEntry{
				ID: strconv.FormatInt(id, 10), Action: action, Source: source, At: at.UTC(),
				Changes: visibleChanges, ChangeID: changeID,
			}
			if changeRecords != nil {
				entry.ChangeRecords = *changeRecords
			}
			if entry.Changes == nil {
				entry.Changes = []api.RecordHistoryChange{}
			}
			if actorID != nil && actorName != nil {
				entry.Actor = &api.RecordHistoryActor{ID: *actorID, Name: *actorName}
			}
			page.Entries = append(page.Entries, entry)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("records: history: %w", err)
		}
		return r.name(ctx, tx, s, page.Entries)
	})
	return page, err
}

// visibleFields returns the fields of t whose history the caller may see, by
// id: the live fields the caller may see. A field in the trash is hidden with
// it, and so is a field that granular permissions hide from the caller's
// role, and every field computed from one (docs/PERMISSIONS.md). t was
// loaded for the caller, so its Fields are those already; the check against
// its Access stays in case a caller passes an unrestricted table.
func (s *Service) visibleFields(t tables.Table) map[uuid.UUID]tables.Field {
	out := make(map[uuid.UUID]tables.Field, len(t.Fields))
	// A field the caller gets in a reduced form shows its history in that
	// form (M6-A20).
	for _, f := range t.WithReduced().Fields {
		if t.Access.FieldVisible(f.ID) || t.Access.Handling(f.ID) != "" {
			out[f.ID] = f
		}
	}
	return out
}

// historyRenderer turns stored changes into what the API shows, and names
// the linked records and members they list once per page.
type historyRenderer struct {
	t tables.Table
	// links holds the linked record ids to name, by the table they are in.
	links map[uuid.UUID]map[uuid.UUID]bool
	users map[uuid.UUID]bool
}

func newHistoryRenderer(t tables.Table) *historyRenderer {
	return &historyRenderer{t: t, links: map[uuid.UUID]map[uuid.UUID]bool{}, users: map[uuid.UUID]bool{}}
}

// change renders one stored change of the field f.
func (r *historyRenderer) change(f tables.Field, c historyChange) api.RecordHistoryChange {
	return api.RecordHistoryChange{
		FieldID: f.ID, FieldName: f.Name, FieldType: string(c.Type),
		Old: r.value(f, c, c.Old), New: r.value(f, c, c.New),
	}
}

func (r *historyRenderer) value(f tables.Field, c historyChange, raw json.RawMessage) api.RecordHistoryValue {
	if len(raw) == 0 {
		return api.RecordHistoryValue{}
	}
	if reduced, ok := r.t.Access.ReduceJSON(f.ID, raw); ok {
		if len(reduced) == 0 {
			return api.RecordHistoryValue{}
		}
		return api.RecordHistoryValue{Value: reduced}
	}
	out := api.RecordHistoryValue{Value: raw}
	switch c.Type {
	case fieldtypes.SingleSelect, fieldtypes.MultiSelect:
		options := c.Options
		if f.Type == c.Type {
			// An option the entry did not keep, from before options were kept,
			// is looked up among the field's options now.
			options = append(options, namedOptions(f.Options, raw)...)
		}
		for _, id := range stringList(raw) {
			item := api.RecordHistoryItem{ID: id, Label: id}
			for _, o := range options {
				if o.ID == id {
					item.Label, item.Color = o.Name, o.Color
					break
				}
			}
			out.Items = append(out.Items, item)
		}
	case fieldtypes.Link:
		var target uuid.UUID
		if c.Target != nil {
			target = *c.Target
		}
		for _, id := range stringList(raw) {
			out.Items = append(out.Items, api.RecordHistoryItem{ID: id})
			if recordID, err := uuid.Parse(id); err == nil && target != uuid.Nil {
				if r.links[target] == nil {
					r.links[target] = map[uuid.UUID]bool{}
				}
				r.links[target][recordID] = true
			}
		}
	case fieldtypes.Attachment:
		var files []api.Attachment
		_ = json.Unmarshal(raw, &files)
		for _, file := range files {
			out.Items = append(out.Items, api.RecordHistoryItem{ID: file.ID.String(), Label: file.Name})
		}
	case fieldtypes.Collaborator:
		for _, id := range stringList(raw) {
			out.Items = append(out.Items, api.RecordHistoryItem{ID: id})
			if userID, err := uuid.Parse(id); err == nil {
				r.users[userID] = true
			}
		}
	}
	return out
}

// name fills in the labels of linked records and members: a linked record by
// its primary value now, a member by name. What cannot be named, such as a
// record that was deleted since, keeps an empty label.
func (r *historyRenderer) name(ctx context.Context, tx pgx.Tx, s *Service, entries []api.RecordHistoryEntry) error {
	labels := map[string]string{}
	for tableID, ids := range r.links {
		if err := s.linkLabels(ctx, tx, r.t, tableID, ids, labels); err != nil {
			return err
		}
	}
	if len(r.users) > 0 {
		ids := make([]uuid.UUID, 0, len(r.users))
		for id := range r.users {
			ids = append(ids, id)
		}
		rows, err := tx.Query(ctx, `SELECT id, name FROM deskdb.users WHERE id = ANY($1)`, ids)
		if err != nil {
			return fmt.Errorf("records: history: members: %w", err)
		}
		for rows.Next() {
			var id uuid.UUID
			var name string
			if err := rows.Scan(&id, &name); err != nil {
				rows.Close()
				return fmt.Errorf("records: history: members: %w", err)
			}
			labels[id.String()] = name
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("records: history: members: %w", err)
		}
	}
	for i := range entries {
		for j := range entries[i].Changes {
			c := &entries[i].Changes[j]
			if c.FieldType != string(fieldtypes.Link) && c.FieldType != string(fieldtypes.Collaborator) {
				continue
			}
			for _, v := range []*api.RecordHistoryValue{&c.Old, &c.New} {
				for k := range v.Items {
					v.Items[k].Label = labels[v.Items[k].ID]
				}
			}
		}
	}
	return nil
}

// linkLabels names records of the table a link points at by their primary
// value. A table in the trash or of another workspace names nothing, and so
// does one whose table or primary field the caller may not see.
func (s *Service) linkLabels(ctx context.Context, tx pgx.Tx, from tables.Table, tableID uuid.UUID, ids map[uuid.UUID]bool, labels map[string]string) error {
	if !from.Access.TableVisible(tableID) {
		return nil
	}
	target, err := s.tables.LoadWithSchemaLock(ctx, tx, tableID)
	if err != nil || target.WorkspaceID != from.WorkspaceID {
		return nil
	}
	var primary *tables.Field
	for _, f := range dataFields(target.Fields) {
		if f.IsPrimary && from.Access.FieldVisible(f.ID) {
			primary = &f
			break
		}
	}
	if primary == nil {
		return nil
	}
	list := make([]uuid.UUID, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	b := sqlbuilder.New()
	expr, err := fieldExpression(b, target, *primary)
	if err != nil {
		return err
	}
	b.SQL("SELECT ").SQL(column(target, colID)).SQL(", ").SQL(expr).
		SQL(" FROM ").QualIdent(target.SchemaName, target.PhysicalName).
		SQL(" WHERE ").SQL(column(target, colID)).SQL(" = ANY(").Param(list).SQL(")")
	sql, args := b.Build()
	rows, err := tx.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
	if err != nil {
		return fmt.Errorf("records: history: linked records: %w", err)
	}
	defer rows.Close()
	typ := s.mustType(primary.Type)
	for rows.Next() {
		var id uuid.UUID
		var value any
		if err := rows.Scan(&id, &value); err != nil {
			return fmt.Errorf("records: history: linked records: %w", err)
		}
		raw, err := typ.Decode(primary.Options, value)
		if err != nil || fieldtypes.IsNull(raw) {
			continue
		}
		var text string
		if json.Unmarshal(raw, &text) != nil {
			text = string(raw)
		}
		labels[id.String()] = text
	}
	return rows.Err()
}
