package tables

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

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
	"github.com/Delogon/deskdb/internal/trash"
)

// maxDescriptionRunes bounds a field's description.
const maxDescriptionRunes = 2000

// textLimit is the longest value of a single-line text field. It mirrors the
// limit in the text field type.
const textLimit = 20000

// existingColumns returns the columns a table has in PostgreSQL, by name. It
// includes the columns of fields that are in the trash and wait to be purged,
// so a new field never takes the name of a column that exists.
func existingColumns(ctx context.Context, q db.Querier, t Table) (map[string]bool, error) {
	rows, err := q.Query(ctx, `
		SELECT column_name FROM information_schema.columns
		WHERE table_schema = $1 AND table_name = $2`, t.SchemaName, t.PhysicalName)
	if err != nil {
		return nil, fmt.Errorf("tables: read columns: %w", err)
	}
	defer rows.Close()

	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[name] = true
	}
	return out, rows.Err()
}

func cleanDescription(raw string) (string, error) {
	description := strings.TrimSpace(raw)
	if len([]rune(description)) > maxDescriptionRunes {
		return "", kernel.Invalid(fmt.Sprintf("The description must have at most %d characters.", maxDescriptionRunes))
	}
	return description, nil
}

// UniqueIndexName returns the deterministic PostgreSQL unique index name for a
// field, safe across column renames and well within PostgreSQL's 63-byte limit.
func UniqueIndexName(fieldID uuid.UUID) string {
	return "db_uniq_" + strings.ReplaceAll(fieldID.String(), "-", "")
}

func supportsRequired(typ fieldtypes.Type) bool {
	return !typ.ReadOnly() && !typ.IsSystem()
}

func supportsUnique(typ fieldtypes.Type) bool {
	if typ.ReadOnly() || typ.Virtual() {
		return false
	}
	return typ.ID() != fieldtypes.Checkbox && typ.ID() != fieldtypes.MultiSelect
}

func supportsDefault(typ fieldtypes.Type) bool {
	return !typ.ReadOnly() && !typ.Virtual()
}

func (s *Service) validateDefaultValue(ctx context.Context, q db.Querier, workspaceID uuid.UUID, typ fieldtypes.Type, options, raw json.RawMessage) (json.RawMessage, error) {
	if fieldtypes.IsNull(raw) {
		return nil, nil
	}
	if !supportsDefault(typ) {
		return nil, kernel.Invalid("This field type cannot have a default value.")
	}
	canonical, err := typ.ValidateValue(options, raw)
	if err != nil {
		return nil, err
	}
	if fieldtypes.IsNull(canonical) {
		return nil, nil
	}
	if typ.ID() == fieldtypes.Collaborator {
		var sID string
		if err := json.Unmarshal(canonical, &sID); err == nil {
			if uid, err := uuid.Parse(sID); err == nil {
				if err := s.ValidateMembers(ctx, q, workspaceID, []uuid.UUID{uid}); err != nil {
					return nil, err
				}
			}
		}
	}
	return canonical, nil
}

func createUniqueIndex(ctx context.Context, tx pgx.Tx, t Table, fieldID uuid.UUID, physical string) error {
	col := sqlbuilder.New().Ident(physical).Text()
	table := sqlbuilder.New().QualIdent(t.SchemaName, t.PhysicalName).Text()
	var dup int
	err := tx.QueryRow(ctx, "SELECT 1 FROM "+table+" WHERE "+col+" IS NOT NULL GROUP BY "+col+" HAVING count(*) > 1 LIMIT 1").Scan(&dup)
	if err == nil {
		return kernel.Conflict("Cannot enforce unique values because duplicate values already exist.")
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("tables: check unique values: %w", err)
	}
	idx := sqlbuilder.New().Ident(UniqueIndexName(fieldID)).Text()
	stmt := "CREATE UNIQUE INDEX " + idx + " ON " + table + " (" + col + ") WHERE " + col + " IS NOT NULL"
	if _, err := tx.Exec(ctx, stmt); err != nil {
		return fmt.Errorf("tables: create unique index: %w", err)
	}
	return nil
}

func dropUniqueIndex(ctx context.Context, tx pgx.Tx, schemaName string, fieldID uuid.UUID) error {
	stmt := sqlbuilder.New().SQL("DROP INDEX IF EXISTS ").QualIdent(schemaName, UniqueIndexName(fieldID)).Text()
	if _, err := tx.Exec(ctx, stmt); err != nil {
		return fmt.Errorf("tables: drop unique index: %w", err)
	}
	return nil
}

// addFieldTx adds a field and, unless it shows a system column, its column.
// existing holds the live fields of the table so far; the result is that list
// with the new field appended.
func (s *Service) addFieldTx(ctx context.Context, tx pgx.Tx, t Table, existing []Field, nf NewField) ([]Field, error) {
	if len(existing) >= maxFields {
		return nil, kernel.Invalid(fmt.Sprintf("A table can have at most %d fields.", maxFields))
	}
	name, err := naming.Clean(nf.Name)
	if err != nil {
		return nil, err
	}
	description, err := cleanDescription(nf.Description)
	if err != nil {
		return nil, err
	}
	typ, known := s.types.Get(nf.Type)
	if !known {
		return nil, kernel.Invalid(fmt.Sprintf("Unknown field type \"%s\".", nf.Type))
	}
	options, err := typ.ValidateOptions(nf.Options)
	if err != nil {
		return nil, err
	}
	if err := s.checkNewFieldStorage(ctx, tx, t, nf.Type, nf.Unique, options); err != nil { // M7-D07
		return nil, err
	}
	// A link names its table by a stable id; that table has to exist, be live
	// and belong to the same base.
	if options, err = s.validateLinkReferences(ctx, tx, t, typ, options); err != nil {
		return nil, err
	}
	if nf.Required && !supportsRequired(typ) {
		return nil, kernel.Invalid("This field type cannot be marked as required.")
	}
	if nf.Unique && !supportsUnique(typ) {
		return nil, kernel.Invalid("This field type cannot enforce unique values.")
	}
	defaultVal, err := s.validateDefaultValue(ctx, tx, t.WorkspaceID, typ, options, nf.DefaultValue)
	if err != nil {
		return nil, err
	}
	for _, f := range existing {
		if strings.EqualFold(f.Name, name) {
			return nil, kernel.Conflict(fmt.Sprintf("A field named \"%s\" already exists.", name))
		}
	}

	id := nf.ID
	if id == uuid.Nil {
		id = kernel.NewID()
	}
	// A computed field is prepared against the live fields of the base, and
	// everything it reads must be live and must not close a cycle.
	if options, err = s.checkNewField(ctx, tx, t, id, name, typ, options); err != nil {
		return nil, err
	}

	physical := ""
	switch {
	case typ.IsSystem():
		for _, f := range existing {
			if f.Type == nf.Type {
				return nil, kernel.Conflict(fmt.Sprintf("The table already has a %s field.", nf.Type))
			}
		}
		physical = systemColumnType[nf.Type]
	case typ.Virtual():
		// A link keeps its values in the links table. The base table keeps
		// exactly the columns it had, so adding or removing a link never
		// rewrites a record.
	default:
		columns, err := existingColumns(ctx, tx, t)
		if err != nil {
			return nil, err
		}
		if physical, err = naming.Physical(name, func(candidate string) bool { return columns[candidate] }); err != nil {
			return nil, err
		}
		stmt, _ := sqlbuilder.New().
			SQL("ALTER TABLE ").QualIdent(t.SchemaName, t.PhysicalName).
			SQL(" ADD COLUMN ").Ident(physical).
			SQL(" " + typ.ColumnDefinition(options)).Build()
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return nil, fmt.Errorf("tables: add column %s: %w", physical, err)
		}
		if nf.Unique {
			if err := createUniqueIndex(ctx, tx, t, id, physical); err != nil {
				return nil, err
			}
		}
	}

	ordinal := 0
	if len(existing) > 0 {
		ordinal = existing[len(existing)-1].Ordinal + 1
	}
	field := Field{
		ID: id, TableID: t.ID, Name: name, Description: description, Type: nf.Type,
		PhysicalName: physical, Options: options, Ordinal: ordinal, IsPrimary: nf.IsPrimary,
		Required: nf.Required, Unique: nf.Unique, DefaultValue: defaultVal,
		PersonalData: nf.PersonalData, NotPersonal: nf.NotPersonal && !nf.PersonalData, PersonalHandling: HandlingHidden,
	}
	var dbDefault any
	if len(field.DefaultValue) > 0 {
		dbDefault = []byte(field.DefaultValue)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO deskdb.fields
			(id, table_id, physical_name, name, description, type, options, ordinal, is_primary, is_required, is_unique, default_value,
			 personal_data, not_personal)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
		field.ID, field.TableID, field.PhysicalName, field.Name, field.Description,
		string(field.Type), field.Options, field.Ordinal, field.IsPrimary,
		field.Required, field.Unique, dbDefault, field.PersonalData, field.NotPersonal); err != nil {
		return nil, fmt.Errorf("tables: add field: %w", err)
	}
	return append(existing, field), nil
}

// LockForSchemaChange locks the base and table for schema changes inside tx.
func (s *Service) LockForSchemaChange(ctx context.Context, tx pgx.Tx, actor auth.Actor, tableID uuid.UUID) (Table, error) {
	t, err := s.locked(ctx, tx, tableID)
	if err != nil {
		return Table{}, err
	}
	if _, err := s.authorize(ctx, tx, actor, t, authz.ActionSchemaEdit); err != nil {
		return Table{}, err
	}
	return t, nil
}

// AddFieldInTx adds a field inside an existing transaction that already holds
// LockForSchemaChange on t. It returns the updated table and API field.
func (s *Service) AddFieldInTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, t Table, nf NewField) (Table, api.Field, error) {
	fields, err := s.addFieldTx(ctx, tx, t, t.Fields, nf)
	if err != nil {
		return Table{}, api.Field{}, err
	}
	added := fields[len(fields)-1]
	if err := s.fieldChanged(ctx, tx, actor, t, audit.FieldCreate, added); err != nil {
		return Table{}, api.Field{}, err
	}
	t.Fields = fields
	return t, s.fieldsToAPI([]Field{added})[0], nil
}

// AddField adds a field to a table.
func (s *Service) AddField(ctx context.Context, actor auth.Actor, tableID uuid.UUID, nf NewField) (api.Field, error) {
	var added Field
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, tableID)
		if err != nil {
			return err
		}
		if _, err := s.authorize(ctx, tx, actor, t, authz.ActionSchemaEdit); err != nil {
			return err
		}
		fields, err := s.addFieldTx(ctx, tx, t, t.Fields, nf)
		if err != nil {
			return err
		}
		added = fields[len(fields)-1]
		return s.fieldChanged(ctx, tx, actor, t, audit.FieldCreate, added)
	})
	if err != nil {
		return api.Field{}, err
	}
	return s.fieldsToAPI([]Field{added})[0], nil
}

// fieldChanged records the audit event and announces that the table's fields
// changed.
func (s *Service) fieldChanged(ctx context.Context, tx pgx.Tx, actor auth.Actor, t Table, action audit.Action, f Field) error {
	if err := audit.Add(ctx, tx, audit.Entry{
		WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: action,
		ObjectType: "field", ObjectID: f.ID.String(),
		IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
		Details: map[string]any{"name": f.Name, "type": f.Type},
	}); err != nil {
		return err
	}
	if err := outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: t.WorkspaceID, Topic: outbox.TopicTable, Key: t.ID, Name: outbox.EventSchemaChanged,
	}); err != nil {
		return err
	}
	return outbox.InvalidateTableData(ctx, tx, t.WorkspaceID, t.BaseID, t.ID)
}

// FieldChanges names what a field update may change. A nil value leaves the
// field's value alone.
type FieldChanges struct {
	Name        *string
	Description *string
	Type        *fieldtypes.ID
	// Options replaces the options when not nil.
	Options  json.RawMessage
	Required *bool
	Unique   *bool
	// DefaultValue replaces the default value when not nil. Set ClearDefault to
	// remove an existing default value.
	DefaultValue    json.RawMessage
	ClearDefault    bool
	ExpectedOptions json.RawMessage
	// PersonalData and NotPersonal change the field's marks (M6-A19).
	PersonalData *bool
	NotPersonal  *bool
}

// UpdateField changes a field's name, description, type or options.
//
// A change is refused when it would lose a stored value, such as a type the
// values do not fit. Removing a choice from a select field clears that choice
// where it was used, which is what removing it asks for.
func (s *Service) UpdateField(ctx context.Context, actor auth.Actor, fieldID uuid.UUID, changes FieldChanges) (api.Field, error) {
	var updated Field
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, tableOfField(ctx, tx, fieldID))
		if err != nil {
			return err
		}
		if _, err := s.authorize(ctx, tx, actor, t, authz.ActionSchemaEdit); err != nil {
			return err
		}
		field, ok := t.Field(fieldID)
		if !ok {
			return kernel.NotFound("field")
		}
		// A field marked "not personal data" shows what it computes to members
		// without the permission. Changing what it computes (its type, formula,
		// lookup or link) changes what they see, so it needs whoever may make
		// the exception: an owner or admin (M6-A19).
		if field.NotPersonal && (changes.Type != nil || changes.Options != nil) {
			if err := requireManagesPersonal(ctx, tx, actor, t); err != nil {
				return kernel.Forbidden("This field is marked as not personal data, so only an owner or admin may change what it computes.")
			}
		}
		if err := s.updateFieldTx(ctx, tx, t, &field, changes); err != nil {
			return err
		}
		if err := s.applyFieldPersonal(ctx, tx, actor, t, &field, changes); err != nil {
			return err
		}
		updated = field
		return s.fieldChanged(ctx, tx, actor, t, audit.FieldUpdate, field)
	})
	if err != nil {
		return api.Field{}, err
	}
	return s.fieldsToAPI([]Field{updated})[0], nil
}

// GetField returns one field of a table the actor may read.
func (s *Service) GetField(ctx context.Context, actor auth.Actor, fieldID uuid.UUID) (api.Field, error) {
	tableID := tableOfField(ctx, s.pool, fieldID)
	if tableID == uuid.Nil {
		return api.Field{}, kernel.NotFound("field")
	}
	t, err := s.Get(ctx, actor, tableID, authz.ActionRead)
	if err != nil {
		return api.Field{}, err
	}
	field, ok := t.Field(fieldID)
	if !ok {
		return api.Field{}, kernel.NotFound("field")
	}
	return s.fieldsToAPIFor(t.Access, []Field{field})[0], nil
}

// tableOfField returns the table of a field, or a zero id when the field does
// not exist or is in the trash. A zero id matches no table, so the caller
// reports the field as not found.
func tableOfField(ctx context.Context, q db.Querier, fieldID uuid.UUID) uuid.UUID {
	var tableID uuid.UUID
	_ = q.QueryRow(ctx,
		`SELECT table_id FROM deskdb.fields WHERE id = $1 AND deleted_at IS NULL`, fieldID).Scan(&tableID)
	return tableID
}

func (s *Service) updateFieldTx(ctx context.Context, tx pgx.Tx, t Table, field *Field, changes FieldChanges) error {
	if err := refuseConverting(*field); err != nil {
		return err
	}
	if err := checkFieldChangeStorage(t, *field, changes); err != nil { // M7-D07
		return err
	}
	if err := checkSelectOptions(*field, changes.ExpectedOptions); err != nil {
		return err
	}
	newTypeID := field.Type
	if changes.Type != nil {
		newTypeID = *changes.Type
		if _, known := s.types.Get(newTypeID); !known {
			return kernel.Invalid(fmt.Sprintf("Unknown field type \"%s\".", newTypeID))
		}
		if newTypeID != field.Type && !fieldtypes.CanChange(field.Type, newTypeID) {
			return kernel.Invalid(fmt.Sprintf(
				"Changing this field from %s to %s would lose values. Add a new field instead.", field.Type, newTypeID))
		}
	}
	newType := s.mustType(newTypeID)

	options := field.Options
	if changes.Options != nil {
		options = changes.Options
	}
	options, err := newType.ValidateOptions(options)
	if err != nil {
		return err
	}
	if options, err = s.validateLinkReferences(ctx, tx, t, newType, options); err != nil {
		return err
	}
	// The dependency policy: what reads this field must keep computing with
	// the change, and the field's own new reads must be live and acyclic.
	if options, err = s.checkChangedField(ctx, tx, t, *field, newType, options); err != nil {
		return err
	}
	if err := s.checkLinkChange(ctx, tx, t, *field, newTypeID, options); err != nil {
		return err
	}

	table := sqlbuilder.New().QualIdent(t.SchemaName, t.PhysicalName).Text()
	column := sqlbuilder.New().Ident(field.PhysicalName).Text()
	alterColumn := "ALTER TABLE " + table + " ALTER COLUMN " + column

	if field.Type == fieldtypes.Number {
		oldFormat, newFormat := numberFormat(field.Options), numberFormat(options)
		switch {
		case oldFormat == fieldtypes.FormatInteger && newFormat != fieldtypes.FormatInteger:
			// Every whole number is exactly a decimal number.
			if _, err := tx.Exec(ctx, alterColumn+" TYPE numeric USING "+column+"::numeric"); err != nil {
				return fmt.Errorf("tables: change column type: %w", err)
			}
		case oldFormat != fieldtypes.FormatInteger && newFormat == fieldtypes.FormatInteger:
			if err := s.refuseFractions(ctx, tx, t, field); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, alterColumn+" TYPE bigint USING "+column+"::bigint"); err != nil {
				return fmt.Errorf("tables: change column type: %w", err)
			}
		}
	}

	if newTypeID != field.Type {
		if err := s.refuseUnconvertible(ctx, tx, t, field, newTypeID); err != nil {
			return err
		}
		if err := s.dropFieldIndexes(ctx, tx, field.ID); err != nil { // M7-D02
			return err
		}
	}

	if isSelect(field.Type) && string(field.Options) != string(options) {
		if err := clearRemovedOptions(ctx, tx, table, column, field.Type, field.Options, options); err != nil {
			return err
		}
	}

	if changes.Description != nil {
		if field.Description, err = cleanDescription(*changes.Description); err != nil {
			return err
		}
	}

	// The column follows a renamed field, so the schema in PostgreSQL keeps
	// reading the way the table looks.
	if changes.Name != nil {
		name, err := naming.Clean(*changes.Name)
		if err != nil {
			return err
		}
		for _, other := range t.Fields {
			if other.ID != field.ID && strings.EqualFold(other.Name, name) {
				return kernel.Conflict(fmt.Sprintf("A field named \"%s\" already exists.", name))
			}
		}
		if name != field.Name {
			if err := s.renameColumn(ctx, tx, t, field, name); err != nil {
				return err
			}
		}
		field.Name = name
	}
	field.Type, field.Options = newTypeID, options

	if changes.Required != nil {
		if *changes.Required && !supportsRequired(newType) {
			return kernel.Invalid("This field type cannot be marked as required.")
		}
		field.Required = *changes.Required
	}
	if changes.Unique != nil && *changes.Unique != field.Unique {
		if *changes.Unique {
			if !supportsUnique(newType) {
				return kernel.Invalid("This field type cannot enforce unique values.")
			}
			if err := createUniqueIndex(ctx, tx, t, field.ID, field.PhysicalName); err != nil {
				return err
			}
		} else {
			if err := dropUniqueIndex(ctx, tx, t.SchemaName, field.ID); err != nil {
				return err
			}
		}
		field.Unique = *changes.Unique
	} else if field.Unique && !supportsUnique(newType) {
		if err := dropUniqueIndex(ctx, tx, t.SchemaName, field.ID); err != nil {
			return err
		}
		field.Unique = false
	}

	switch {
	case changes.ClearDefault:
		field.DefaultValue = nil
	case changes.DefaultValue != nil:
		validated, err := s.validateDefaultValue(ctx, tx, t.WorkspaceID, newType, options, changes.DefaultValue)
		if err != nil {
			return err
		}
		field.DefaultValue = validated
	case len(field.DefaultValue) > 0:
		// Re-validate existing default against updated type/options; drop if incompatible.
		validated, err := s.validateDefaultValue(ctx, tx, t.WorkspaceID, newType, options, field.DefaultValue)
		if err != nil {
			field.DefaultValue = nil
		} else {
			field.DefaultValue = validated
		}
	}

	var dbDefault any
	if len(field.DefaultValue) > 0 {
		dbDefault = []byte(field.DefaultValue)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE deskdb.fields
		SET name = $2, description = $3, type = $4, options = $5, physical_name = $6,
		    is_required = $7, is_unique = $8, default_value = $9
		WHERE id = $1`,
		field.ID, field.Name, field.Description, string(field.Type), field.Options, field.PhysicalName,
		field.Required, field.Unique, dbDefault); err != nil {
		return fmt.Errorf("tables: update field: %w", err)
	}
	return nil
}

// mustType returns a registered type. It panics for an unregistered id,
// because stored metadata only ever names registered types.
func (s *Service) mustType(id fieldtypes.ID) fieldtypes.Type {
	t, ok := s.types.Get(id)
	if !ok {
		panic("tables: field type is not registered: " + id)
	}
	return t
}

func isSelect(id fieldtypes.ID) bool {
	return id == fieldtypes.SingleSelect || id == fieldtypes.MultiSelect
}

// renameColumn gives a field's column a name that fits its new label. A
// system field has no column of its own and keeps its name.
func (s *Service) renameColumn(ctx context.Context, tx pgx.Tx, t Table, field *Field, name string) error {
	if s.mustType(field.Type).Virtual() {
		return nil
	}
	columns, err := existingColumns(ctx, tx, t)
	if err != nil {
		return err
	}
	delete(columns, field.PhysicalName)
	physical, err := naming.Physical(name, func(candidate string) bool { return columns[candidate] })
	if err != nil {
		return err
	}
	if physical == field.PhysicalName {
		return nil
	}
	stmt := sqlbuilder.New().
		SQL("ALTER TABLE ").QualIdent(t.SchemaName, t.PhysicalName).
		SQL(" RENAME COLUMN ").Ident(field.PhysicalName).SQL(" TO ").Ident(physical).Text()
	if _, err := tx.Exec(ctx, stmt); err != nil {
		return fmt.Errorf("tables: rename column: %w", err)
	}
	field.PhysicalName = physical
	return nil
}

// refuseUnconvertible counts stored values that would not be valid in the new
// type and refuses the change if there are any.
func (s *Service) refuseUnconvertible(ctx context.Context, tx pgx.Tx, t Table, field *Field, to fieldtypes.ID) error {
	column := sqlbuilder.New().Ident(field.PhysicalName).Text()
	var condition, problem string
	switch to {
	case fieldtypes.Email:
		condition = fmt.Sprintf(
			"%[1]s IS NOT NULL AND (char_length(%[1]s) > 254 OR %[1]s !~ '^[^[:space:]@]+@[^[:space:]]+$')", column)
		problem = "%d values are not email addresses. Change them before making this an email field."
	case fieldtypes.URL:
		condition = fmt.Sprintf(
			"%[1]s IS NOT NULL AND (char_length(%[1]s) > 2048 OR %[1]s !~* '^https?://[^[:space:]]+$')", column)
		problem = "%d values are not web addresses. Change them before making this a URL field."
	case fieldtypes.Text:
		condition = fmt.Sprintf("char_length(%s) > %d", column, textLimit)
		problem = "%d values are longer than a text field allows."
	default:
		return nil
	}

	var invalid int64
	stmt := sqlbuilder.New().
		SQL("SELECT count(*) FROM ").QualIdent(t.SchemaName, t.PhysicalName).
		SQL(" WHERE " + condition).Text()
	if err := tx.QueryRow(ctx, stmt).Scan(&invalid); err != nil {
		return fmt.Errorf("tables: check values before a type change: %w", err)
	}
	if invalid > 0 {
		return kernel.Invalid(fmt.Sprintf(problem, invalid))
	}
	return nil
}

// refuseFractions refuses to make a decimal column a whole-number one while
// it holds a value that is not a whole number, or one too large to fit.
func (s *Service) refuseFractions(ctx context.Context, tx pgx.Tx, t Table, field *Field) error {
	column := sqlbuilder.New().Ident(field.PhysicalName).Text()
	condition := fmt.Sprintf(
		"%[1]s IS NOT NULL AND (%[1]s <> trunc(%[1]s) OR %[1]s < -9223372036854775808::numeric OR %[1]s > 9223372036854775807::numeric)",
		column)
	var lost int64
	stmt := sqlbuilder.New().
		SQL("SELECT count(*) FROM ").QualIdent(t.SchemaName, t.PhysicalName).
		SQL(" WHERE " + condition).Text()
	if err := tx.QueryRow(ctx, stmt).Scan(&lost); err != nil {
		return fmt.Errorf("tables: check values before a type change: %w", err)
	}
	if lost > 0 {
		return kernel.Invalid(fmt.Sprintf(
			"%d values are not whole numbers, or are too large for one. Change them before making this a whole-number field.", lost))
	}
	return nil
}

// numberFormat reads the format out of validated number options.
func numberFormat(options json.RawMessage) string {
	var o struct {
		Format string `json:"format"`
	}
	if err := json.Unmarshal(options, &o); err != nil || o.Format == "" {
		return fieldtypes.FormatInteger
	}
	return o.Format
}

// clearRemovedOptions removes the values of choices that no longer exist.
func clearRemovedOptions(ctx context.Context, tx pgx.Tx, table, column string, typ fieldtypes.ID, oldOptions, newOptions json.RawMessage) error {
	kept := make(map[string]bool)
	for _, id := range selectIDs(newOptions) {
		kept[id] = true
	}
	var removed []string
	for _, id := range selectIDs(oldOptions) {
		if !kept[id] {
			removed = append(removed, id)
		}
	}
	if len(removed) == 0 {
		return nil
	}

	var stmt string
	if typ == fieldtypes.SingleSelect {
		stmt = "UPDATE " + table + " SET " + column + " = NULL WHERE " + column + " = ANY($1::text[])"
	} else {
		stmt = "UPDATE " + table + " SET " + column +
			" = ARRAY(SELECT x FROM unnest(" + column + ") AS x WHERE NOT (x = ANY($1::text[])))" +
			" WHERE " + column + " && $1::text[]"
	}
	if _, err := tx.Exec(ctx, stmt, removed); err != nil {
		return fmt.Errorf("tables: clear removed options: %w", err)
	}
	return nil
}

func selectIDs(options json.RawMessage) []string {
	var o struct {
		Options []struct {
			ID string `json:"id"`
		} `json:"options"`
	}
	_ = json.Unmarshal(options, &o)
	ids := make([]string, 0, len(o.Options))
	for _, opt := range o.Options {
		ids = append(ids, opt.ID)
	}
	return ids
}

type selectOptionList struct {
	Options []fieldtypes.SelectOption `json:"options"`
}

func checkSelectOptions(field Field, expected json.RawMessage) error {
	if len(expected) == 0 {
		return nil
	}
	if !isSelect(field.Type) {
		return kernel.Conflict("The field is no longer a select field.")
	}
	var saved, baseline selectOptionList
	if err := json.Unmarshal(field.Options, &saved); err != nil {
		return fmt.Errorf("tables: decode select options: %w", err)
	}
	if err := json.Unmarshal(expected, &baseline); err != nil {
		return kernel.Invalid("The expected select options are invalid.")
	}
	if !slices.Equal(saved.Options, baseline.Options) {
		return kernel.Conflict("The options changed since you opened this field. Reopen the field and try again.")
	}
	return nil
}

// AddSelectOption appends one option to a select field and returns the field
// with the server-assigned id of the new option. It writes the option into the
// stored list inside the same lock as every other field change, so
// quick-creating an option while editing a cell never overwrites an option
// somebody else added at the same time.
func (s *Service) AddSelectOption(ctx context.Context, actor auth.Actor, fieldID uuid.UUID, name, color string) (api.Field, error) {
	var updated Field
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, tableOfField(ctx, tx, fieldID))
		if err != nil {
			return err
		}
		if _, err := s.authorize(ctx, tx, actor, t, authz.ActionSchemaEdit); err != nil {
			return err
		}
		field, ok := t.Field(fieldID)
		if !ok {
			return kernel.NotFound("field")
		}
		if err := refuseConverting(field); err != nil {
			return err
		}
		if !isSelect(field.Type) {
			return kernel.Invalid("Only single-select and multi-select fields have options.")
		}

		var opts selectOptionList
		if len(field.Options) > 0 {
			if err := json.Unmarshal(field.Options, &opts); err != nil {
				return fmt.Errorf("tables: decode select options: %w", err)
			}
		}
		opts.Options = append(opts.Options, fieldtypes.SelectOption{Name: name, Color: color})
		raw, err := json.Marshal(opts)
		if err != nil {
			return fmt.Errorf("tables: encode select options: %w", err)
		}
		// The type validates the list: it trims the name, refuses a duplicate,
		// checks the colour and assigns the id of the new option.
		validated, err := s.mustType(field.Type).ValidateOptions(raw)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE deskdb.fields SET options = $2 WHERE id = $1`, field.ID, validated); err != nil {
			return fmt.Errorf("tables: add select option: %w", err)
		}
		field.Options = validated
		updated = field
		return s.fieldChanged(ctx, tx, actor, t, audit.FieldAddOption, field)
	})
	if err != nil {
		return api.Field{}, err
	}
	return s.fieldsToAPI([]Field{updated})[0], nil
}

// MergeSelectOptions merges one or more select options into targetOptionID,
// atomically updating existing records (deduplicating arrays for multiSelect)
// and removing the merged source options from the field definition.
func (s *Service) MergeSelectOptions(ctx context.Context, actor auth.Actor, fieldID uuid.UUID, sourceIDs []string, targetID string, expected json.RawMessage) (api.Field, error) {
	if len(sourceIDs) == 0 {
		return api.Field{}, kernel.Invalid("Choose at least one option to merge.")
	}
	if targetID == "" {
		return api.Field{}, kernel.Invalid("Choose a target option to merge into.")
	}

	var updated Field
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, tableOfField(ctx, tx, fieldID))
		if err != nil {
			return err
		}
		if _, err := s.authorize(ctx, tx, actor, t, authz.ActionSchemaEdit); err != nil {
			return err
		}
		field, ok := t.Field(fieldID)
		if !ok {
			return kernel.NotFound("field")
		}
		if err := refuseConverting(field); err != nil {
			return err
		}
		if !isSelect(field.Type) {
			return kernel.Invalid("Only single-select and multi-select fields can merge options.")
		}

		if err := checkSelectOptions(field, expected); err != nil {
			return err
		}

		var opts selectOptionList
		if err := json.Unmarshal(field.Options, &opts); err != nil {
			return fmt.Errorf("tables: decode select options: %w", err)
		}
		known := make(map[string]bool, len(opts.Options))
		for _, o := range opts.Options {
			known[o.ID] = true
		}
		if !known[targetID] {
			return kernel.Invalid("The target option does not exist on this field.")
		}

		sourceSet := make(map[string]bool, len(sourceIDs))
		uniqueSources := make([]string, 0, len(sourceIDs))
		for _, id := range sourceIDs {
			if id == targetID {
				return kernel.Invalid("An option cannot be merged into itself.")
			}
			if !known[id] {
				return kernel.Invalid("One of the options to merge does not exist on this field.")
			}
			if !sourceSet[id] {
				sourceSet[id] = true
				uniqueSources = append(uniqueSources, id)
			}
		}

		table := sqlbuilder.New().QualIdent(t.SchemaName, t.PhysicalName).Text()
		column := sqlbuilder.New().Ident(field.PhysicalName).Text()

		if field.Type == fieldtypes.SingleSelect {
			stmt := "UPDATE " + table + " SET " + column + " = $1 WHERE " + column + " = ANY($2::text[])"
			if _, err := tx.Exec(ctx, stmt, targetID, uniqueSources); err != nil {
				if db.IsUniqueViolation(err) {
					return kernel.Conflict("Merging these options would create duplicate values in this unique field.")
				}
				return fmt.Errorf("tables: merge single-select options: %w", err)
			}
		} else {
			stmt := "UPDATE " + table + " SET " + column + " = " +
				mergedSelectArray("unnest("+column+")") + " WHERE " + column + " && $2::text[]"
			if _, err := tx.Exec(ctx, stmt, targetID, uniqueSources); err != nil {
				return fmt.Errorf("tables: merge multi-select options: %w", err)
			}
		}

		if err := mergeTrashedSelectValues(ctx, tx, t.ID, field, targetID, uniqueSources); err != nil {
			return err
		}

		kept := make([]fieldtypes.SelectOption, 0, len(opts.Options)-len(uniqueSources))
		for _, o := range opts.Options {
			if !sourceSet[o.ID] {
				kept = append(kept, o)
			}
		}
		opts.Options = kept
		newOptions, err := json.Marshal(opts)
		if err != nil {
			return fmt.Errorf("tables: encode merged options: %w", err)
		}

		// Remap defaultValue if it referenced any merged option.
		newDefault := field.DefaultValue
		if len(newDefault) > 0 && !fieldtypes.IsNull(newDefault) {
			if field.Type == fieldtypes.SingleSelect {
				var defID string
				if err := json.Unmarshal(newDefault, &defID); err == nil && sourceSet[defID] {
					newDefault, _ = json.Marshal(targetID)
				}
			} else {
				var defIDs []string
				if err := json.Unmarshal(newDefault, &defIDs); err == nil {
					seen := make(map[string]bool, len(defIDs))
					remapped := make([]string, 0, len(defIDs))
					for _, id := range defIDs {
						if sourceSet[id] {
							id = targetID
						}
						if !seen[id] {
							seen[id] = true
							remapped = append(remapped, id)
						}
					}
					newDefault, _ = json.Marshal(remapped)
				}
			}
		}

		var dbDefault any
		if len(newDefault) > 0 && !fieldtypes.IsNull(newDefault) {
			dbDefault = []byte(newDefault)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.fields SET options = $2, default_value = $3 WHERE id = $1`,
			field.ID, newOptions, dbDefault); err != nil {
			return fmt.Errorf("tables: save merged options: %w", err)
		}
		field.Options = newOptions
		field.DefaultValue = newDefault
		updated = field

		if err := s.fieldChanged(ctx, tx, actor, t, audit.FieldMergeOptions, field); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: t.WorkspaceID, Topic: outbox.TopicRecords, Key: t.ID, Name: outbox.EventRecordsChanged,
			Payload: map[string]any{"tableId": t.ID, "kind": "upsert"},
		})
	})
	if err != nil {
		return api.Field{}, err
	}
	return s.fieldsToAPI([]Field{updated})[0], nil
}

// mergedSelectArray keeps the first occurrence of each remapped value.
func mergedSelectArray(elements string) string {
	return `ARRAY(
		SELECT mapped FROM (
			SELECT CASE WHEN choice = ANY($2::text[]) THEN $1 ELSE choice END AS mapped, ord
			FROM ` + elements + ` WITH ORDINALITY AS choices(choice, ord)
		) remapped
		GROUP BY mapped
		ORDER BY min(ord)
	)`
}

func mergeTrashedSelectValues(ctx context.Context, tx pgx.Tx, tableID uuid.UUID, field Field, target string, sources []string) error {
	const path = "ARRAY['values', $4::text]"
	value := "(snapshot #> " + path + ")"
	replacement := "to_jsonb($1::text)"
	matches := value + " #>> '{}' = ANY($2::text[])"
	if field.Type == fieldtypes.MultiSelect {
		replacement = "to_jsonb(" + mergedSelectArray("jsonb_array_elements_text("+value+")") + ")"
		matches = "jsonb_typeof(" + value + ") = 'array' AND " + value + " ?| $2::text[]"
	}

	// Restore locks the trash entry before the table. Fail with a retryable
	// conflict if a restore already holds a snapshot that needs remapping.
	stmt := `WITH affected AS (
		SELECT id FROM deskdb.trash WHERE kind = 'record' AND parent_id = $3 AND ` + matches + `
		FOR UPDATE NOWAIT
	)
	UPDATE deskdb.trash SET snapshot = jsonb_set(snapshot, ` + path + `, ` + replacement + `)
	WHERE id IN (SELECT id FROM affected)`
	if _, err := tx.Exec(ctx, stmt, target, sources, tableID, field.ID.String()); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
			return kernel.Conflict("A matching record is being changed in the trash. Try the merge again.")
		}
		return fmt.Errorf("tables: merge select options in trashed records: %w", err)
	}
	return nil
}

// ReorderFields sets the order of a table's fields. ids must name every live
// field of the table exactly once.
func (s *Service) ReorderFields(ctx context.Context, actor auth.Actor, tableID uuid.UUID, ids []uuid.UUID) ([]api.Field, error) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, tableID)
		if err != nil {
			return err
		}
		if _, err := s.authorize(ctx, tx, actor, t, authz.ActionSchemaEdit); err != nil {
			return err
		}
		if err := reorder(ctx, tx, "deskdb.fields", "table_id", tableID, ids); err != nil {
			return fmt.Errorf("tables: reorder fields: %w", err)
		}
		if err := audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: audit.FieldReorder,
			ObjectType: "table", ObjectID: t.ID.String(),
			Details: map[string]any{"name": t.Name},
		}); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: t.WorkspaceID, Topic: outbox.TopicTable, Key: t.ID, Name: outbox.EventSchemaChanged,
		})
	})
	if err != nil {
		return nil, err
	}
	t, err := s.Load(ctx, tableID)
	if err != nil {
		return nil, err
	}
	return s.fieldsToAPI(t.Fields), nil
}

// DuplicateField creates a copy of an existing field, optionally copying its
// stored row values in the same transaction.
func (s *Service) DuplicateField(ctx context.Context, actor auth.Actor, fieldID uuid.UUID, rawName string, copyValues bool) (api.Field, error) {
	var created Field
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, tableOfField(ctx, tx, fieldID))
		if err != nil {
			return err
		}
		if _, err := s.authorize(ctx, tx, actor, t, authz.ActionSchemaEdit); err != nil {
			return err
		}
		src, ok := t.Field(fieldID)
		if !ok {
			return kernel.NotFound("field")
		}
		typ := s.mustType(src.Type)
		if typ.IsSystem() {
			return kernel.Invalid("System fields cannot be duplicated.")
		}
		name := strings.TrimSpace(rawName)
		if name == "" {
			name = freeName(src.Name+" copy", func(candidate string) bool {
				return takenName(t.Fields, uuid.Nil, candidate)
			})
		}

		// Create without unique index first if copying values, then copy and index.
		nf := NewField{
			Name:         name,
			Description:  src.Description,
			Type:         src.Type,
			Options:      src.Options,
			Required:     src.Required,
			Unique:       src.Unique && !copyValues,
			DefaultValue: src.DefaultValue,
			PersonalData: src.PersonalData,
			NotPersonal:  src.NotPersonal,
		}
		fields, err := s.addFieldTx(ctx, tx, t, t.Fields, nf)
		if err != nil {
			return err
		}
		created = fields[len(fields)-1]

		// The copy is hidden from whoever the source is hidden from.
		rules, err := tx.Exec(ctx, `
			INSERT INTO deskdb.field_access (field_id, role, access)
			SELECT $2, role, access FROM deskdb.field_access WHERE field_id = $1`, src.ID, created.ID)
		if err != nil {
			return fmt.Errorf("tables: copy duplicated field rules: %w", err)
		}
		if rules.RowsAffected() > 0 {
			if err := outbox.Add(ctx, tx, outbox.Event{
				WorkspaceID: t.WorkspaceID, Topic: outbox.TopicBase, Key: t.BaseID, Name: outbox.EventPermissionsChanged,
			}); err != nil {
				return err
			}
		}

		if copyValues && isLink(src.Type) {
			// A link keeps its records in the links table, so a copy is a copy
			// of its edges, in the same order.
			if _, err := tx.Exec(ctx, `
				INSERT INTO deskdb.links (field_id, source_record_id, target_record_id, ordinal)
				SELECT $1, source_record_id, target_record_id, ordinal
				FROM deskdb.links WHERE field_id = $2`, created.ID, src.ID); err != nil {
				return fmt.Errorf("tables: copy duplicated field links: %w", err)
			}
		}
		if copyValues && !typ.ReadOnly() && created.HasColumn() {
			stmt := sqlbuilder.New().
				SQL("UPDATE ").QualIdent(t.SchemaName, t.PhysicalName).
				SQL(" SET ").Ident(created.PhysicalName).SQL(" = ").Ident(src.PhysicalName).Text()
			if _, err := tx.Exec(ctx, stmt); err != nil {
				return fmt.Errorf("tables: copy duplicated field values: %w", err)
			}
			if src.Unique {
				if err := createUniqueIndex(ctx, tx, t, created.ID, created.PhysicalName); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `UPDATE deskdb.fields SET is_unique = TRUE WHERE id = $1`, created.ID); err != nil {
					return fmt.Errorf("tables: mark duplicated field unique: %w", err)
				}
				created.Unique = true
			}
		}
		return s.fieldChanged(ctx, tx, actor, t, audit.FieldDuplicate, created)
	})
	if err != nil {
		return api.Field{}, err
	}
	return s.fieldsToAPI([]Field{created})[0], nil
}

// TrashField moves a field to the trash. Its column and values stay in place
// until the trash entry is purged.
func (s *Service) TrashField(ctx context.Context, actor auth.Actor, fieldID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, tableOfField(ctx, tx, fieldID))
		if err != nil {
			return err
		}
		if _, err := s.authorize(ctx, tx, actor, t, authz.ActionSchemaDelete); err != nil {
			return err
		}
		field, ok := t.Field(fieldID)
		if !ok {
			return kernel.NotFound("field")
		}
		if err := refuseConverting(field); err != nil {
			return err
		}
		if err := refuseStorageField(t, field.ID); err != nil { // M7-D07
			return err
		}
		// Fields that read this one would compute from nothing.
		if err := s.refuseReadersOnTrash(ctx, tx, t, field); err != nil {
			return err
		}
		if field.Unique {
			if err := dropUniqueIndex(ctx, tx, t.SchemaName, field.ID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.fields
			SET deleted_at = now(), deleted_by = $2, is_primary = FALSE
			WHERE id = $1`, field.ID, actor.UserID); err != nil {
			return fmt.Errorf("tables: trash field: %w", err)
		}
		if err := trash.Add(ctx, tx, t.WorkspaceID, actor, trash.Entry{
			Kind: trash.KindField, ObjectID: field.ID, ParentID: &t.ID, Label: field.Name,
		}); err != nil {
			return err
		}
		return s.fieldChanged(ctx, tx, actor, t, audit.FieldTrash, field)
	})
}

func (s *Service) restoreField(ctx context.Context, tx pgx.Tx, snap trash.Snapshot) error {
	var (
		tableID  uuid.UUID
		baseID   uuid.UUID
		name     string
		physical string
		isUnique bool
	)
	err := tx.QueryRow(ctx, `
		SELECT f.table_id, t.base_id, f.name, f.physical_name, f.is_unique
		FROM deskdb.fields f JOIN deskdb.tables t ON t.id = f.table_id
		WHERE f.id = $1`, snap.ObjectID).
		Scan(&tableID, &baseID, &name, &physical, &isUnique)
	if errors.Is(err, pgx.ErrNoRows) {
		return kernel.Invalid("The field no longer exists and cannot be restored.")
	}
	if err != nil {
		return fmt.Errorf("tables: restore field: %w", err)
	}
	// The base lock comes after the trash entry and before the table row,
	// the order every schema change takes.
	if err := lockBase(ctx, tx, baseID); err != nil {
		return err
	}

	// The table has to be back first, and so does its base. The state is read
	// with the table row locked, so nobody trashes or restores it in between.
	state, err := RestoreStateOf(ctx, tx, tableID)
	if err != nil {
		return err
	}
	switch {
	case state.TableGone:
		return kernel.Invalid("The field no longer exists and cannot be restored.")
	case state.TableTrashed:
		return kernel.Invalid("Restore the field's table before the field itself.")
	case state.BaseTrashed:
		return kernel.Invalid("Restore the table's base before the field itself.")
	}
	fields, err := loadFields(ctx, tx, tableID)
	if err != nil {
		return err
	}

	t, err := scanTable(tx.QueryRow(ctx, `SELECT `+tableColumns+` FROM deskdb.tables t
		JOIN deskdb.bases b ON b.id = t.base_id WHERE t.id = $1`, tableID))
	if err != nil {
		return err
	}
	if isUnique {
		if err := createUniqueIndex(ctx, tx, t, snap.ObjectID, physical); err != nil {
			return err
		}
	}
	// A link comes back only once the table it points at is back, and it drops
	// the links to records that were deleted while it was in the trash. Any
	// other computed field comes back only once everything it reads is back;
	// it is still in the trash for the graph, so a cycle it would close by
	// coming back shows up in the walk.
	if f, ok, err := linkFieldRow(ctx, tx, snap.ObjectID); err != nil {
		return err
	} else if ok {
		if _, err := s.validateLinkReferences(ctx, tx, t, s.mustType(f.Type), f.Options); err != nil {
			return err
		}
		if err := clearOrphanedLinks(ctx, tx, t, f); err != nil {
			return err
		}
	}
	if f, err := scanField(tx.QueryRow(ctx, `SELECT `+fieldColumns+` FROM deskdb.fields WHERE id = $1`, snap.ObjectID)); err != nil {
		return err
	} else if _, computed, err := s.dependenciesOf(f); err != nil {
		return err
	} else if computed {
		g, err := s.loadGraph(ctx, tx, baseID)
		if err != nil {
			return err
		}
		if err := s.checkRestorableField(ctx, tx, g, f); err != nil {
			return err
		}
	}

	// Another field may have taken the name while this one was in the trash.
	if takenName(fields, snap.ObjectID, name) {
		name = freeName(name+" (restored)", func(candidate string) bool {
			return takenName(fields, snap.ObjectID, candidate)
		})
	}
	if _, err := tx.Exec(ctx, `
		UPDATE deskdb.fields SET deleted_at = NULL, deleted_by = NULL, name = $2 WHERE id = $1`,
		snap.ObjectID, name); err != nil {
		return fmt.Errorf("tables: restore field: %w", err)
	}
	return outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: snap.WorkspaceID, Topic: outbox.TopicTable, Key: tableID, Name: outbox.EventSchemaChanged,
	})
}

func takenName(fields []Field, except uuid.UUID, name string) bool {
	for _, f := range fields {
		if f.ID != except && strings.EqualFold(f.Name, name) {
			return true
		}
	}
	return false
}

// freeName adds " 2", " 3", ... until a name is free.
func freeName(base string, isTaken func(string) bool) string {
	if !isTaken(base) {
		return base
	}
	for i := 2; i < 1000; i++ {
		candidate := fmt.Sprintf("%s %d", base, i)
		if !isTaken(candidate) {
			return candidate
		}
	}
	return base
}

func (s *Service) purgeField(ctx context.Context, tx pgx.Tx, snap trash.Snapshot) error {
	var (
		tableID  uuid.UUID
		physical string
	)
	err := tx.QueryRow(ctx,
		`SELECT table_id, physical_name FROM deskdb.fields WHERE id = $1`, snap.ObjectID).Scan(&tableID, &physical)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("tables: purge field: %w", err)
	}

	// The table may itself be in the trash; its column can still be dropped.
	t, err := scanTable(tx.QueryRow(ctx, `SELECT `+tableColumns+` FROM deskdb.tables t
		JOIN deskdb.bases b ON b.id = t.base_id WHERE t.id = $1`, tableID))
	switch {
	case kernel.AsNotFound(err):
		// The table is gone, and so is its column.
	case err != nil:
		return fmt.Errorf("tables: purge field: %w", err)
	case !isSystemColumn(physical):
		if err := s.dropFieldIndexes(ctx, tx, snap.ObjectID); err != nil { // M7-D02
			return err
		}
		stmt := sqlbuilder.New().
			SQL("ALTER TABLE ").QualIdent(t.SchemaName, t.PhysicalName).
			SQL(" DROP COLUMN ").Ident(physical).Text()
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("tables: purge field: drop column: %w", err)
		}
	}

	if _, err := tx.Exec(ctx, `DELETE FROM deskdb.fields WHERE id = $1`, snap.ObjectID); err != nil {
		return fmt.Errorf("tables: purge field: %w", err)
	}
	return outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: snap.WorkspaceID, Topic: outbox.TopicTable, Key: tableID, Name: outbox.EventSchemaChanged,
	})
}

func isSystemColumn(name string) bool {
	for _, col := range systemColumnType {
		if col == name {
			return true
		}
	}
	return false
}
