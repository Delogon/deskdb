package tables

import (
	"context"
	"fmt"
	"strings"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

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
