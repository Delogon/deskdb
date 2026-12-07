package records

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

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

		rows, replaced, err := s.createRowsTx(ctx, tx, actor, t, inputs, false)
		if err != nil {
			return err
		}
		ids := idsOf(rows)
		if publishedHash != nil {
			if _, err := tx.Exec(ctx, `UPDATE deskdb.form_links SET response_count=response_count+1 WHERE token_hash=$1`, publishedHash); err != nil {
				return err
			}
		}
		source, written := history.SourceFrom(ctx), ctx
		if formID != nil {
			source, written = history.SourceForm, withForm(ctx, *formID)
		}
		if err := s.createdTx(ctx, written, tx, actor, source, t, rows, replaced); err != nil {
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

// createRowsTx is the write of new records, in a transaction that holds the
// table's metadata lock: it validates the inputs, gives the records their
// ids, checks a time series' references and partitions, and inserts the rows.
// It returns the rows written and, on a time series with Dedupe, how many of
// them replaced readings that existed. The links, history and events of the
// rows are createdTx's.
//
// callerTx is true when the transaction is the caller's (an import, a
// template): a time series' missing partitions are then made inside it. A
// request instead finds them missing (needPartitions), and inSeriesTx makes
// them outside the transaction and runs it again.
func (s *Service) createRowsTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, inputs []api.RecordInput, callerTx bool) ([]prepared, int, error) {
	rows := make([]prepared, len(inputs))
	seen := make(map[uuid.UUID]bool, len(inputs))
	var memberIDs []uuid.UUID
	for i, input := range inputs {
		canonical := make(map[uuid.UUID]json.RawMessage, len(input.Values))
		values, links, members, err := s.prepareCreate(t, input.Values, canonical)
		if err != nil {
			return nil, 0, err
		}
		memberIDs = append(memberIDs, members...)
		id := kernel.NewID()
		if input.ID != nil && !t.IsTimeSeries() {
			// The id of a reading is made from its time, whatever the
			// client sent (M7-D07).
			if *input.ID == uuid.Nil {
				return nil, 0, kernel.Invalid("A record id must not be the zero id.")
			}
			id = *input.ID
		}
		if seen[id] {
			return nil, 0, kernel.Invalid("Two records in the request have the same id.")
		}
		seen[id] = true
		rows[i] = prepared{id: id, values: values, links: links, canonical: canonical}
	}
	if err := s.tables.ValidateMembers(ctx, tx, t.WorkspaceID, memberIDs); err != nil {
		return nil, 0, err
	}
	// The fields any record sets, in the table's order; also those of a
	// reading that a later one of the same id replaces (Dedupe).
	fields := setFields(t, rows)
	var replaced int
	if t.IsTimeSeries() { // M7-D07
		var err error
		if rows, _, _, err = s.seriesIDs(ctx, t, rows); err != nil {
			return nil, 0, err
		}
		if err := s.checkReferences(ctx, tx, actor, t, rows); err != nil {
			return nil, 0, err
		}
		if callerTx {
			err = s.series.EnsureAtTx(ctx, tx, t, momentsOf(t, rows))
		} else {
			err = s.seriesReady(t, rows)
		}
		if err != nil {
			return nil, 0, err
		}
		if t.Storage.Dedupe {
			if err := lockDedupe(ctx, tx, t); err != nil {
				return nil, 0, err
			}
			if replaced, err = countExistingReadings(ctx, tx, t, idsOf(rows)); err != nil {
				return nil, 0, err
			}
		}
	}

	var by *uuid.UUID
	if actor.UserID != uuid.Nil {
		by = &actor.UserID
	}
	for start := 0; start < len(rows); start += statementChunk {
		end := min(start+statementChunk, len(rows))
		sql, args := insertStatement(t, fields, rows[start:end], by)
		if _, err := tx.Exec(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...); err != nil {
			if db.IsUniqueViolation(err) {
				if callerTx {
					return nil, 0, uniqueConflictError(t, err, "A record with this value already exists.")
				}
				return nil, 0, uniqueConflictError(t, err, "A record with this id already exists.")
			}
			if need := insertFailed(t, err, rows); need != nil {
				return nil, 0, need
			}
			return nil, 0, fmt.Errorf("records: create: %w", err)
		}
	}
	return rows, replaced, nil
}

// createdTx finishes the write of new records that createRowsTx inserted:
// their links, their history, the mark of a change that replaced readings,
// and the audit entry and events. written is the context the history is
// written with (it names a form, for a form's answer).
func (s *Service) createdTx(ctx, written context.Context, tx pgx.Tx, actor auth.Actor, source history.Source, t tables.Table, rows []prepared, replaced int) error {
	if err := s.writePreparedLinks(ctx, tx, t, rows); err != nil {
		return err
	}
	if err := s.recordCreated(written, tx, actor, source, t.Unrestricted(), rows); err != nil {
		return err
	}
	if replaced > 0 && keepsHistory(written, t, source) {
		if err := markOverwrote(ctx, tx, t, replaced, len(rows)); err != nil {
			return err
		}
	}
	return s.announceCreated(ctx, tx, actor, t, rows, idsOf(rows))
}

// setFields lists the fields that any of the rows sets, in the table's order.
func setFields(t tables.Table, rows []prepared) []tables.Field {
	var out []tables.Field
	for _, f := range t.Unrestricted().Fields {
		for _, row := range rows {
			if _, ok := row.values[f.ID]; ok {
				out = append(out, f)
				break
			}
		}
	}
	return out
}

// idsOf lists the ids of the rows, in their order.
func idsOf(rows []prepared) []uuid.UUID {
	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.id
	}
	return ids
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

		found, err := s.updateRowsTx(ctx, tx, actor, t, patches, true)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return kernel.NotFound("record")
		}
		result, err = s.load(ctx, tx, t, found)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// updateRowsTx is the write of record updates, in a transaction that holds
// the table's metadata lock: it validates the patches, checks a time series'
// references, updates the rows grouped by the fields they change, writes
// their links and history, and announces them. It returns the ids of the
// records that exist.
//
// strict refuses, as a request does, a patch without values and two patches
// of one record; without it (an import, an undo) an empty patch is skipped.
func (s *Service) updateRowsTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, patches []api.RecordPatch, strict bool) ([]uuid.UUID, error) {
	var groups []*updateGroup
	byFields := make(map[string]*updateGroup)
	seen := make(map[uuid.UUID]bool, len(patches))
	var memberIDs []uuid.UUID
	for _, patch := range patches {
		if len(patch.Values) == 0 {
			if strict {
				return nil, kernel.Invalid("A record update needs at least one value.")
			}
			continue
		}
		if strict && seen[patch.ID] {
			return nil, kernel.Invalid("Two updates in the request name the same record.")
		}
		seen[patch.ID] = true
		if err := refuseTimeChange(t, patch.Values); err != nil { // M7-D07
			return nil, err
		}
		values, links, members, err := s.prepare(t, patch.Values)
		if err != nil {
			return nil, err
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
		return nil, nil
	}
	if err := s.tables.ValidateMembers(ctx, tx, t.WorkspaceID, memberIDs); err != nil {
		return nil, err
	}
	if err := s.checkUpdatedReferences(ctx, tx, actor, t, groups); err != nil { // M7-D07
		return nil, err
	}
	h, err := s.beginUpdateHistory(ctx, tx, t, groups)
	if err != nil {
		return nil, err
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
					return nil, uniqueConflictError(t, err, "This value must be unique.")
				}
				return nil, fmt.Errorf("records: update: %w", err)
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
		return nil, nil
	}
	if err := s.writePreparedLinks(ctx, tx, t, rowsWithLinks); err != nil {
		return nil, err
	}
	if err := h.commit(ctx, tx, actor, history.SourceFrom(ctx), found, historyUpdate); err != nil {
		return nil, err
	}
	if err := s.announce(ctx, tx, actor, t, audit.RecordsUpdate, "upsert", found); err != nil {
		return nil, err
	}
	return found, nil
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
