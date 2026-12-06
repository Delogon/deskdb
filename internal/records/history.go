package records

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/trash"
)

// Record history: every write to a record leaves one entry with the before
// and after values of the fields it changed, in the transaction of the write.
//
// A write reads the values it is about to change, makes the change, reads them
// again and stores the difference. Reading is by id and by column, so it costs
// one indexed statement per few thousand records, next to the write itself.

// Actions a history entry can name.
const (
	historyCreate  = "create"
	historyUpdate  = "update"
	historyDelete  = "delete"
	historyRestore = "restore"
	historyLink    = "link"
	historyUnlink  = "unlink"
	// historyComment: someone commented on the record (internal/comments).
	historyComment = "comment"
)

// historyChunk bounds the records one statement of the history reads or
// writes. It keeps a statement's parameters small, whatever an import sends.
const historyChunk = 5000

// historyChange is one field's change, as deskdb.record_history stores it.
// Values are in canonical JSON and absent when the field was empty.
type historyChange struct {
	Field uuid.UUID       `json:"f"`
	Type  fieldtypes.ID   `json:"t"`
	Old   json.RawMessage `json:"o,omitempty"`
	New   json.RawMessage `json:"n,omitempty"`
	// Options are the select options the values name, as they were then, so
	// an option renamed or removed later still reads as it did.
	Options []fieldtypes.SelectOption `json:"opts,omitempty"`
	// Target is the table a link pointed at, so its records can be named even
	// after the field stopped being a link.
	Target *uuid.UUID `json:"tt,omitempty"`
}

// historyEntry is one write to one record.
type historyEntry struct {
	record  uuid.UUID
	action  string
	changes []historyChange
}

// storedValues are the values of records by record id, then by field id, in
// canonical JSON. A record that does not exist has no entry; an empty value
// has no key.
type storedValues map[uuid.UUID]map[uuid.UUID]json.RawMessage

// historyFields returns the fields whose values a record's history follows:
// everything a person or a client sets, files and links included. Computed
// and system fields follow from those, so they are left out.
func (s *Service) historyFields(t tables.Table) []tables.Field {
	out := make([]tables.Field, 0, len(t.Fields))
	for _, f := range t.Fields {
		if isLink(f.Type) || f.Type == fieldtypes.Attachment || !s.mustType(f.Type).ReadOnly() {
			out = append(out, f)
		}
	}
	return out
}

// readStored reads the values of the given fields of records. With lock, the
// rows stay locked until the transaction ends, so the values read are the
// values the write changes.
func (s *Service) readStored(ctx context.Context, q db.Querier, t tables.Table, ids []uuid.UUID, fields []tables.Field, lock bool) (storedValues, error) {
	out := make(storedValues, len(ids))
	var columns, links []tables.Field
	for _, f := range fields {
		if isLink(f.Type) {
			links = append(links, f)
		} else {
			columns = append(columns, f)
		}
	}
	for start := 0; start < len(ids); start += historyChunk {
		chunk := ids[start:min(start+historyChunk, len(ids))]
		if err := s.readStoredColumns(ctx, q, t, chunk, columns, lock, out); err != nil {
			return nil, err
		}
		if err := readStoredLinks(ctx, q, chunk, links, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Service) readStoredColumns(ctx context.Context, q db.Querier, t tables.Table, ids []uuid.UUID, fields []tables.Field, lock bool, out storedValues) error {
	b := sqlbuilder.New().SQL("SELECT ").SQL(column(t, colID))
	for _, f := range fields {
		b.SQL(", ").SQL(column(t, f.PhysicalName))
	}
	b.SQL(" FROM ").QualIdent(t.SchemaName, t.PhysicalName).
		SQL(" WHERE ").SQL(column(t, colID)).SQL(" = ANY(").Param(ids).SQL(")")
	if lock {
		// The same order every time, so two writers lock without a deadlock.
		b.SQL(" ORDER BY ").SQL(column(t, colID)).SQL(" FOR UPDATE")
	}
	sql, args := b.Build()
	rows, err := q.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
	if err != nil {
		return fmt.Errorf("records: history: read values: %w", err)
	}
	defer rows.Close()
	values := make([]any, len(fields))
	targets := make([]any, len(fields)+1)
	var id uuid.UUID
	targets[0] = &id
	for i := range values {
		targets[i+1] = &values[i]
	}
	for rows.Next() {
		clear(values)
		if err := rows.Scan(targets...); err != nil {
			return fmt.Errorf("records: history: read values: %w", err)
		}
		record := make(map[uuid.UUID]json.RawMessage, len(fields))
		for i, f := range fields {
			raw, err := s.mustType(f.Type).Decode(f.Options, values[i])
			if err != nil {
				return fmt.Errorf("records: history: decode %s: %w", f.Name, err)
			}
			if raw = emptyAsNil(raw); raw != nil {
				record[f.ID] = raw
			}
		}
		out[id] = record
	}
	return rows.Err()
}

func readStoredLinks(ctx context.Context, q db.Querier, ids []uuid.UUID, fields []tables.Field, out storedValues) error {
	if len(fields) == 0 {
		return nil
	}
	fieldIDs := make([]uuid.UUID, len(fields))
	for i, f := range fields {
		fieldIDs[i] = f.ID
	}
	rows, err := q.Query(ctx, `
		SELECT field_id, source_record_id, array_agg(target_record_id ORDER BY ordinal)
		FROM deskdb.links
		WHERE field_id = ANY($1) AND source_record_id = ANY($2)
		GROUP BY field_id, source_record_id`, fieldIDs, ids)
	if err != nil {
		return fmt.Errorf("records: history: read links: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var fieldID, recordID uuid.UUID
		var targets []uuid.UUID
		if err := rows.Scan(&fieldID, &recordID, &targets); err != nil {
			return fmt.Errorf("records: history: read links: %w", err)
		}
		record, ok := out[recordID]
		if !ok {
			continue
		}
		raw, err := json.Marshal(targets)
		if err != nil {
			return err
		}
		record[fieldID] = raw
	}
	return rows.Err()
}

// emptyAsNil treats every empty value alike, so clearing a field that held
// an empty list is no change.
func emptyAsNil(raw json.RawMessage) json.RawMessage {
	switch string(raw) {
	case "", "null", "[]", `""`:
		return nil
	}
	return raw
}

// diffValues lists the fields whose value differs between before and after,
// in the order of fields.
func diffValues(fields []tables.Field, before, after map[uuid.UUID]json.RawMessage) []historyChange {
	var out []historyChange
	for _, f := range fields {
		old, now := before[f.ID], after[f.ID]
		if bytes.Equal(old, now) {
			continue
		}
		out = append(out, newHistoryChange(f, old, now))
	}
	return out
}

func newHistoryChange(f tables.Field, old, now json.RawMessage) historyChange {
	c := historyChange{Field: f.ID, Type: f.Type, Old: old, New: now}
	switch f.Type {
	case fieldtypes.SingleSelect, fieldtypes.MultiSelect:
		c.Options = namedOptions(f.Options, old, now)
	case fieldtypes.Link:
		if cfg, err := tables.LinkConfig(f); err == nil {
			target := cfg.TargetTableID
			c.Target = &target
		}
	}
	return c
}

// namedOptions returns the options of a select field that the values name.
func namedOptions(options json.RawMessage, values ...json.RawMessage) []fieldtypes.SelectOption {
	wanted := map[string]bool{}
	for _, raw := range values {
		for _, id := range stringList(raw) {
			wanted[id] = true
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	var all struct {
		Options []fieldtypes.SelectOption `json:"options"`
	}
	_ = json.Unmarshal(options, &all)
	var out []fieldtypes.SelectOption
	for _, o := range all.Options {
		if wanted[o.ID] {
			out = append(out, o)
		}
	}
	return out
}

// stringList reads a value that is one string or a list of strings.
func stringList(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{one}
	}
	var list []string
	_ = json.Unmarshal(raw, &list)
	return list
}

// updateAction names a change: linking or unlinking when only links changed,
// an update otherwise.
func updateAction(changes []historyChange) string {
	added := false
	for _, c := range changes {
		if c.Type != fieldtypes.Link {
			return historyUpdate
		}
		old := stringList(c.Old)
		for _, id := range stringList(c.New) {
			if !slices.Contains(old, id) {
				added = true
			}
		}
	}
	if added {
		return historyLink
	}
	return historyUnlink
}

// recordWrites turns the values before and after a write into history
// entries, one per record that changed, in the order of ids.
func recordWrites(fields []tables.Field, ids []uuid.UUID, before, after storedValues, action string) []historyEntry {
	out := make([]historyEntry, 0, len(ids))
	for _, id := range ids {
		changes := diffValues(fields, before[id], after[id])
		a := action
		if a == historyUpdate {
			if len(changes) == 0 {
				// A write that left every value as it was changed nothing.
				continue
			}
			a = updateAction(changes)
		}
		out = append(out, historyEntry{record: id, action: a, changes: changes})
	}
	return out
}

// writeHistory stores entries for records of one table. COPY keeps a large
// import from paying for a statement per batch of entries.
//
// Every entry carries the id of the change the request makes (M6-A02) and the
// id of the token it was made with; the summary row of the change is written
// in the same transaction.
func (s *Service) writeHistory(ctx context.Context, tx pgx.Tx, actor auth.Actor, source history.Source, workspaceID, tableID uuid.UUID, entries []historyEntry) error {
	if len(entries) == 0 {
		return nil
	}
	// A token's write that came through /mcp says so, whatever the middleware
	// marked it with.
	if source == history.SourceAPI && auth.ChannelFrom(ctx) == auth.ChannelMCP {
		source = history.SourceMCP
	}
	// pgx encodes [16]byte as a uuid directly. A uuid.UUID would take the
	// slower driver.Valuer path for every value of every row.
	var actorID, tokenID any
	if actor.UserID != uuid.Nil {
		actorID = [16]byte(actor.UserID)
	}
	if actor.TokenID != uuid.Nil {
		tokenID = [16]byte(actor.TokenID)
	}
	change, err := s.noteChange(ctx, tx, actor, source, workspaceID, tableID, entries)
	if err != nil {
		return err
	}
	changeID := [16]byte(change)
	if dry := history.DryRunFrom(ctx); dry != nil {
		for _, e := range entries {
			dry.Add(dryEntry{table: tableID, historyEntry: e})
		}
	}
	workspace, table := [16]byte(workspaceID), [16]byte(tableID)
	columns := []string{"workspace_id", "table_id", "record_id", "action", "source", "actor_id", "changes", "change_id", "token_id"}
	var failed error
	var buf []byte
	// M7-D03: the history is partitioned by month; Write makes sure the
	// partition of now exists and tries once more if it was still missing.
	if err := history.For(s.pool).Write(ctx, tx, func(tx pgx.Tx) error {
		rows := pgx.CopyFromSlice(len(entries), func(i int) ([]any, error) {
			e := entries[i]
			var err error
			buf, err = appendChanges(buf[:0], e.changes)
			if err != nil {
				failed = err
				return nil, err
			}
			// COPY has written the row before the next callback, so the buffer
			// is free to be reused.
			return []any{workspace, table, [16]byte(e.record), e.action, string(source), actorID, buf, changeID, tokenID}, nil
		})
		_, err := tx.CopyFrom(ctx, pgx.Identifier{"deskdb", "record_history"}, columns, rows)
		return err
	}); err != nil {
		if failed != nil {
			err = failed
		}
		return fmt.Errorf("records: history: write: %w", err)
	}
	return s.notify(ctx, tx, actor.UserID, source, workspaceID, tableID, entries)
}

// appendChanges appends the JSON list of changes to dst. It writes what
// json.Marshal of the list would, without checking and compacting every value
// again: the values are canonical JSON already, and the database refuses
// anything that is not JSON.
func appendChanges(dst []byte, changes []historyChange) ([]byte, error) {
	dst = append(dst, '[')
	for i, c := range changes {
		if i > 0 {
			dst = append(dst, ',')
		}
		dst = append(dst, `{"f":"`...)
		dst = appendUUID(dst, c.Field)
		dst = append(dst, `","t":`...)
		// Field type ids are plain ASCII names.
		dst = strconv.AppendQuote(dst, string(c.Type))
		if len(c.Old) > 0 {
			dst = append(dst, `,"o":`...)
			dst = append(dst, c.Old...)
		}
		if len(c.New) > 0 {
			dst = append(dst, `,"n":`...)
			dst = append(dst, c.New...)
		}
		if len(c.Options) > 0 {
			opts, err := json.Marshal(c.Options)
			if err != nil {
				return nil, err
			}
			dst = append(dst, `,"opts":`...)
			dst = append(dst, opts...)
		}
		if c.Target != nil {
			dst = append(dst, `,"tt":"`...)
			dst = appendUUID(dst, *c.Target)
			dst = append(dst, '"')
		}
		dst = append(dst, '}')
	}
	return append(dst, ']'), nil
}

const hexDigits = "0123456789abcdef"

func appendUUID(dst []byte, id uuid.UUID) []byte {
	for i, b := range id {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			dst = append(dst, '-')
		}
		dst = append(dst, hexDigits[b>>4], hexDigits[b&15])
	}
	return dst
}

// historyOf is the history of one write to some records of a table: the
// values the write is about to change, read before it changes them.
type historyOf struct {
	s      *Service
	t      tables.Table
	fields []tables.Field
	before storedValues
}

// beginHistory reads, and locks, the values of the given fields of records
// that a write is about to change. A nil fields means every field.
func (s *Service) beginHistory(ctx context.Context, tx pgx.Tx, t tables.Table, ids []uuid.UUID, fields []tables.Field) (*historyOf, error) {
	if fields == nil {
		fields = s.historyFields(t)
	}
	before, err := s.readStored(ctx, tx, t, ids, fields, true)
	if err != nil {
		return nil, err
	}
	return &historyOf{s: s, t: t, fields: fields, before: before}, nil
}

// commit reads the values again after the write and stores one entry for
// each record that changed.
func (h *historyOf) commit(ctx context.Context, tx pgx.Tx, actor auth.Actor, source history.Source, ids []uuid.UUID, action string) error {
	var after storedValues
	if action != historyDelete {
		var err error
		if after, err = h.s.readStored(ctx, tx, h.t, ids, h.fields, false); err != nil {
			return err
		}
	}
	entries := recordWrites(h.fields, ids, h.before, after, action)
	if !keepsHistory(ctx, h.t, source) {
		// M7-D07: history is off for this time series; the write hook
		// still hears of single edits and deletes.
		return h.s.notify(ctx, tx, actor.UserID, source, h.t.WorkspaceID, h.t.ID, entries)
	}
	return h.s.writeHistory(ctx, tx, actor, source, h.t.WorkspaceID, h.t.ID, entries)
}

// recordCreated stores the history of records that were just created, from
// the values they were created with. A new record has nothing to compare
// with, so nothing needs reading back: an import of many rows pays for
// writing its history and no more.
func (s *Service) recordCreated(ctx context.Context, tx pgx.Tx, actor auth.Actor, source history.Source, t tables.Table, rows []prepared) error {
	keep := keepsHistory(ctx, t, source)
	if !keep && isIngest(t, len(rows)) {
		// M7-D07: a batch of readings is one records.ingested event.
		return nil
	}
	fields := s.historyFields(t)
	entries := make([]historyEntry, len(rows))
	for i, row := range rows {
		entries[i] = historyEntry{record: row.id, action: historyCreate, changes: diffValues(fields, nil, row.canonical)}
	}
	if !keep {
		return s.notify(ctx, tx, actor.UserID, source, t.WorkspaceID, t.ID, entries)
	}
	if isIngest(t, len(rows)) {
		ctx = withoutWriteHook(ctx)
	}
	return s.writeHistory(ctx, tx, actor, source, t.WorkspaceID, t.ID, entries)
}

// recordRestored stores the history of a record that came back from the
// trash, with the values it came back with.
func (s *Service) recordRestored(ctx context.Context, tx pgx.Tx, actor auth.Actor, source history.Source, t tables.Table, id uuid.UUID) error {
	h := &historyOf{s: s, t: t, fields: s.historyFields(t)}
	return h.commit(ctx, tx, actor, source, []uuid.UUID{id}, historyRestore)
}

// beginUpdateHistory reads the values that grouped updates are about to
// change.
func (s *Service) beginUpdateHistory(ctx context.Context, tx pgx.Tx, t tables.Table, groups []*updateGroup) (*historyOf, error) {
	var rows []prepared
	for _, g := range groups {
		rows = append(rows, g.rows...)
	}
	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.id
	}
	return s.beginHistory(ctx, tx, t, ids, updateFields(t, rows))
}

// updateFields returns the fields a set of prepared writes sets, links
// included, in the table's order.
func updateFields(t tables.Table, rows []prepared) []tables.Field {
	set := map[uuid.UUID]bool{}
	for _, row := range rows {
		for id := range row.values {
			set[id] = true
		}
		for id := range row.links {
			set[id] = true
		}
	}
	out := make([]tables.Field, 0, len(set))
	for _, f := range t.Fields {
		if set[f.ID] {
			out = append(out, f)
		}
	}
	return out
}

// unlinkHistory stores the history of records that lose links because the
// records they link to are deleted. fields maps each link field that is
// cleared to its table; sources are the records that lose a link.
func (s *Service) unlinkHistory(ctx context.Context, tx pgx.Tx, actor auth.Actor, workspaceID, targetTableID uuid.UUID, fields map[uuid.UUID]uuid.UUID, sources, deleted []uuid.UUID) error {
	if len(fields) == 0 || len(sources) == 0 {
		return nil
	}
	fieldIDs := make([]uuid.UUID, 0, len(fields))
	for id := range fields {
		fieldIDs = append(fieldIDs, id)
	}
	rows, err := tx.Query(ctx, `
		SELECT field_id, source_record_id, array_agg(target_record_id ORDER BY ordinal)
		FROM deskdb.links
		WHERE field_id = ANY($1) AND source_record_id = ANY($2)
		GROUP BY field_id, source_record_id
		HAVING bool_or(target_record_id = ANY($3))
		ORDER BY source_record_id, field_id`, fieldIDs, sources, deleted)
	if err != nil {
		return fmt.Errorf("records: history: read links to deleted records: %w", err)
	}
	gone := make(map[uuid.UUID]bool, len(deleted))
	for _, id := range deleted {
		gone[id] = true
	}
	type key struct{ table, record uuid.UUID }
	var order []key
	entries := map[key]*historyEntry{}
	for rows.Next() {
		var fieldID, recordID uuid.UUID
		var targets []uuid.UUID
		if err := rows.Scan(&fieldID, &recordID, &targets); err != nil {
			rows.Close()
			return fmt.Errorf("records: history: read links to deleted records: %w", err)
		}
		kept := make([]uuid.UUID, 0, len(targets))
		for _, id := range targets {
			if !gone[id] {
				kept = append(kept, id)
			}
		}
		old, _ := json.Marshal(targets)
		var now json.RawMessage
		if len(kept) > 0 {
			now, _ = json.Marshal(kept)
		}
		target := targetTableID
		k := key{table: fields[fieldID], record: recordID}
		e, ok := entries[k]
		if !ok {
			e = &historyEntry{record: recordID, action: historyUnlink}
			entries[k] = e
			order = append(order, k)
		}
		e.changes = append(e.changes, historyChange{Field: fieldID, Type: fieldtypes.Link, Old: old, New: now, Target: &target})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("records: history: read links to deleted records: %w", err)
	}
	byTable := map[uuid.UUID][]historyEntry{}
	var tableOrder []uuid.UUID
	for _, k := range order {
		if _, ok := byTable[k.table]; !ok {
			tableOrder = append(tableOrder, k.table)
		}
		byTable[k.table] = append(byTable[k.table], *entries[k])
	}
	for _, tableID := range tableOrder {
		if err := s.writeHistory(ctx, tx, actor, history.SourceFrom(ctx), workspaceID, tableID, byTable[tableID]); err != nil {
			return err
		}
	}
	return nil
}

// purgeRecordHistory drops the history of a record whose trash entry is
// purged. While the record is in the trash its history stays, so a restore
// brings it back with the record.
func purgeRecordHistory(ctx context.Context, tx pgx.Tx, snap trash.Snapshot) error {
	if snap.ParentID == nil {
		return nil
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM deskdb.record_history WHERE table_id = $1 AND record_id = $2`,
		*snap.ParentID, snap.ObjectID); err != nil {
		return fmt.Errorf("records: purge history: %w", err)
	}
	return nil
}
