package records

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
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

// Bounds of one writing request.
const (
	maxBatch       = 500
	maxDeleteBatch = 5000
	// statementChunk is the most records in one statement. It keeps a
	// statement's parameter count far below PostgreSQL's limit.
	statementChunk = 100
	// eventIDLimit is the most ids a change event lists. Beyond that the
	// event only says that the table changed.
	eventIDLimit = 1000
	// maxLabel bounds the name of a record in the trash.
	maxLabel = 256
)

// prepared is one record to write: its id and its validated values as
// parameters, by field.
type prepared struct {
	id     uuid.UUID
	values map[uuid.UUID]any
	// links holds the record ids of each link field the row sets, in the order
	// the client wrote them. A link keeps no column, so it is written apart
	// from values, in the same transaction.
	links map[uuid.UUID][]uuid.UUID
	// canonical holds what a new record sets, in canonical JSON, for its
	// history: the values sent, the defaults and the links. Empty values are
	// left out. Updates leave it nil and read their values instead.
	canonical map[uuid.UUID]json.RawMessage
}

// prepare validates the values sent for one record and turns them into
// parameters. A value may only be set on a field the table has, and never on
// a field that is filled in automatically. It also returns any workspace user
// ids referenced by collaborator fields so the caller can batch-check membership.
func (s *Service) prepare(t tables.Table, values map[string]any) (map[uuid.UUID]any, map[uuid.UUID][]uuid.UUID, []uuid.UUID, error) {
	return s.prepareInto(t, values, nil, false)
}

// prepareInto is prepare that also keeps each value in canonical JSON in
// canonical, when that is not nil.
//
// creating is true for the values of a new record: a personal field the
// visitor of a published form may not see can still be set then, and is
// never read back (tables.Access.Creatable). A member or token that may not
// see a personal field in clear may not set it at all (M6-A19, review AS1).
func (s *Service) prepareInto(t tables.Table, values map[string]any, canonicals map[uuid.UUID]json.RawMessage, creating bool) (map[uuid.UUID]any, map[uuid.UUID][]uuid.UUID, []uuid.UUID, error) {
	out := make(map[uuid.UUID]any, len(values))
	links := make(map[uuid.UUID][]uuid.UUID, 2)
	var memberIDs []uuid.UUID
	for key, value := range values {
		id, err := uuid.Parse(key)
		if err != nil {
			return nil, nil, nil, kernel.Invalid("A value is keyed by something that is not a field id.")
		}
		field, ok := t.Field(id)
		creatableOnly := false
		if !ok && creating && t.Access.Creatable(id) {
			field, ok = t.Unrestricted().Field(id)
			creatableOnly = ok
		}
		if !ok && t.Access.PersonalOnlyHidden(id) {
			return nil, nil, nil, personalWriteError(t, id)
		}
		if !ok {
			return nil, nil, nil, kernel.Invalid("A value names a field that the table does not have.")
		}
		typ := s.mustType(field.Type)
		if typ.ReadOnly() {
			return nil, nil, nil, kernel.Invalid(fmt.Sprintf("The field \"%s\" is filled in automatically and cannot be set.", field.Name))
		}
		if !creatableOnly && !t.Access.FieldWritable(field.ID) {
			return nil, nil, nil, authz.FieldReadOnlyForbidden(field.Name)
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, nil, nil, kernel.Invalid("A value of the record could not be read.")
		}
		canonical, err := typ.ValidateValue(field.Options, raw)
		if err != nil {
			return nil, nil, nil, err
		}
		if field.Required && fieldtypes.IsNull(canonical) {
			return nil, nil, nil, kernel.Invalid(fmt.Sprintf("The field \"%s\" is required.", field.Name))
		}
		if canonicals != nil {
			if raw := emptyAsNil(canonical); raw != nil {
				canonicals[field.ID] = raw
			}
		}
		if isLink(field.Type) {
			// The linked records are written to the links table, next to this
			// record and in the same transaction. An empty list clears the
			// field.
			ids, err := linkIDs(canonical)
			if err != nil && !fieldtypes.IsNull(canonical) {
				return nil, nil, nil, err
			}
			links[field.ID] = ids
			continue
		}
		param, err := typ.Param(field.Options, canonical)
		if err != nil {
			return nil, nil, nil, kernel.Invalid(fmt.Sprintf("The value of the field \"%s\" is not valid.", field.Name))
		}
		if field.Type == fieldtypes.Collaborator && param != nil {
			switch uid := param.(type) {
			case uuid.UUID:
				memberIDs = append(memberIDs, uid)
			case *uuid.UUID:
				if uid != nil {
					memberIDs = append(memberIDs, *uid)
				}
			}
		}
		out[field.ID] = param
	}
	return out, links, memberIDs, nil
}

// prepareCreate validates supplied values, fills defaults and checks omitted
// required fields. Links have already been validated by prepare and count as
// supplied values even though they are stored apart from the row.
func (s *Service) prepareCreate(t tables.Table, input map[string]any, canonicals map[uuid.UUID]json.RawMessage) (map[uuid.UUID]any, map[uuid.UUID][]uuid.UUID, []uuid.UUID, error) {
	values, links, memberIDs, err := s.prepareInto(t, input, canonicals, true)
	if err != nil {
		return nil, nil, nil, err
	}
	// Fill defaults for omitted fields, then verify all required fields have a
	// value. A field the member may not see or change still gets its default,
	// but only a field they could fill in is required of them.
	for _, f := range t.Unrestricted().Fields {
		if _, ok := values[f.ID]; ok || len(links[f.ID]) > 0 {
			continue
		}
		typ := s.mustType(f.Type)
		if typ.ReadOnly() || typ.IsSystem() {
			continue
		}
		if timeDefault(t, f, values, canonicals) { // M7-D07: a reading without a time is one of now
			continue
		}
		if len(f.DefaultValue) > 0 && !fieldtypes.IsNull(f.DefaultValue) {
			canonical, err := typ.ValidateValue(f.Options, f.DefaultValue)
			if err == nil && !fieldtypes.IsNull(canonical) {
				if param, err := typ.Param(f.Options, canonical); err == nil {
					values[f.ID] = param
					if canonicals != nil {
						canonicals[f.ID] = canonical
					}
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
		if f.Required && t.Access.FieldWritable(f.ID) {
			return nil, nil, nil, kernel.Invalid(fmt.Sprintf("The field \"%s\" is required.", f.Name))
		}
	}
	return values, links, memberIDs, nil
}

// Get returns one record.
func (s *Service) Get(ctx context.Context, actor auth.Actor, tableID, recordID uuid.UUID) (api.Record, error) {
	var record api.Record
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRead)
		if err != nil {
			return err
		}
		records, err := s.load(ctx, tx, t.WithReduced(), []uuid.UUID{recordID})
		if err != nil {
			return err
		}
		if len(records) == 0 {
			return kernel.NotFound("record")
		}
		record = records[0]
		return nil
	})
	return record, err
}

// load reads records by id and returns them in the order of the ids. Ids of
// records that do not exist are left out.
func (s *Service) load(ctx context.Context, q db.Querier, t tables.Table, ids []uuid.UUID) ([]api.Record, error) {
	return s.loadDerived(ctx, q, t, ids, uuid.Nil)
}

func (s *Service) loadDerived(ctx context.Context, q db.Querier, t tables.Table, ids []uuid.UUID, wanted uuid.UUID) ([]api.Record, error) {
	fields := dataFields(t.Fields)
	collation, err := s.collationFor(ctx, t)
	if err != nil {
		return nil, err
	}
	sql, args, failures, err := loadStatement(t, fields, ids, collation)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("records: load: %w", err)
	}
	defer rows.Close()

	byID := make(map[uuid.UUID]api.Record, len(ids))
	for rows.Next() {
		record, _, err := s.readRow(rows, t, compiled{fields: fields, failures: failures})
		if err != nil {
			return nil, err
		}
		byID[record.ID] = record
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("records: load: %w", err)
	}
	out := make([]api.Record, 0, len(ids))
	for _, id := range ids {
		if record, ok := byID[id]; ok {
			out = append(out, record)
		}
	}
	if err := s.attachLinks(ctx, q, t, out); err != nil {
		return nil, err
	}
	if err := s.attachDerived(ctx, q, t, out, wanted); err != nil {
		return nil, err
	}
	return out, nil
}

// loadStatement is the statement that reads records by id.
func loadStatement(t tables.Table, fields []tables.Field, ids []uuid.UUID, collation string) (string, []any, []tables.Field, error) {
	b := sqlbuilder.New().WithCollation(collation)
	failures, err := selectColumns(b, t, fields)
	if err != nil {
		return "", nil, nil, err
	}
	b.SQL(" FROM ").QualIdent(t.SchemaName, t.PhysicalName).
		SQL(" WHERE ").SQL(column(t, colID)).SQL(" = ANY(").Param(ids).SQL(")")
	b.SQL(idRange(b, t, ids)) // M7-D07: prunes the partitions of a time series
	sql, args := b.Build()
	return sql, args, failures, nil
}

// Create stores records. A client may choose the ids, which lets it show a
// record before the server confirms it.
func (s *Service) Create(ctx context.Context, actor auth.Actor, tableID uuid.UUID, inputs []api.RecordInput) ([]api.Record, error) {
	return s.createRecords(ctx, actor, tableID, inputs, nil, nil)
}

func (s *Service) createRecords(ctx context.Context, actor auth.Actor, tableID uuid.UUID, inputs []api.RecordInput, formID *uuid.UUID, publishedHash []byte) ([]api.Record, error) {
	if n := len(inputs); n == 0 || n > maxBatch {
		return nil, kernel.Invalid(fmt.Sprintf("Create between 1 and %d records in one request.", maxBatch))
	}
	if formID != nil && len(inputs) != 1 {
		return nil, kernel.Invalid("Submit one record at a time through a form.")
	}
	ctx, _ = history.EnsureChange(ctx, history.KindCreate, tableID)
	if publishedHash == nil {
		if err := s.safeguard(ctx, actor, tableID, authz.ActionRecordWrite, len(inputs)); err != nil {
			return nil, err
		}
	}
	var result []api.Record
	// M7-D07: a time series makes the partitions a write needs outside the
	// write's transaction and runs it again (inSeriesTx).
	err := s.inSeriesTx(ctx, func(tx pgx.Tx) error {
		var t tables.Table
		var err error
		if publishedHash != nil {
			var viewID uuid.UUID
			var requireSignIn bool
			err = tx.QueryRow(ctx, `SELECT l.view_id, v.table_id, l.require_sign_in FROM deskdb.form_links l JOIN deskdb.views v ON v.id=l.view_id WHERE l.token_hash=$1 AND v.kind='form' AND v.deleted_at IS NULL AND v.owner_user_id IS NULL AND (l.response_cap IS NULL OR l.response_count < l.response_cap) FOR UPDATE OF l FOR SHARE OF v`, publishedHash).Scan(&viewID, &tableID, &requireSignIn)
			if err == pgx.ErrNoRows {
				return kernel.NotFound("form")
			}
			if err != nil {
				return err
			}
			if requireSignIn && actor.UserID == uuid.Nil {
				return kernel.Unauthorized()
			}
			formID = &viewID
			t, err = s.tables.LoadWithSchemaLock(ctx, tx, tableID)
			if err == nil {
				err = s.tables.CheckWritable(ctx, t)
			}
			if err == nil {
				// A respondent may set only what the Viewer role may see.
				t, err = s.tables.Public(ctx, tx, t)
			}
		} else {
			t, err = s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRecordWrite)
		}
		if err != nil {
			return err
		}
		if formID != nil {
			if s.forms == nil {
				return kernel.NotFound("form")
			}
			values, err := s.forms.ValidateForm(ctx, tx, actor, t, *formID, inputs[0].Values)
			if err != nil {
				return err
			}
			inputs[0].Values = values
		}

		rows := make([]prepared, len(inputs))
		ids := make([]uuid.UUID, len(inputs))
		seen := make(map[uuid.UUID]bool, len(inputs))
		var memberIDs []uuid.UUID
		// The fields any record sets, in the table's order.
		var fields []tables.Field
		set := make(map[uuid.UUID]bool)
		for i, input := range inputs {
			canonical := make(map[uuid.UUID]json.RawMessage, len(input.Values))
			values, links, members, err := s.prepareCreate(t, input.Values, canonical)
			if err != nil {
				return err
			}
			memberIDs = append(memberIDs, members...)
			id := kernel.NewID()
			if input.ID != nil && !t.IsTimeSeries() {
				// The id of a reading is made from its time, whatever the
				// client sent (M7-D07).
				if *input.ID == uuid.Nil {
					return kernel.Invalid("A record id must not be the zero id.")
				}
				id = *input.ID
			}
			if seen[id] {
				return kernel.Invalid("Two records in the request have the same id.")
			}
			seen[id] = true
			rows[i], ids[i] = prepared{id: id, values: values, links: links, canonical: canonical}, id
			for _, f := range t.Unrestricted().Fields {
				if _, ok := values[f.ID]; ok && !set[f.ID] {
					set[f.ID] = true
					fields = append(fields, f)
				}
			}
		}
		if err := s.tables.ValidateMembers(ctx, tx, t.WorkspaceID, memberIDs); err != nil {
			return err
		}
		var from, to time.Time
		var replaced int
		if t.IsTimeSeries() { // M7-D07
			if rows, from, to, err = s.seriesIDs(ctx, t, rows); err != nil {
				return err
			}
			ids = ids[:0]
			for _, row := range rows {
				ids = append(ids, row.id)
			}
			if err := s.checkReferences(ctx, tx, actor, t, rows); err != nil {
				return err
			}
			if err := s.seriesReady(t, from, to); err != nil {
				return err
			}
			if t.Storage.Dedupe {
				if err = lockDedupe(ctx, tx, t); err != nil {
					return err
				}
				if replaced, err = countExistingReadings(ctx, tx, t, ids); err != nil {
					return err
				}
			}
		}

		for start := 0; start < len(rows); start += statementChunk {
			end := min(start+statementChunk, len(rows))
			var by *uuid.UUID
			if actor.UserID != uuid.Nil {
				by = &actor.UserID
			}
			sql, args := insertStatement(t, fields, rows[start:end], by)
			if _, err := tx.Exec(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...); err != nil {
				if db.IsUniqueViolation(err) {
					return uniqueConflictError(t, err, "A record with this id already exists.")
				}
				if need := insertFailed(t, err, from, to); need != nil {
					return need
				}
				return fmt.Errorf("records: create: %w", err)
			}
		}
		if err := s.writePreparedLinks(ctx, tx, t, rows); err != nil {
			return err
		}
		if publishedHash != nil {
			if _, err := tx.Exec(ctx, `UPDATE deskdb.form_links SET response_count=response_count+1 WHERE token_hash=$1`, publishedHash); err != nil {
				return err
			}
		}
		source, written := history.SourceFrom(ctx), ctx
		if formID != nil {
			source, written = history.SourceForm, withForm(ctx, *formID)
		}
		if err := s.recordCreated(written, tx, actor, source, t.Unrestricted(), rows); err != nil {
			return err
		}
		if replaced > 0 && keepsHistory(written, t, source) {
			if err := markOverwrote(ctx, tx, t, replaced, len(rows)); err != nil {
				return err
			}
		}
		if err := s.announceCreated(ctx, tx, actor, t, rows, ids); err != nil {
			return err
		}
		result, err = s.load(ctx, tx, t, ids)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func insertStatement(t tables.Table, fields []tables.Field, rows []prepared, by *uuid.UUID) (string, []any) {
	b := sqlbuilder.New().SQL("INSERT INTO ").QualIdent(t.SchemaName, t.PhysicalName).
		SQL(" (").Ident(colID).SQL(", ").Ident(colCreatedBy).SQL(", ").Ident(colUpdatedBy)
	for _, f := range fields {
		b.SQL(", ").Ident(f.PhysicalName)
	}
	b.SQL(") VALUES ")
	for i, row := range rows {
		if i > 0 {
			b.SQL(", ")
		}
		b.SQL("(").Param(row.id).SQL(", ").Param(by).SQL(", ").Param(by)
		for _, f := range fields {
			b.SQL(", ")
			// A record that does not set the field gets the column's default.
			// It must not get NULL: some columns, such as a multi-select, have
			// a default precisely because they refuse NULL.
			if value, ok := row.values[f.ID]; ok {
				b.Param(value)
			} else {
				b.SQL("DEFAULT")
			}
		}
		b.SQL(")")
	}
	onConflict(b, t, fields) // M7-D07: one record per time and series
	return b.Build()
}

// updateGroup holds the record updates that change the same fields. Sharing
// one statement shape lets the driver reuse its prepared statement.
type updateGroup struct {
	fields []tables.Field
	rows   []prepared
}

// Update changes the given values of records. Records that do not exist are
// left out of the answer.
func (s *Service) Update(ctx context.Context, actor auth.Actor, tableID uuid.UUID, patches []api.RecordPatch) ([]api.Record, error) {
	if n := len(patches); n == 0 || n > maxBatch {
		return nil, kernel.Invalid(fmt.Sprintf("Update between 1 and %d records in one request.", maxBatch))
	}
	ctx, _ = history.EnsureChange(ctx, history.KindUpdate, tableID)
	if err := s.safeguard(ctx, actor, tableID, authz.ActionRecordWrite, len(patches)); err != nil {
		return nil, err
	}
	var result []api.Record
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRecordWrite)
		if err != nil {
			return err
		}

		var groups []*updateGroup
		byFields := make(map[string]*updateGroup)
		seen := make(map[uuid.UUID]bool, len(patches))
		var memberIDs []uuid.UUID
		for _, patch := range patches {
			if len(patch.Values) == 0 {
				return kernel.Invalid("A record update needs at least one value.")
			}
			if seen[patch.ID] {
				return kernel.Invalid("Two updates in the request name the same record.")
			}
			seen[patch.ID] = true
			if err := refuseTimeChange(t, patch.Values); err != nil { // M7-D07
				return err
			}
			values, links, members, err := s.prepare(t, patch.Values)
			if err != nil {
				return err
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
		if err := s.tables.ValidateMembers(ctx, tx, t.WorkspaceID, memberIDs); err != nil {
			return err
		}
		if err := s.checkUpdatedReferences(ctx, tx, actor, t, groups); err != nil { // M7-D07
			return err
		}
		h, err := s.beginUpdateHistory(ctx, tx, t, groups)
		if err != nil {
			return err
		}

		var found []uuid.UUID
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
						return uniqueConflictError(t, err, "This value must be unique.")
					}
					return fmt.Errorf("records: update: %w", err)
				}
				if tag.RowsAffected() == 1 {
					found = append(found, row.id)
					if len(row.links) > 0 {
						rowsWithLinks = append(rowsWithLinks, row)
					}
				}
			}
		}
		if len(found) == 0 {
			return kernel.NotFound("record")
		}
		if err := s.writePreparedLinks(ctx, tx, t, rowsWithLinks); err != nil {
			return err
		}
		if err := h.commit(ctx, tx, actor, history.SourceFrom(ctx), found, historyUpdate); err != nil {
			return err
		}
		if err := s.announce(ctx, tx, actor, t, audit.RecordsUpdate, "upsert", found); err != nil {
			return err
		}
		result, err = s.load(ctx, tx, t, found)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// fieldsInOrder returns the named live fields in the table's display order.
func fieldsInOrder(t tables.Table, ids []uuid.UUID) []tables.Field {
	want := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	out := make([]tables.Field, 0, len(ids))
	for _, f := range t.Fields {
		if want[f.ID] {
			out = append(out, f)
		}
	}
	return out
}

// uniqueConflictError maps a PostgreSQL unique violation to a field-specific
// conflict error when it belongs to one of the table's unique fields.
func uniqueConflictError(t tables.Table, err error, fallback string) error {
	constraint := db.UniqueConstraintName(err)
	if constraint != "" {
		for _, f := range t.Fields {
			if tables.UniqueIndexName(f.ID) == constraint {
				return kernel.Conflict(fmt.Sprintf("The value for \"%s\" must be unique.", f.Name))
			}
		}
	}
	return kernel.Conflict(fallback)
}

// updateStatement builds the UPDATE for a set of fields. Its parameters are
// the new value of each field in order, then the user, then the record id.
func updateStatement(t tables.Table, fields []tables.Field) string {
	b := sqlbuilder.New().SQL("UPDATE ").QualIdent(t.SchemaName, t.PhysicalName).SQL(" SET ")
	for i, f := range fields {
		if i > 0 {
			b.SQL(", ")
		}
		b.Ident(f.PhysicalName).SQL(" = ").Param(nil)
	}
	if len(fields) > 0 {
		b.SQL(", ")
	}
	// A record whose links changed did change, so its actor moves with it.
	b.Ident(colUpdatedBy).SQL(" = ").Param(nil).
		SQL(" WHERE ").SQL(column(t, colID)).SQL(" = ").Param(nil)
	sql, _ := b.Build()
	return sql
}

// announce records the audit event and tells every listener which records
// changed.
func (s *Service) announce(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, action audit.Action, kind string, ids []uuid.UUID) error {
	var actorID *uuid.UUID
	if actor.UserID != uuid.Nil {
		actorID = &actor.UserID
	}
	if err := audit.Add(ctx, tx, audit.Entry{
		WorkspaceID: &t.WorkspaceID, ActorID: actorID, Action: action,
		ObjectType: "table", ObjectID: t.ID.String(),
		IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
		Details: map[string]any{"count": len(ids)},
	}); err != nil {
		return err
	}
	change := outbox.ChangeUpdate
	switch action {
	case "records.create":
		change = outbox.ChangeCreate
	case "records.delete":
		change = outbox.ChangeDelete
	}
	return announceRecordChange(ctx, tx, t, kind, change, ids)
}

// announceRecordChange serves table listeners and readers of linked values.
// change says what happened to the records, for webhooks and automations.
func announceRecordChange(ctx context.Context, tx pgx.Tx, t tables.Table, kind, change string, ids []uuid.UUID) error {
	if len(ids) > eventIDLimit {
		ids = nil
	}
	if err := outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: t.WorkspaceID, Topic: outbox.TopicRecords, Key: t.ID, Name: outbox.EventRecordsChanged,
		Payload: map[string]any{"tableId": t.ID, "kind": kind, "change": change, "ids": ids},
	}); err != nil {
		return err
	}
	return outbox.InvalidateTableData(ctx, tx, t.WorkspaceID, t.BaseID, t.ID)
}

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
	var trashIDs []uuid.UUID
	err := func() error {
		// The trash keeps every value, also those the member may not see, so
		// a restore brings the whole record back. Nothing read here goes back
		// to the member.
		t = t.Unrestricted()
		snapshots, err := s.snapshot(ctx, tx, t, ids)
		if err != nil {
			return err
		}
		if len(snapshots) == 0 {
			return kernel.NotFound("record")
		}
		// The trash keeps the record's links as well, so a restore brings back
		// exactly what the record held.
		records := make([]api.Record, len(snapshots))
		for i := range snapshots {
			records[i] = snapshots[i].record
		}
		if err := s.attachLinks(ctx, tx, t, records); err != nil {
			return err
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
				return fmt.Errorf("records: trash: %w", err)
			}
			found = append(found, snap.record.ID)
			labels = append(labels, clipLabel(snap.label(t)))
			data = append(data, string(raw))
		}

		h, err := s.beginHistory(ctx, tx, t, found, nil)
		if err != nil {
			return err
		}

		// A link to a record that is going away is settled by the field's delete
		// behaviour: cleared, or the delete is refused before anything changes.
		cleared, err := s.clearReferencesTo(ctx, tx, actor, t, found)
		if err != nil {
			return err
		}

		// One statement puts every record in the trash.
		b := sqlbuilder.New().SQL(`
			INSERT INTO deskdb.trash
				(workspace_id, kind, object_id, parent_id, label, snapshot, deleted_by)
			SELECT `).
			Param(t.WorkspaceID).SQL(", 'record', r.id, ").Param(t.ID).
			SQL(", r.label, r.data, ").Param(actor.UserID).
			SQL(" FROM unnest(").Param(found).SQL("::uuid[], ").Param(labels).
			SQL("::text[], ").Param(data).SQL("::jsonb[]) AS r(id, label, data) RETURNING id")
		sql, args := b.Build()
		entries, err := tx.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
		if err != nil {
			return fmt.Errorf("records: trash: %w", err)
		}
		trashIDs, err = pgx.CollectRows(entries, pgx.RowTo[uuid.UUID])
		if err != nil {
			return fmt.Errorf("records: trash IDs: %w", err)
		}

		deleteSQL := sqlbuilder.New().SQL("DELETE FROM ").QualIdent(t.SchemaName, t.PhysicalName).
			SQL(" WHERE ").SQL(column(t, colID)).SQL(" = ANY($1)").Text()
		// The links that start at the deleted records go with them; the trash
		// snapshot above is what a restore puts back.
		if err := dropLinksOf(ctx, tx, t, found); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, deleteSQL, found); err != nil {
			return fmt.Errorf("records: delete: %w", err)
		}
		if err := h.commit(ctx, tx, actor, history.SourceFrom(ctx), found, historyDelete); err != nil {
			return err
		}
		if err := s.announce(ctx, tx, actor, t, audit.RecordsDelete, "delete", found); err != nil {
			return err
		}
		// Records that lost a link changed too, and their viewers must see it.
		return announceLinks(ctx, tx, t.WorkspaceID, cleared)
	}()
	return trashIDs, err
}

func clipLabel(label string) string {
	if len(label) > maxLabel {
		return label[:maxLabel]
	}
	return label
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
		if err := s.series.EnsureTx(ctx, tx, t, at, at); err != nil {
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

// personalWriteError refuses a value for a personal field the requester does
// not see in clear. The field is named only when the requester is shown it in
// a reduced form; a hidden one stays unnamed, as in every other answer.
func personalWriteError(t tables.Table, id uuid.UUID) error {
	name := ""
	if t.Access.Handling(id) != "" {
		if f, ok := t.Unrestricted().Field(id); ok {
			name = f.Name
		}
	}
	return authz.PersonalWriteForbidden(t.Access.PersonalTokenOnly(), name)
}
