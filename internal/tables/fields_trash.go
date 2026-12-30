package tables

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/trash"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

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
		if err := s.sourceFieldTrashed(ctx, tx, t, field); err != nil { // M7-D14
			return err
		}
		// Fields that read this one would compute from nothing.
		if err := s.refuseReadersOnTrash(ctx, tx, t, field); err != nil {
			return err
		}
		if field.Unique {
			if err := s.dropUniqueIndex(ctx, tx, t, field.ID); err != nil {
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
	if err := s.CheckWritable(ctx, t); err != nil { // a conversion rewrites the table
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
	case physical != "" && !isSystemColumn(physical):
		// A field without a column (a link, a lookup) has nothing to drop.
		if err := s.beforeStorageChange(ctx, tx, t.BaseID); err != nil { // M6-A15
			return err
		}
		if err := s.dropFieldIndexes(ctx, tx, t, snap.ObjectID); err != nil { // M7-D02
			return err
		}
		if err := s.lockTableOf(ctx, tx, t); err != nil {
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
