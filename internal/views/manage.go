package views

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/trash"
)

type CreateOptions struct {
	Name     string
	Kind     string
	Personal bool
}

func (s *Service) Create(ctx context.Context, actor auth.Actor, tableID uuid.UUID, options CreateOptions) (api.View, error) {
	name, err := cleanName(options.Name)
	if err != nil {
		return api.View{}, err
	}
	kind := options.Kind
	switch kind {
	case "":
		kind = KindGrid
	case KindGrid, KindKanban, KindCalendar, KindGallery, KindForm, KindList, KindChart, KindTree, KindNetwork:
	default:
		return api.View{}, kernel.Invalid("Choose a supported view type.")
	}
	v := view{ID: kernel.NewID(), TableID: tableID, Kind: kind, Name: name, Config: json.RawMessage("{}")}
	if options.Personal {
		v.Owner = &actor.UserID
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.tables.GetForMetadataUpdate(ctx, tx, actor, tableID, editAction(options.Personal))
		if err != nil {
			return err
		}
		if err := checkTimeSeriesView(t, kind, nil); err != nil { // M7-D07
			return err
		}
		if err := insertView(ctx, tx, t, v); err != nil {
			return err
		}
		return auditView(ctx, tx, actor, t, audit.ViewCreate, v, nil)
	})
	if err != nil {
		return api.View{}, err
	}
	return toAPI(v), nil
}

func (s *Service) Duplicate(ctx context.Context, actor auth.Actor, viewID uuid.UUID, rawName string) (api.View, error) {
	name, err := cleanName(rawName)
	if err != nil {
		return api.View{}, err
	}
	var copy view
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.viewTable(ctx, tx, actor, viewID, true)
		if err != nil {
			return err
		}
		copy, err = readVisibleView(ctx, tx, actor, viewID)
		if err != nil {
			return err
		}
		source := copy.ID
		copy.ID, copy.Name, copy.Locked = kernel.NewID(), name, false
		if err := insertView(ctx, tx, t, copy); err != nil {
			return err
		}
		return auditView(ctx, tx, actor, t, audit.ViewDuplicate, copy, map[string]any{"from": source.String()})
	})
	if err != nil {
		return api.View{}, err
	}
	return toAPI(copy), nil
}

// auditView records an event about a view, naming its kind and whether it is
// someone's personal view.
func auditView(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, action audit.Action, v view, extra map[string]any) error {
	details := map[string]any{"name": v.Name, "kind": v.Kind, "personal": v.Owner != nil, "tableId": t.ID.String()}
	for k, val := range extra {
		details[k] = val
	}
	return audit.Record(ctx, tx, audit.Entry{
		WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: action,
		ObjectType: "view", ObjectID: v.ID.String(), Details: details,
	})
}

func insertView(ctx context.Context, tx pgx.Tx, t tables.Table, v view) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO deskdb.views (id, table_id, name, kind, owner_user_id, config, ordinal)
		SELECT $1, $2, $3, $4, $5, $6, COALESCE(max(ordinal) + 1, 0)
		FROM deskdb.views
		WHERE table_id = $2 AND owner_user_id IS NOT DISTINCT FROM $5 AND deleted_at IS NULL`,
		v.ID, v.TableID, v.Name, v.Kind, v.Owner, v.Config)
	if err != nil {
		return fmt.Errorf("views: create: %w", err)
	}
	return announce(ctx, tx, t.WorkspaceID, t.ID, v.Owner)
}

// Changes names what a view update may change. A nil value leaves it alone.
type Changes struct {
	Name   *string
	Config any
	Locked *bool
}

func (s *Service) Update(ctx context.Context, actor auth.Actor, viewID uuid.UUID, changes Changes) (api.View, error) {
	var out api.View
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.viewTable(ctx, tx, actor, viewID, false)
		if err != nil {
			return err
		}
		v, err := readVisibleView(ctx, tx, actor, viewID)
		if err != nil {
			return err
		}
		if changes.Name != nil {
			if v.Name, err = cleanName(*changes.Name); err != nil {
				return err
			}
		}
		if changes.Config != nil {
			if v.Locked {
				return kernel.Conflict("Unlock the view before changing its configuration.")
			}
			if v.Config, err = s.normalizeConfig(ctx, t, v.Kind, changes.Config); err != nil {
				return err
			}
		}
		if changes.Locked != nil {
			v.Locked = *changes.Locked
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.views SET name = $2, config = $3, locked = $4, updated_at = now()
			WHERE id = $1`, viewID, v.Name, v.Config, v.Locked); err != nil {
			return fmt.Errorf("views: update: %w", err)
		}
		out = toAPI(v)
		var changed []string
		if changes.Name != nil {
			changed = append(changed, "name")
		}
		if changes.Config != nil {
			changed = append(changed, "config")
		}
		if changes.Locked != nil {
			changed = append(changed, "locked")
		}
		if err := auditView(ctx, tx, actor, t, audit.ViewUpdate, v, map[string]any{"changed": changed}); err != nil {
			return err
		}
		return announce(ctx, tx, t.WorkspaceID, t.ID, v.Owner)
	})
	return out, err
}

// Reorder changes the order of either shared views or the current user's personal views.
func (s *Service) Reorder(ctx context.Context, actor auth.Actor, tableID uuid.UUID, personal bool, order []uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.tables.GetForMetadataUpdate(ctx, tx, actor, tableID, editAction(personal))
		if err != nil {
			return err
		}
		var owner *uuid.UUID
		if personal {
			owner = &actor.UserID
		}
		var count int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM deskdb.views WHERE table_id = $1
			  AND owner_user_id IS NOT DISTINCT FROM $2 AND deleted_at IS NULL`,
			tableID, owner).Scan(&count); err != nil {
			return fmt.Errorf("views: evaluate view order: %w", err)
		}
		if len(order) != count {
			return kernel.Conflict("The set of views changed. Reload the table and try again.")
		}
		result, err := tx.Exec(ctx, `
			UPDATE deskdb.views v SET ordinal = incoming.pos - 1
			FROM unnest($3::uuid[]) WITH ORDINALITY AS incoming(id, pos)
			WHERE v.id = incoming.id AND v.table_id = $1
			  AND v.owner_user_id IS NOT DISTINCT FROM $2 AND v.deleted_at IS NULL`, tableID, owner, order)
		if err != nil {
			return fmt.Errorf("views: reorder: %w", err)
		}
		if int(result.RowsAffected()) != count {
			return kernel.Invalid("The order must contain every view in this section exactly once.")
		}
		if err := audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: &actor.UserID, Action: audit.ViewReorder,
			ObjectType: "table", ObjectID: t.ID.String(),
			Details: map[string]any{"personal": personal},
		}); err != nil {
			return err
		}
		return announce(ctx, tx, t.WorkspaceID, t.ID, owner)
	})
}

// Trash moves the view to the trash. A table always keeps at least one shared view.
func (s *Service) Trash(ctx context.Context, actor auth.Actor, viewID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.viewTable(ctx, tx, actor, viewID, true)
		if err != nil {
			return err
		}
		v, err := readVisibleView(ctx, tx, actor, viewID)
		if err != nil {
			return err
		}
		if v.Owner == nil {
			var hasAnother bool
			if err := tx.QueryRow(ctx, `
				SELECT EXISTS (SELECT 1 FROM deskdb.views
				WHERE table_id = $1 AND deleted_at IS NULL AND owner_user_id IS NULL AND id <> $2)`,
				v.TableID, viewID).Scan(&hasAnother); err != nil {
				return fmt.Errorf("views: count: %w", err)
			}
			if !hasAnother {
				return kernel.Invalid("A table needs at least one view shared with the workspace.")
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.views SET deleted_at = now() WHERE id = $1`, viewID); err != nil {
			return fmt.Errorf("views: trash: %w", err)
		}
		if err := trash.Add(ctx, tx, t.WorkspaceID, actor, trash.Entry{
			Kind: trash.KindView, ObjectID: v.ID, ParentID: &v.TableID, OwnerID: v.Owner, Label: v.Name,
		}); err != nil {
			return err
		}
		if err := auditView(ctx, tx, actor, t, audit.ViewTrash, v, nil); err != nil {
			return err
		}
		return announce(ctx, tx, t.WorkspaceID, t.ID, v.Owner)
	})
}

// Get returns a view the actor may see: a shared view, or one of the actor's
// own personal views, in a table the actor may read.
func (s *Service) Get(ctx context.Context, actor auth.Actor, id uuid.UUID) (api.View, error) {
	v, err := scanView(s.pool.QueryRow(ctx, `
		SELECT `+viewColumns+` FROM deskdb.views WHERE id = $1 AND deleted_at IS NULL
		  AND (owner_user_id IS NULL OR owner_user_id = $2)`, id, actor.UserID))
	if errors.Is(err, pgx.ErrNoRows) {
		return api.View{}, kernel.NotFound("view")
	}
	if err != nil {
		return api.View{}, err
	}
	if _, err := s.tables.Get(ctx, actor, v.TableID, authz.ActionRead); err != nil {
		return api.View{}, err
	}
	out, err := s.narrowViews(ctx, s.pool, v.TableID, actor.UserID, []api.View{toAPI(v)})
	if err != nil {
		return api.View{}, err
	}
	return out[0], nil
}

// viewTable finds the table of a view the actor may change: a shared view
// takes ActionViewEdit, the actor's own personal view ActionPersonalViewEdit.
// lock takes the table's metadata lock for update instead of the shared one.
func (s *Service) viewTable(ctx context.Context, tx pgx.Tx, actor auth.Actor, id uuid.UUID, lock bool) (tables.Table, error) {
	var tableID uuid.UUID
	var owner *uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT table_id, owner_user_id FROM deskdb.views WHERE id = $1 AND deleted_at IS NULL
		  AND (owner_user_id IS NULL OR owner_user_id = $2)`, id, actor.UserID).Scan(&tableID, &owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return tables.Table{}, kernel.NotFound("view")
	}
	if err != nil {
		return tables.Table{}, fmt.Errorf("views: read table: %w", err)
	}
	action := editAction(owner != nil)
	if lock {
		return s.tables.GetForMetadataUpdate(ctx, tx, actor, tableID, action)
	}
	return s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, action)
}

// editAction is what changing a view takes: a personal view is the actor's
// own, so any member may change it.
func editAction(personal bool) authz.Action {
	if personal {
		return authz.ActionPersonalViewEdit
	}
	return authz.ActionViewEdit
}

func readVisibleView(ctx context.Context, tx pgx.Tx, actor auth.Actor, id uuid.UUID) (view, error) {
	return scanView(tx.QueryRow(ctx, `
		SELECT `+viewColumns+` FROM deskdb.views WHERE id = $1 AND deleted_at IS NULL
		  AND (owner_user_id IS NULL OR owner_user_id = $2) FOR UPDATE`, id, actor.UserID))
}

func announce(ctx context.Context, tx pgx.Tx, workspaceID, tableID uuid.UUID, owner *uuid.UUID) error {
	if owner != nil {
		return nil
	}
	return outbox.Add(ctx, tx, outbox.Event{
		WorkspaceID: workspaceID, Topic: outbox.TopicTable, Key: tableID, Name: outbox.EventViewsChanged,
	})
}

func (s *Service) RegisterTrash(t *trash.Service) {
	t.RegisterKind(trash.KindView, trash.Hooks{Restore: restoreView, Purge: purgeView})
}

func restoreView(ctx context.Context, tx pgx.Tx, snap trash.Snapshot) error {
	if snap.ParentID == nil {
		return kernel.NotFound("view's table")
	}
	state, err := tables.RestoreStateOf(ctx, tx, *snap.ParentID)
	if err != nil {
		return err
	}
	if state.TableGone || state.TableTrashed || state.BaseTrashed {
		return kernel.Invalid("Restore the view's table and base before restoring the view.")
	}
	result, err := tx.Exec(ctx, `
		UPDATE deskdb.views AS v
		SET deleted_at = NULL, updated_at = now(), ordinal = (
			SELECT COALESCE(max(other.ordinal) + 1, 0) FROM deskdb.views other
			WHERE other.table_id = v.table_id AND other.owner_user_id IS NOT DISTINCT FROM v.owner_user_id
			  AND other.deleted_at IS NULL
		)
		WHERE v.id = $1 AND v.table_id = $2 AND v.deleted_at IS NOT NULL
		  AND v.owner_user_id IS NOT DISTINCT FROM $3`, snap.ObjectID, *snap.ParentID, snap.OwnerID)
	if err != nil {
		return fmt.Errorf("views: restore: %w", err)
	}
	if result.RowsAffected() == 0 {
		return kernel.NotFound("view")
	}
	return announce(ctx, tx, snap.WorkspaceID, *snap.ParentID, snap.OwnerID)
}

func purgeView(ctx context.Context, tx pgx.Tx, snap trash.Snapshot) error {
	if _, err := tx.Exec(ctx, `
		DELETE FROM deskdb.views WHERE id = $1 AND deleted_at IS NOT NULL
		  AND owner_user_id IS NOT DISTINCT FROM $2`, snap.ObjectID, snap.OwnerID); err != nil {
		return fmt.Errorf("views: purge: %w", err)
	}
	return nil
}
