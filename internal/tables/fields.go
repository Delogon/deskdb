package tables

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"datenbank/internal/api"
	"datenbank/internal/audit"
	"datenbank/internal/auth"
	"datenbank/internal/db"
	"datenbank/internal/db/sqlbuilder"
	"datenbank/internal/fieldtypes"
	"datenbank/internal/kernel"
	"datenbank/internal/naming"
	"datenbank/internal/outbox"
	"datenbank/internal/trash"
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
	for _, f := range existing {
		if strings.EqualFold(f.Name, name) {
			return nil, kernel.Conflict(fmt.Sprintf("A field named \"%s\" already exists.", name))
		}
	}

	physical := ""
	if typ.IsSystem() {
		for _, f := range existing {
			if f.Type == nf.Type {
				return nil, kernel.Conflict(fmt.Sprintf("The table already has a %s field.", nf.Type))
			}
		}
		physical = systemColumnType[nf.Type]
	} else {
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
	}

	ordinal := 0
	if len(existing) > 0 {
		ordinal = existing[len(existing)-1].Ordinal + 1
	}
	id := nf.ID
	if id == uuid.Nil {
		id = kernel.NewID()
	}
	field := Field{
		ID: id, TableID: t.ID, Name: name, Description: description, Type: nf.Type,
		PhysicalName: physical, Options: options, Ordinal: ordinal, IsPrimary: nf.IsPrimary,
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO datenbank.fields
			(id, table_id, physical_name, name, description, type, options, ordinal, is_primary)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		field.ID, field.TableID, field.PhysicalName, field.Name, field.Description,
		string(field.Type), field.Options, field.Ordinal, field.IsPrimary); err != nil {
		return nil, fmt.Errorf("tables: add field: %w", err)
	}
	return append(existing, field), nil
}

// AddField adds a field to a table.
func (s *Service) AddField(ctx context.Context, actor auth.Actor, tableID uuid.UUID, nf NewField) (api.Field, error) {
	var added Field
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, tableID)
		if err != nil {
			return err
		}
		if err := s.authz.RequireWorkspace(ctx, actor.UserID, t.WorkspaceID); err != nil {
			return err
		}
		fields, err := s.addFieldTx(ctx, tx, t, t.Fields, nf)
		if err != nil {
			return err
		}
		added = fields[len(fields)-1]
		return s.fieldChanged(ctx, tx, actor, t, "field.create", added)
	})
	if err != nil {
		return api.Field{}, err
	}
	return ToAPI([]Field{added})[0], nil
}

// fieldChanged records the audit event and announces that the table's fields
// changed.
func (s *Service) fieldChanged(ctx context.Context, tx pgx.Tx, actor auth.Actor, t Table, action string, f Field) error {
	if err := audit.Add(ctx, tx, audit.Entry{
		WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: action,
		ObjectType: "field", ObjectID: f.ID.String(),
		IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
		Details: map[string]any{"name": f.Name, "type": f.Type},
	}); err != nil {
		return err
	}
	return outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: t.WorkspaceID, Topic: outbox.TopicTable, Key: t.ID, Name: outbox.EventSchemaChanged,
	})
}

// FieldChanges names what a field update may change. A nil value leaves the
// field's value alone.
type FieldChanges struct {
	Name        *string
	Description *string
	Type        *fieldtypes.ID
	// Options replaces the options when not nil.
	Options json.RawMessage
}

// UpdateField changes a field's name, description, type or options.
//
// A change is refused when it would lose a stored value, such as a type the
// values do not fit. Removing a choice from a select field clears that choice
// where it was used, which is what removing it asks for.
func (s *Service) UpdateField(ctx context.Context, actor auth.Actor, fieldID uuid.UUID, changes FieldChanges) (api.Field, error) {
	var updated Field
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, tableOfField(ctx, s.pool, fieldID))
		if err != nil {
			return err
		}
		if err := s.authz.RequireWorkspace(ctx, actor.UserID, t.WorkspaceID); err != nil {
			return err
		}
		field, ok := t.Field(fieldID)
		if !ok {
			return kernel.NotFound("field")
		}
		if err := s.updateFieldTx(ctx, tx, t, &field, changes); err != nil {
			return err
		}
		updated = field
		return s.fieldChanged(ctx, tx, actor, t, "field.update", field)
	})
	if err != nil {
		return api.Field{}, err
	}
	return ToAPI([]Field{updated})[0], nil
}

// tableOfField returns the table of a field, or a zero id when the field does
// not exist or is in the trash. A zero id matches no table, so the caller
// reports the field as not found.
func tableOfField(ctx context.Context, q db.Querier, fieldID uuid.UUID) uuid.UUID {
	var tableID uuid.UUID
	_ = q.QueryRow(ctx,
		`SELECT table_id FROM datenbank.fields WHERE id = $1 AND deleted_at IS NULL`, fieldID).Scan(&tableID)
	return tableID
}

func (s *Service) updateFieldTx(ctx context.Context, tx pgx.Tx, t Table, field *Field, changes FieldChanges) error {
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

	if _, err := tx.Exec(ctx, `
		UPDATE datenbank.fields
		SET name = $2, description = $3, type = $4, options = $5, physical_name = $6
		WHERE id = $1`,
		field.ID, field.Name, field.Description, string(field.Type), field.Options, field.PhysicalName); err != nil {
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
	if s.mustType(field.Type).IsSystem() {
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

// ReorderFields sets the order of a table's fields. ids must name every live
// field of the table exactly once.
func (s *Service) ReorderFields(ctx context.Context, actor auth.Actor, tableID uuid.UUID, ids []uuid.UUID) ([]api.Field, error) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, tableID)
		if err != nil {
			return err
		}
		if err := s.authz.RequireWorkspace(ctx, actor.UserID, t.WorkspaceID); err != nil {
			return err
		}
		if err := reorder(ctx, tx, "datenbank.fields", "table_id", tableID, ids); err != nil {
			return fmt.Errorf("tables: reorder fields: %w", err)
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
	return ToAPI(t.Fields), nil
}

// TrashField moves a field to the trash. Its column and values stay in place
// until the trash entry is purged.
func (s *Service) TrashField(ctx context.Context, actor auth.Actor, fieldID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, tableOfField(ctx, s.pool, fieldID))
		if err != nil {
			return err
		}
		if err := s.authz.RequireWorkspace(ctx, actor.UserID, t.WorkspaceID); err != nil {
			return err
		}
		field, ok := t.Field(fieldID)
		if !ok {
			return kernel.NotFound("field")
		}
		if _, err := tx.Exec(ctx, `
			UPDATE datenbank.fields
			SET deleted_at = now(), deleted_by = $2, is_primary = FALSE
			WHERE id = $1`, field.ID, actor.UserID); err != nil {
			return fmt.Errorf("tables: trash field: %w", err)
		}
		if err := trash.Add(ctx, tx, t.WorkspaceID, actor, trash.Entry{
			Kind: trash.KindField, ObjectID: field.ID, ParentID: &t.ID, Label: field.Name,
		}); err != nil {
			return err
		}
		return s.fieldChanged(ctx, tx, actor, t, "field.trash", field)
	})
}

func (s *Service) restoreField(ctx context.Context, tx pgx.Tx, snap trash.Snapshot) error {
	var (
		tableID uuid.UUID
		name    string
	)
	err := tx.QueryRow(ctx,
		`SELECT table_id, name FROM datenbank.fields WHERE id = $1`, snap.ObjectID).Scan(&tableID, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return kernel.Invalid("The field no longer exists and cannot be restored.")
	}
	if err != nil {
		return fmt.Errorf("tables: restore field: %w", err)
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

	// Another field may have taken the name while this one was in the trash.
	if takenName(fields, snap.ObjectID, name) {
		name = freeName(name+" (restored)", func(candidate string) bool {
			return takenName(fields, snap.ObjectID, candidate)
		})
	}
	if _, err := tx.Exec(ctx, `
		UPDATE datenbank.fields SET deleted_at = NULL, deleted_by = NULL, name = $2 WHERE id = $1`,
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
		`SELECT table_id, physical_name FROM datenbank.fields WHERE id = $1`, snap.ObjectID).Scan(&tableID, &physical)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("tables: purge field: %w", err)
	}

	// The table may itself be in the trash; its column can still be dropped.
	t, err := scanTable(tx.QueryRow(ctx, `SELECT `+tableColumns+` FROM datenbank.tables t
		JOIN datenbank.bases b ON b.id = t.base_id WHERE t.id = $1`, tableID))
	switch {
	case kernel.AsNotFound(err):
		// The table is gone, and so is its column.
	case err != nil:
		return fmt.Errorf("tables: purge field: %w", err)
	case !isSystemColumn(physical):
		stmt := sqlbuilder.New().
			SQL("ALTER TABLE ").QualIdent(t.SchemaName, t.PhysicalName).
			SQL(" DROP COLUMN ").Ident(physical).Text()
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("tables: purge field: drop column: %w", err)
		}
	}

	if _, err := tx.Exec(ctx, `DELETE FROM datenbank.fields WHERE id = $1`, snap.ObjectID); err != nil {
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
