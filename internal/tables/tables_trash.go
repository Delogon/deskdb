package tables

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/trash"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Trash moves a table to the trash. Its rows stay in place until the trash
// entry is purged.
func (s *Service) Trash(ctx context.Context, actor auth.Actor, tableID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.locked(ctx, tx, tableID)
		if err != nil {
			return err
		}
		if _, err := s.authorize(ctx, tx, actor, t, authz.ActionSchemaDelete); err != nil {
			return err
		}
		if err := s.sourceTrashed(ctx, tx, t); err != nil { // M7-D14
			return err
		}
		// A table that live fields of other tables link to, or read fields of,
		// cannot leave while they exist: they would compute from records
		// nobody can see.
		if err := s.refuseReadersOnTableTrash(ctx, tx, t); err != nil {
			return err
		}
		if err := trashTable(ctx, tx, t, actor); err != nil {
			return err
		}
		return audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: audit.TableTrash,
			ObjectType: "table", ObjectID: tableID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{"name": t.Name},
		})
	})
}

func trashTable(ctx context.Context, tx pgx.Tx, t Table, actor auth.Actor) error {
	if _, err := tx.Exec(ctx,
		`UPDATE deskdb.tables SET deleted_at = now(), deleted_by = $2 WHERE id = $1`,
		t.ID, actor.UserID); err != nil {
		return fmt.Errorf("tables: trash: %w", err)
	}
	if err := trash.Add(ctx, tx, t.WorkspaceID, actor, trash.Entry{
		Kind: trash.KindTable, ObjectID: t.ID, ParentID: &t.BaseID,
		Label: t.Name, Data: json.RawMessage(`{}`),
	}); err != nil {
		return err
	}
	return outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: t.WorkspaceID, Topic: outbox.TopicBase, Key: t.BaseID, Name: outbox.EventBaseChanged,
	})
}

// RegisterTrash wires restore and purge of tables into the trash service.
func (s *Service) RegisterTrash(t *trash.Service) {
	t.RegisterKind(trash.KindTable, trash.Hooks{Restore: s.restoreTable, Purge: s.purgeTable})
	t.RegisterKind(trash.KindField, trash.Hooks{Restore: s.restoreField, Purge: s.purgeField})
}

func (s *Service) restoreTable(ctx context.Context, tx pgx.Tx, snap trash.Snapshot) error {
	// The base lock comes after the trash entry and before the table row,
	// the order every schema change takes.
	if snap.ParentID == nil {
		return fmt.Errorf("tables: restore: trash entry of table %s has no base", snap.ObjectID)
	}
	if err := lockBase(ctx, tx, *snap.ParentID); err != nil {
		return err
	}
	state, err := RestoreStateOf(ctx, tx, snap.ObjectID)
	if err != nil {
		return err
	}
	switch {
	case state.TableGone:
		return kernel.Invalid("The table no longer exists and cannot be restored.")
	case state.BaseTrashed:
		return kernel.Invalid("Restore the table's base before the table itself.")
	}
	var blocked bool
	if err := tx.QueryRow(ctx, `SELECT write_block IS NOT NULL FROM deskdb.tables WHERE id = $1`, snap.ObjectID).Scan(&blocked); err != nil {
		return fmt.Errorf("tables: restore: %w", err)
	}
	if blocked { // a job rewrites the table (a conversion)
		return kernel.Conflict("This table is being rewritten by a job. Restore it once the job has ended.")
	}
	if _, err := tx.Exec(ctx,
		`UPDATE deskdb.tables SET deleted_at = NULL, deleted_by = NULL WHERE id = $1`, snap.ObjectID); err != nil {
		return fmt.Errorf("tables: restore: %w", err)
	}
	// The table is live again for the rest of the transaction, so the graph
	// sees its fields. A link that points at a table still in the trash
	// cannot come back yet; the rollback undoes the restore.
	g, err := s.loadGraph(ctx, tx, *snap.ParentID)
	if err != nil {
		return err
	}
	if err := s.checkRestorableTable(ctx, tx, g, snap.ObjectID); err != nil {
		return err
	}
	return outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: snap.WorkspaceID, Topic: outbox.TopicBase, Key: *snap.ParentID,
		Name: outbox.EventBaseChanged,
	})
}

// RestoreState says what keeps a table from being visible: its own trash
// entry, its base's, or being gone for good. Things inside a table, its fields
// and records, can only be restored once the table is visible again.
//
// The table's row is locked for the rest of the transaction, so nobody trashes
// or restores it while the caller acts on the answer.
type RestoreState struct {
	// TableGone reports that the table was purged. Nothing of it is left.
	TableGone    bool
	TableTrashed bool
	BaseTrashed  bool
}

// RestoreStateOf reads the RestoreState of a table. The caller runs inside a
// transaction.
func RestoreStateOf(ctx context.Context, q db.Querier, tableID uuid.UUID) (RestoreState, error) {
	var state RestoreState
	err := q.QueryRow(ctx, `
		SELECT t.deleted_at IS NOT NULL, b.deleted_at IS NOT NULL
		FROM deskdb.tables t
		JOIN deskdb.bases b ON b.id = t.base_id
		WHERE t.id = $1
		FOR UPDATE OF t`, tableID).Scan(&state.TableTrashed, &state.BaseTrashed)
	if errors.Is(err, pgx.ErrNoRows) {
		state = RestoreState{TableGone: true}
		return state, nil
	}
	if err != nil {
		return state, fmt.Errorf("tables: read restore state: %w", err)
	}
	return state, nil
}

func (s *Service) purgeTable(ctx context.Context, tx pgx.Tx, snap trash.Snapshot) error {
	var schemaName, physical string
	err := tx.QueryRow(ctx,
		`SELECT b.schema_name, t.physical_name FROM deskdb.tables t
		 JOIN deskdb.bases b ON b.id = t.base_id WHERE t.id = $1`, snap.ObjectID).
		Scan(&schemaName, &physical)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("tables: purge: %w", err)
	}
	if err := s.beforeStorageChange(ctx, tx, *snap.ParentID); err != nil { // M6-A15
		return err
	}
	drop, _ := sqlbuilder.New().SQL("DROP TABLE ").QualIdent(schemaName, physical).Build()
	if _, err := tx.Exec(ctx, drop); err != nil {
		return fmt.Errorf("tables: purge: drop table: %w", err)
	}
	// Fields and views go with the table.
	if _, err := tx.Exec(ctx, `DELETE FROM deskdb.tables WHERE id = $1`, snap.ObjectID); err != nil {
		return fmt.Errorf("tables: purge: %w", err)
	}
	// So do the trash entries of its fields and records.
	if _, err := tx.Exec(ctx, `
		DELETE FROM deskdb.trash
		WHERE kind IN ('field', 'record', 'view') AND parent_id = $1`, snap.ObjectID); err != nil {
		return fmt.Errorf("tables: purge: trash: %w", err)
	}
	return outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: snap.WorkspaceID, Topic: outbox.TopicBase, Key: *snap.ParentID,
		Name: outbox.EventBaseChanged,
	})
}

// refuseWhileRestoring refuses a write to a table of a base that is being
// restored from a snapshot (#84). The restore marks the base before it takes
// its locks; a marker older than an hour belongs to a restore that died.
func refuseWhileRestoring(ctx context.Context, q db.Querier, tableID uuid.UUID) error {
	return refuseRestoring(ctx, q, `(SELECT base_id FROM deskdb.tables WHERE id = $1)`, tableID)
}

// RefuseWhileRestoring is the same for a change to something else in the base.
func RefuseWhileRestoring(ctx context.Context, q db.Querier, baseID uuid.UUID) error {
	return refuseRestoring(ctx, q, `$1`, baseID)
}

func refuseRestoring(ctx context.Context, q db.Querier, base string, id uuid.UUID) error {
	var restoring bool
	err := q.QueryRow(ctx, `
		SELECT coalesce(restore_started_at > now() - interval '1 hour', false)
		FROM deskdb.bases WHERE id = `+base, id).Scan(&restoring)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("tables: check restore: %w", err)
	}
	if restoring {
		return kernel.Conflict("This base is being restored from a snapshot, so it cannot be edited right now. Try again in a moment.")
	}
	return nil
}
