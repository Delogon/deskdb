package tables

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/naming"
	"github.com/Delogon/deskdb/internal/outbox"
)

// AttachmentCopier gives a duplicated table its own copies of the files in its
// attachment fields.
//
// A copy must own its files. Removing a file from a record deletes the stored
// blob, so a file shared between the original and its copy would vanish from
// one of them. Copying the blobs keeps both sides independent.
type AttachmentCopier interface {
	// CopyFiles stores a copy of each file and returns its metadata under a
	// new attachment id. When it cannot copy every file it removes what it
	// stored and reports the error.
	CopyFiles(ctx context.Context, workspaceID uuid.UUID, files []api.Attachment) ([]api.Attachment, error)
	// DiscardFiles removes copies that no record will end up referencing,
	// after the transaction that made them failed.
	DiscardFiles(ctx context.Context, workspaceID uuid.UUID, files []api.Attachment)
	// CheckCopy refuses copies of bytes in total when they would take the
	// workspace past its attachment limit. The duplicate asks once for every
	// file it is about to copy, before it copies any.
	CheckCopy(ctx context.Context, workspaceID uuid.UUID, bytes int64) error
}

// SetAttachmentCopier wires the attachments module. Without it a table whose
// records hold files cannot be duplicated with its records.
func (s *Service) SetAttachmentCopier(copier AttachmentCopier) { s.attachments = copier }

// Sizer is the estimate of a table's records and its size class: the table
// health service (tablehealth.Sizer), the one place that decides "large".
type Sizer interface {
	RowEstimate(ctx context.Context, t Table) (rows int64, class kernel.SizeClass)
}

// SetSizer wires the size class: Duplicate refuses to copy the records of a
// large table.
func (s *Service) SetSizer(sizer Sizer) { s.sizer = sizer }

// isLarge says whether the table is large; without a sizer none is.
func (s *Service) isLarge(ctx context.Context, t Table) bool {
	if s.sizer == nil {
		return false
	}
	_, class := s.sizer.RowEstimate(ctx, t)
	return class == kernel.SizeLarge
}

// DuplicateOptions says how to copy a table.
type DuplicateOptions struct {
	// Name is what the copy is called. An empty name copies the source name
	// with " copy" appended, and a number when that name is taken.
	Name string
	// IncludeRecords copies the records as well. Without it the copy has the
	// same structure and views and no records.
	IncludeRecords bool
}

// Duplicate copies a table into the same base: its fields, its views, and
// optionally its records.
//
// It all happens in one transaction: the copy either exists completely or not
// at all, and a failure halfway leaves neither a table, nor fields, nor views,
// nor rows behind. Every identifier of the copy is new, and each view
// configuration and each field's options are remapped to the copied fields
// through a CopyIDs, so sorts, filters, cover fields and form settings keep
// pointing at the right field, and so will the references a lookup, rollup or
// formula field adds to its options later.
//
// A copied record keeps what its source row holds: the user's values, and the
// time and the user of its creation and its last change. An auto-number is
// handed out afresh by the copy's own sequence. Its links come along: a link
// to the table's own records names the copies of the records it named, and a
// link to another table of the base goes on naming the same records.
//
// Attachment files live outside the database. They are copied during the
// transaction and removed again when it fails, so a copy never shares a file
// with its source.
func (s *Service) Duplicate(ctx context.Context, actor auth.Actor, sourceID uuid.UUID, options DuplicateOptions) (api.Table, error) {
	var (
		duplicate   Table
		workspaceID uuid.UUID
		copies      []api.Attachment
	)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		copies = nil
		source, err := s.locked(ctx, tx, sourceID)
		if err != nil {
			return err
		}
		if _, err := s.authorize(ctx, tx, actor, source, authz.ActionSchemaEdit); err != nil {
			return err
		}
		workspaceID = source.WorkspaceID
		if options.IncludeRecords && s.isLarge(ctx, source) {
			// The copy reads every id into memory first.
			return kernel.Invalid("This table is too large to duplicate with its records. Duplicate its structure without records, then import or convert the data.")
		}

		var ids CopyIDs
		duplicate, ids, err = s.duplicateStructureTx(ctx, tx, source, options.Name)
		if err != nil {
			return err
		}
		if err := copyAccessTx(ctx, tx, source, duplicate, ids); err != nil {
			return err
		}
		if options.IncludeRecords {
			if err := s.copyRecordsTx(ctx, tx, source, duplicate, &ids, &copies); err != nil {
				return err
			}
		}
		// Unique values are enforced once the rows are there: the copy holds
		// the same values as its source, so they are unique already.
		for _, f := range duplicate.Fields {
			if !f.Unique {
				continue
			}
			if err := createUniqueIndex(ctx, tx, duplicate, f.ID, f.PhysicalName); err != nil {
				return err
			}
		}
		// The trigger that stamps updated_at comes last: it would mark every
		// copied row as changed now, and the copy of a row is not a change.
		if err := addTouchTrigger(ctx, tx, duplicate.SchemaName, duplicate.PhysicalName); err != nil {
			return err
		}
		if s.views != nil {
			if err := s.views.DuplicateTx(ctx, tx, source.ID, duplicate.ID, ids, actor.UserID); err != nil {
				return err
			}
		}
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &duplicate.WorkspaceID, ActorID: &actor.UserID, Action: audit.TableDuplicate,
			ObjectType: "table", ObjectID: duplicate.ID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{
				"name": duplicate.Name, "source": source.ID.String(), "records": options.IncludeRecords,
			},
		}); err != nil {
			return err
		}
		if err := outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: duplicate.WorkspaceID, Topic: outbox.TopicBase, Key: duplicate.BaseID,
			Name: outbox.EventBaseChanged,
		}); err != nil {
			return err
		}
		if err := outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: duplicate.WorkspaceID, Topic: outbox.TopicTable, Key: duplicate.ID,
			Name: outbox.EventSchemaChanged,
		}); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: duplicate.WorkspaceID, Topic: outbox.TopicTable, Key: duplicate.ID,
			Name: outbox.EventViewsChanged,
		})
	})
	if err != nil {
		// The copies are outside the transaction, so they need removing by
		// hand. A cleanup that fails at worst leaves unused files behind.
		if s.attachments != nil && len(copies) > 0 {
			s.attachments.DiscardFiles(context.WithoutCancel(ctx), workspaceID, copies)
		}
		return api.Table{}, err
	}
	return s.fullAPI(ctx, duplicate, actor.UserID)
}

// copyAccessTx gives a copied table and its fields the rules of the source
// (docs/PERMISSIONS.md): what a role may not see in the table stays hidden
// from it in the copy, so copying does not reveal it.
func copyAccessTx(ctx context.Context, tx pgx.Tx, source, duplicate Table, ids CopyIDs) error {
	oldFields := make([]uuid.UUID, 0, len(ids.Fields))
	newFields := make([]uuid.UUID, 0, len(ids.Fields))
	for oldID, newID := range ids.Fields {
		oldFields, newFields = append(oldFields, oldID), append(newFields, newID)
	}
	tableRules, err := tx.Exec(ctx, `
		INSERT INTO deskdb.table_access (table_id, role, access)
		SELECT $2, role, access FROM deskdb.table_access WHERE table_id = $1`, source.ID, duplicate.ID)
	if err != nil {
		return fmt.Errorf("tables: duplicate: copy table rules: %w", err)
	}
	fieldRules, err := tx.Exec(ctx, `
		INSERT INTO deskdb.field_access (field_id, role, access)
		SELECT m.new_id, fa.role, fa.access
		FROM deskdb.field_access fa
		JOIN unnest($1::uuid[], $2::uuid[]) AS m(old_id, new_id) ON m.old_id = fa.field_id`, oldFields, newFields)
	if err != nil {
		return fmt.Errorf("tables: duplicate: copy field rules: %w", err)
	}
	if tableRules.RowsAffected()+fieldRules.RowsAffected() == 0 {
		return nil
	}
	return outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: duplicate.WorkspaceID, Topic: outbox.TopicBase, Key: duplicate.BaseID,
		Name: outbox.EventPermissionsChanged,
	})
}

// duplicateStructureTx creates the table itself and copies its fields. It
// returns the new table with the fields it has, and the identifiers the copy
// has in place of the source's, for the views to remap their configuration.
//
// The table's rows can still be written without stamping updated_at: the
// trigger that does so is added once the records are copied.
func (s *Service) duplicateStructureTx(ctx context.Context, tx pgx.Tx, source Table, rawName string) (Table, CopyIDs, error) {
	name, err := duplicateName(ctx, tx, source, rawName)
	if err != nil {
		return Table{}, CopyIDs{}, err
	}
	physical := naming.TableName()
	var ordinal int
	if err := tx.QueryRow(ctx,
		`SELECT COALESCE(MAX(ordinal), -1) + 1 FROM deskdb.tables WHERE base_id = $1`, source.BaseID).Scan(&ordinal); err != nil {
		return Table{}, CopyIDs{}, fmt.Errorf("tables: duplicate: next ordinal: %w", err)
	}

	duplicate := Table{
		ID: kernel.NewID(), BaseID: source.BaseID, WorkspaceID: source.WorkspaceID,
		SchemaName: source.SchemaName, PhysicalName: physical, Name: name, Ordinal: ordinal,
		PersonalData: source.PersonalData, Storage: source.Storage,
	}
	if err := tx.QueryRow(ctx, `
		INSERT INTO deskdb.tables (id, base_id, physical_name, name, ordinal, personal_data)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING created_at`, duplicate.ID, duplicate.BaseID, physical, name, ordinal, source.PersonalData).Scan(&duplicate.CreatedAt); err != nil {
		return Table{}, CopyIDs{}, fmt.Errorf("tables: duplicate: %w", err)
	}
	duplicate.CreatedAt = duplicate.CreatedAt.UTC()

	if duplicate.IsTimeSeries() { // M7-D07: a partitioned parent like its source's
		if err := s.createParentTx(ctx, tx, duplicate); err != nil {
			return Table{}, CopyIDs{}, err
		}
	} else {
		create, _ := sqlbuilder.New().
			SQL("CREATE TABLE ").QualIdent(duplicate.SchemaName, duplicate.PhysicalName).
			SQL(" (" + systemColumnsDDL + ")").Build()
		if err := db.ExecAsBases(ctx, tx, create); err != nil { // M5-S09: owned by deskdb_bases
			return Table{}, CopyIDs{}, fmt.Errorf("tables: duplicate: create table: %w", err)
		}
	}

	// Every field gets its id before any of them is written: the options of
	// the first field may name the last.
	ids := CopyIDs{
		Fields: make(map[uuid.UUID]uuid.UUID, len(source.Fields)),
		Tables: map[uuid.UUID]uuid.UUID{source.ID: duplicate.ID},
	}
	duplicate.Fields = make([]Field, 0, len(source.Fields))
	for _, f := range source.Fields {
		copied := f
		copied.ID = kernel.NewID()
		copied.TableID = duplicate.ID
		ids.Fields[f.ID] = copied.ID
		duplicate.Fields = append(duplicate.Fields, copied)
	}
	for i, f := range source.Fields {
		typ, known := s.types.Get(f.Type)
		if !known {
			return Table{}, CopyIDs{}, fmt.Errorf("tables: duplicate: unknown field type %q", f.Type)
		}
		copied := duplicate.Fields[i]
		// Fields keep their column name: it is unique inside the new table and
		// makes the two tables easy to compare in PostgreSQL. A field that
		// shows a system column, or keeps its values elsewhere, has no column
		// definition and so no column of its own to add.
		if definition := typ.ColumnDefinition(copied.Options); definition != "" {
			add, _ := sqlbuilder.New().
				SQL("ALTER TABLE ").QualIdent(duplicate.SchemaName, duplicate.PhysicalName).
				SQL(" ADD COLUMN ").Ident(copied.PhysicalName).
				SQL(" " + definition).Build()
			if _, err := tx.Exec(ctx, add); err != nil {
				return Table{}, CopyIDs{}, fmt.Errorf("tables: duplicate: add column %s: %w", copied.PhysicalName, err)
			}
		}
		// What the options name inside this table is copied along with it, so
		// a reference to a sibling field, or to the table itself, follows.
		options, err := ids.remapOptions(source, f)
		if err != nil {
			return Table{}, CopyIDs{}, fmt.Errorf("tables: duplicate: remap options of %s: %w", f.Name, err)
		}
		copied.Options = options
		var dbDefault any
		if len(copied.DefaultValue) > 0 {
			dbDefault = []byte(copied.DefaultValue)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.fields
				(id, table_id, physical_name, name, description, type, options, ordinal, is_primary, is_required, is_unique, default_value,
				 personal_data, personal_handling, not_personal)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
			copied.ID, copied.TableID, copied.PhysicalName, copied.Name, copied.Description,
			string(copied.Type), copied.Options, copied.Ordinal, copied.IsPrimary,
			copied.Required, copied.Unique, dbDefault,
			copied.PersonalData, copied.PersonalHandling, copied.NotPersonal); err != nil {
			return Table{}, CopyIDs{}, fmt.Errorf("tables: duplicate: add field: %w", err)
		}
		duplicate.Fields[i] = copied
	}
	if duplicate.IsTimeSeries() { // M7-D07: the same storage, on the copy's fields
		if duplicate.Storage, err = remapStorage(source.Storage, ids.Fields); err != nil {
			return Table{}, CopyIDs{}, err
		}
		if err := s.finishTimeSeriesTx(ctx, tx, duplicate); err != nil {
			return Table{}, CopyIDs{}, err
		}
	}
	return duplicate, ids, nil
}

// duplicateName checks the name of a copy. An empty name gives the source name
// with " copy" appended, and a number when the base already uses that name.
func duplicateName(ctx context.Context, q pgx.Tx, source Table, rawName string) (string, error) {
	name := strings.TrimSpace(rawName)
	if name == "" {
		taken, err := tableNames(ctx, q, source.BaseID)
		if err != nil {
			return "", err
		}
		name = freeName(source.Name+" copy", func(candidate string) bool {
			return taken[strings.ToLower(candidate)]
		})
	}
	return naming.Clean(name)
}

// tableNames lists the names of a base's live tables, in lower case.
func tableNames(ctx context.Context, q pgx.Tx, baseID uuid.UUID) (map[string]bool, error) {
	rows, err := q.Query(ctx,
		`SELECT name FROM deskdb.tables WHERE base_id = $1 AND deleted_at IS NULL`, baseID)
	if err != nil {
		return nil, fmt.Errorf("tables: read table names: %w", err)
	}
	defer rows.Close()
	names := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names[strings.ToLower(name)] = true
	}
	return names, rows.Err()
}

// copyRecordsTx copies the records of a table onto its duplicate, and with
// them the links the records hold. It appends the attachment files it stored
// to copies, so a failed transaction can remove them again.
//
// Every copied record gets its id before anything is written, in the order of
// the source's ids, so the copy reads back in the order of its source. The
// ids go into ids.Records: a copied view configuration and a self-link's
// edges are rewritten through that map.
func (s *Service) copyRecordsTx(ctx context.Context, tx pgx.Tx, source, duplicate Table, ids *CopyIDs, copies *[]api.Attachment) error {
	stored := make([]Field, 0, len(source.Fields))
	columns := sqlbuilder.New()
	sourceColumns := sqlbuilder.New()
	for _, f := range source.Fields {
		typ := s.mustType(f.Type)
		// The system columns are copied as a block below, and an auto-number
		// gets a new number from the copy's own identity column. A field that
		// keeps its values elsewhere than in a column of its own has nothing
		// to copy here.
		if typ.IsSystem() || f.Type == fieldtypes.AutoNumber || f.PhysicalName == "" {
			continue
		}
		stored = append(stored, f)
		columns.SQL(", ").Ident(f.PhysicalName)
		sourceColumns.SQL(", s.").Ident(f.PhysicalName)
	}

	oldIDs, err := recordIDs(ctx, tx, source)
	if err != nil {
		return err
	}
	if len(oldIDs) == 0 {
		return nil
	}
	newIDs := kernel.NewIDs(len(oldIDs))
	if duplicate.IsTimeSeries() && s.storage != nil {
		// M7-D07: a reading keeps its id, which is made from its time and
		// names its partition; the copy's partitions come first.
		newIDs = oldIDs
		if err := s.storage.EnsureTx(ctx, tx, duplicate, timeOfID(oldIDs[0]), timeOfID(oldIDs[len(oldIDs)-1])); err != nil {
			return err
		}
	}
	ids.Records = make(map[uuid.UUID]uuid.UUID, len(oldIDs))
	for i, old := range oldIDs {
		ids.Records[old] = newIDs[i]
	}

	// The rows are inserted in the order of the source's ids, so an
	// auto-number numbers them as its source numbered them.
	statement := sqlbuilder.New().
		SQL("INSERT INTO ").QualIdent(duplicate.SchemaName, duplicate.PhysicalName).
		SQL(" (").Ident(colID).SQL(", ").Ident(colCreatedAt).SQL(", ").Ident(colCreatedBy).
		SQL(", ").Ident(colUpdatedAt).SQL(", ").Ident(colUpdatedBy).
		SQL(columns.Text()).
		SQL(") SELECT m.new_id, s.").Ident(colCreatedAt).SQL(", s.").Ident(colCreatedBy).
		SQL(", s.").Ident(colUpdatedAt).SQL(", s.").Ident(colUpdatedBy).
		SQL(sourceColumns.Text()).
		SQL(" FROM unnest(").Param(oldIDs).SQL("::uuid[], ").Param(newIDs).SQL("::uuid[]) AS m(old_id, new_id)").
		SQL(" JOIN ").QualIdent(source.SchemaName, source.PhysicalName).SQL(" AS s ON s.").
		Ident(colID).SQL(" = m.old_id").
		SQL(" ORDER BY m.old_id")
	sql, args := statement.Build()
	if _, err := tx.Exec(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...); err != nil {
		return fmt.Errorf("tables: duplicate: copy records: %w", err)
	}

	if err := s.checkAttachmentQuotaTx(ctx, tx, duplicate, stored); err != nil {
		return err
	}
	for _, f := range stored {
		if f.Type != fieldtypes.Attachment {
			continue
		}
		if err := s.copyAttachmentsTx(ctx, tx, duplicate, f, copies); err != nil {
			return err
		}
	}
	return copyLinksTx(ctx, tx, source, *ids)
}

// recordIDs lists the ids of a table's records in id order, which is the order
// a page of them is read in by default.
func recordIDs(ctx context.Context, q db.Querier, t Table) ([]uuid.UUID, error) {
	rows, err := q.Query(ctx, sqlbuilder.New().
		SQL("SELECT ").Ident(colID).SQL(" FROM ").QualIdent(t.SchemaName, t.PhysicalName).
		SQL(" ORDER BY ").Ident(colID).Text())
	if err != nil {
		return nil, fmt.Errorf("tables: duplicate: read records: %w", err)
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("tables: duplicate: read records: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// copyLinksTx copies the links of the copied records, field by field, in the
// order and with the time they were written.
//
// A link to the table's own records becomes a link from the copy of a record
// to the copies of the records it named. A link to another table of the base
// goes on naming the same records: its copied field still points at that
// table, and the rule of a one-to-many link holds per field, so the copy's
// claims are its own. Links of other tables that name the source's records
// belong to those tables' fields and are left alone.
func copyLinksTx(ctx context.Context, tx pgx.Tx, source Table, ids CopyIDs) error {
	oldIDs, newIDs := ids.recordIDs()
	for _, f := range source.Fields {
		if f.Type != fieldtypes.Link {
			continue
		}
		cfg, err := LinkConfig(f)
		if err != nil {
			return err
		}
		if cfg.Relation == fieldtypes.RelationOneToMany {
			// The same lock the database trigger takes, as every writer of a
			// one-to-many field takes it first.
			if err := ClaimLinkField(ctx, tx, ids.Fields[f.ID]); err != nil {
				return err
			}
		}
		copiedField, known := ids.Fields[f.ID]
		if !known {
			return fmt.Errorf("tables: duplicate: copy links: the copy of field %s is missing", f.ID)
		}
		selfLink := cfg.TargetTableID == source.ID
		statement := sqlbuilder.New().
			SQL("INSERT INTO deskdb.links (field_id, source_record_id, target_record_id, ordinal, created_at)").
			SQL(" SELECT ").Param(copiedField).SQL(", m.new_id, ")
		if selfLink {
			// A self-link names records of the copied table, so both ends of
			// each edge name a copy.
			statement.SQL("t.new_id")
		} else {
			statement.SQL("l.target_record_id")
		}
		// mapping joins the ids of the source's records, in the named
		// column of an edge l, with the ids of their copies under an alias.
		mapping := func(alias, column string) *sqlbuilder.Builder {
			return statement.
				SQL(" JOIN unnest(").Param(oldIDs).SQL("::uuid[], ").Param(newIDs).SQL("::uuid[]) AS " + alias + "(old_id, new_id)").
				SQL(" ON " + alias + ".old_id = l." + column)
		}
		statement.SQL(", l.ordinal, l.created_at FROM deskdb.links l")
		mapping("m", "source_record_id")
		if selfLink {
			mapping("t", "target_record_id")
		}
		statement.SQL(" WHERE l.field_id = ").Param(f.ID)
		sql, args := statement.Build()
		if _, err := tx.Exec(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...); err != nil {
			return fmt.Errorf("tables: duplicate: copy links of %s: %w", f.Name, err)
		}
	}
	return nil
}

// checkAttachmentQuotaTx adds up the size of every file the duplicate is about
// to copy, and asks the attachment limit of the workspace whether they fit.
func (s *Service) checkAttachmentQuotaTx(ctx context.Context, tx pgx.Tx, duplicate Table, fields []Field) error {
	var total int64
	for _, f := range fields {
		if f.Type != fieldtypes.Attachment {
			continue
		}
		var sum int64
		q := sqlbuilder.New().
			SQL("SELECT coalesce(sum(coalesce((e->>'size')::bigint, 0)), 0)::bigint FROM ").
			QualIdent(duplicate.SchemaName, duplicate.PhysicalName).
			SQL(" AS t, jsonb_array_elements(t.").Ident(f.PhysicalName).SQL(") AS e WHERE jsonb_typeof(t.").
			Ident(f.PhysicalName).SQL(") = 'array'").Text()
		if err := tx.QueryRow(ctx, q).Scan(&sum); err != nil {
			return fmt.Errorf("tables: duplicate: size attachments: %w", err)
		}
		total += sum
	}
	if total == 0 || s.attachments == nil {
		return nil
	}
	return s.attachments.CheckCopy(ctx, duplicate.WorkspaceID, total)
}

// copyAttachmentsTx gives the attachment values of a copied table files of
// their own, and points the values at them.
func (s *Service) copyAttachmentsTx(ctx context.Context, tx pgx.Tx, duplicate Table, field Field, copies *[]api.Attachment) error {
	if s.attachments == nil {
		return fmt.Errorf("tables: duplicate: attachment copies are not configured")
	}
	selectRows, _ := sqlbuilder.New().
		SQL("SELECT ").Ident(colID).SQL(", ").Ident(field.PhysicalName).
		SQL(" FROM ").QualIdent(duplicate.SchemaName, duplicate.PhysicalName).
		SQL(" WHERE ").Ident(field.PhysicalName).SQL(" IS NOT NULL").Build()
	rows, err := tx.Query(ctx, selectRows)
	if err != nil {
		return fmt.Errorf("tables: duplicate: read attachments: %w", err)
	}
	type rewrite struct {
		recordID uuid.UUID
		files    []api.Attachment
	}
	pending := make([]rewrite, 0, 8)
	for rows.Next() {
		var (
			recordID uuid.UUID
			raw      []byte
		)
		if err := rows.Scan(&recordID, &raw); err != nil {
			rows.Close()
			return fmt.Errorf("tables: duplicate: read attachments: %w", err)
		}
		var files []api.Attachment
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &files); err != nil {
				rows.Close()
				return fmt.Errorf("tables: duplicate: decode attachments: %w", err)
			}
		}
		if len(files) == 0 {
			continue
		}
		copied, err := s.attachments.CopyFiles(ctx, duplicate.WorkspaceID, files)
		*copies = append(*copies, copied...)
		if err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, rewrite{recordID: recordID, files: copied})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return fmt.Errorf("tables: duplicate: read attachments: %w", err)
	}

	update, _ := sqlbuilder.New().
		SQL("UPDATE ").QualIdent(duplicate.SchemaName, duplicate.PhysicalName).
		SQL(" SET ").Ident(field.PhysicalName).SQL(" = $1::jsonb WHERE ").Ident(colID).SQL(" = $2").Build()
	for _, item := range pending {
		value, err := json.Marshal(item.files)
		if err != nil {
			return fmt.Errorf("tables: duplicate: encode attachments: %w", err)
		}
		if _, err := tx.Exec(ctx, update, pgx.QueryExecModeDescribeExec, value, item.recordID); err != nil {
			return fmt.Errorf("tables: duplicate: update attachments: %w", err)
		}
	}
	return nil
}
