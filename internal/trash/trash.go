// Package trash keeps deleted things until they are restored or purged.
//
// Moving something to the trash is a small change in metadata. The data itself
// stays where it is until the trash entry is purged, so restoring is quick and
// loses nothing.
package trash

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Kinds of things that can be in the trash.
const (
	KindBase   = "base"
	KindTable  = "table"
	KindField  = "field"
	KindRecord = "record"
	KindView   = "view"
	KindPage   = "page"
)

// Entry describes something that was just deleted. Data is whatever the owner
// of the kind needs to restore or purge it.
type Entry struct {
	Kind     string
	ObjectID uuid.UUID
	// ParentID names the thing it belonged to: the workspace of a base, the
	// base of a table or page, the table of a field or record.
	ParentID *uuid.UUID
	// OwnerID limits a personal entry to its owner.
	OwnerID *uuid.UUID
	Label   string
	Data    json.RawMessage
}

// Snapshot is a trash entry as read back.
type Snapshot struct {
	WorkspaceID uuid.UUID
	Entry
	DeletedBy uuid.UUID
	DeletedAt time.Time
}

// Hooks restore and purge one kind of thing. The module that owns the kind
// registers them; both run inside the transaction of the request.
type Hooks struct {
	Restore func(ctx context.Context, tx pgx.Tx, snap Snapshot) error
	Purge   func(ctx context.Context, tx pgx.Tx, snap Snapshot) error
}

// Add puts something in the trash. Call it inside the transaction that marks
// the thing deleted. Deleting the same thing again replaces its entry.
func Add(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID, actor auth.Actor, e Entry) error {
	data := e.Data
	if len(data) == 0 {
		data = json.RawMessage("{}")
	}
	if !json.Valid(data) {
		return fmt.Errorf("trash: snapshot of %s %s is not JSON", e.Kind, e.ObjectID)
	}
	var parent *uuid.UUID
	if e.ParentID != nil {
		p := *e.ParentID
		parent = &p
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO deskdb.trash
			(workspace_id, kind, object_id, parent_id, label, snapshot, deleted_by, owner_user_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (kind, object_id) DO UPDATE
		SET workspace_id = EXCLUDED.workspace_id,
		    parent_id    = EXCLUDED.parent_id,
		    label        = EXCLUDED.label,
		    snapshot     = EXCLUDED.snapshot,
		    deleted_by   = EXCLUDED.deleted_by,
		    owner_user_id = EXCLUDED.owner_user_id,
		    deleted_at   = now()`,
		workspaceID, e.Kind, e.ObjectID, parent, kernel.ClipBytes(e.Label, maxLabel), data, actor.UserID, e.OwnerID)
	if err != nil {
		return fmt.Errorf("trash: add %s %s: %w", e.Kind, e.ObjectID, err)
	}
	return nil
}

// Remove drops a trash entry, when the owner of the kind restored the thing
// itself.
func Remove(ctx context.Context, tx pgx.Tx, kind string, objectID uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM deskdb.trash WHERE kind = $1 AND object_id = $2`, kind, objectID)
	if err != nil {
		return fmt.Errorf("trash: remove %s %s: %w", kind, objectID, err)
	}
	return nil
}

// maxLabel bounds the label of a trash entry, in bytes.
const maxLabel = 256

// ManyEntry is one of many objects of one kind and parent put in the trash
// together.
type ManyEntry struct {
	ObjectID uuid.UUID
	Label    string
	Data     json.RawMessage
}

// AddMany puts many objects of one kind and parent in the trash with one
// statement, and returns their trash ids in the order of entries. Call it
// inside the transaction that deletes them.
func AddMany(ctx context.Context, tx pgx.Tx, workspaceID uuid.UUID, actor auth.Actor, kind string, parentID uuid.UUID, entries []ManyEntry) ([]uuid.UUID, error) {
	ids := make([]uuid.UUID, len(entries))
	labels := make([]string, len(entries))
	data := make([]string, len(entries))
	for i, e := range entries {
		ids[i], labels[i], data[i] = e.ObjectID, kernel.ClipBytes(e.Label, maxLabel), string(e.Data)
	}
	rows, err := tx.Query(ctx, `
		INSERT INTO deskdb.trash
			(workspace_id, kind, object_id, parent_id, label, snapshot, deleted_by)
		SELECT $1, $2, r.id, $3, r.label, r.data, $4
		FROM unnest($5::uuid[], $6::text[], $7::jsonb[]) AS r(id, label, data)
		RETURNING id`,
		pgx.QueryExecModeDescribeExec, workspaceID, kind, parentID, actor.UserID, ids, labels, data)
	if err != nil {
		return nil, fmt.Errorf("trash: add %d %ss: %w", len(entries), kind, err)
	}
	trashIDs, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("trash: add %d %ss: %w", len(entries), kind, err)
	}
	return trashIDs, nil
}

// Service lists the trash and routes restore and purge to the right module.
type Service struct {
	pool  *pgxpool.Pool
	authz *authz.Service
	hooks map[string]Hooks
	// narrow leaves out of a listing, or blanks, what the user may not see
	// of the entries (M6-A19: the label of a record whose primary field is
	// personal data, the entry of a personal field).
	narrow ListNarrower
}

// ListNarrower narrows trash entries to what a user may see of them.
type ListNarrower func(ctx context.Context, q db.Querier, userID uuid.UUID, items []api.TrashItem) ([]api.TrashItem, error)

// SetListNarrower installs the check that narrows every listing and every
// answer that names a trash entry. Call it while the app is built.
func (s *Service) SetListNarrower(n ListNarrower) { s.narrow = n }

// narrowed applies the installed check.
func (s *Service) narrowed(ctx context.Context, q db.Querier, userID uuid.UUID, items []api.TrashItem) ([]api.TrashItem, error) {
	if s.narrow == nil || len(items) == 0 {
		return items, nil
	}
	return s.narrow(ctx, q, userID, items)
}

// New creates the service. Register every kind before serving requests.
func New(pool *pgxpool.Pool, authzSvc *authz.Service) *Service {
	return &Service{pool: pool, authz: authzSvc, hooks: map[string]Hooks{}}
}

// RegisterKind wires the hooks of one kind. Registering a kind twice panics.
func (s *Service) RegisterKind(kind string, hooks Hooks) {
	if _, dup := s.hooks[kind]; dup {
		panic("trash: kind registered twice: " + kind)
	}
	if hooks.Restore == nil || hooks.Purge == nil {
		panic("trash: kind " + kind + " needs both hooks")
	}
	s.hooks[kind] = hooks
}

// visibleToMember is the condition, on the trash entry tr, that granular
// permissions let the member $2 see it (docs/PERMISSIONS.md): a table hidden
// from the member's role in its base hides its own entry and those of its
// fields, records and views; a field rule that hides a field hides the
// field's entry. A page of chosen roles is hidden from the other roles, as
// authz.PageVisible says. Owners and admins see everything.
const visibleToMember = `NOT EXISTS (
		SELECT 1 FROM deskdb.tables ht
		JOIN deskdb.memberships m
		  ON m.user_id = $2 AND m.workspace_id = tr.workspace_id
		 AND m.role IN ('editor', 'commenter', 'viewer')
		LEFT JOIN deskdb.base_roles br
		  ON br.base_id = ht.base_id AND br.workspace_id = m.workspace_id AND br.user_id = m.user_id
		WHERE ht.id = CASE WHEN tr.kind = 'table' THEN tr.object_id
		                   WHEN tr.kind IN ('field', 'record', 'view') THEN tr.parent_id END
		  AND (EXISTS (SELECT 1 FROM deskdb.table_access ta
		               WHERE ta.table_id = ht.id AND ta.role = COALESCE(br.role, m.role))
		    OR (tr.kind = 'field' AND EXISTS (SELECT 1 FROM deskdb.field_access fa
		               WHERE fa.field_id = tr.object_id AND fa.access = 'hide'
		                 AND fa.role = COALESCE(br.role, m.role)))))
	AND NOT EXISTS (
		SELECT 1 FROM deskdb.pages hp
		JOIN deskdb.memberships m
		  ON m.user_id = $2 AND m.workspace_id = tr.workspace_id
		 AND m.role IN ('editor', 'commenter', 'viewer')
		LEFT JOIN deskdb.base_roles br
		  ON br.base_id = hp.base_id AND br.workspace_id = m.workspace_id AND br.user_id = m.user_id
		WHERE tr.kind = 'page' AND hp.id = tr.object_id AND hp.access = 'roles'
		  AND hp.created_by IS DISTINCT FROM $2
		  AND NOT EXISTS (SELECT 1 FROM deskdb.page_access pa
		                  WHERE pa.page_id = hp.id AND pa.role = COALESCE(br.role, m.role)))`

// List returns the trash of a workspace, most recent first.
func (s *Service) List(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID) ([]api.TrashItem, error) {
	if err := s.authz.Check(ctx, actor.UserID, workspaceID, authz.ActionRead); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, kind, object_id, parent_id, label, deleted_at
		FROM deskdb.trash tr
		WHERE workspace_id = $1 AND (owner_user_id IS NULL OR owner_user_id = $2)
		  AND `+visibleToMember+`
		ORDER BY deleted_at DESC
		LIMIT 500`, workspaceID, actor.UserID)
	if err != nil {
		return nil, fmt.Errorf("trash: list: %w", err)
	}
	defer rows.Close()

	items := make([]api.TrashItem, 0, 16)
	for rows.Next() {
		var it api.TrashItem
		if err := rows.Scan(&it.ID, &it.Kind, &it.ObjectID, &it.ParentID, &it.Label, &it.DeletedAt); err != nil {
			return nil, fmt.Errorf("trash: list: %w", err)
		}
		it.DeletedAt = it.DeletedAt.UTC()
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return s.narrowed(ctx, s.pool, actor.UserID, items)
}

// ListBase returns what of one base is in the trash: its tables and pages, and the
// fields, records and views inside them. The base itself is not included; a
// base in the trash is reached from its workspace.
func (s *Service) ListBase(ctx context.Context, actor auth.Actor, baseID uuid.UUID) ([]api.TrashItem, error) {
	var workspaceID uuid.UUID
	err := s.pool.QueryRow(ctx,
		`SELECT workspace_id FROM deskdb.bases WHERE id = $1`, baseID).Scan(&workspaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, kernel.NotFound("base")
	}
	if err != nil {
		return nil, fmt.Errorf("trash: read base: %w", err)
	}
	if err := s.authz.CheckIn(ctx, actor.UserID, workspaceID, baseID, authz.ActionRead); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, kind, object_id, parent_id, label, deleted_at
		FROM deskdb.trash tr
		WHERE workspace_id = $1 AND (owner_user_id IS NULL OR owner_user_id = $2)
		  AND `+visibleToMember+`
		  AND ((kind IN ('table', 'page') AND parent_id = $3)
		    OR (kind IN ('field', 'record', 'view')
		        AND parent_id IN (SELECT id FROM deskdb.tables WHERE base_id = $3)))
		ORDER BY deleted_at DESC
		LIMIT 500`, workspaceID, actor.UserID, baseID)
	if err != nil {
		return nil, fmt.Errorf("trash: list base: %w", err)
	}
	defer rows.Close()

	items := make([]api.TrashItem, 0, 16)
	for rows.Next() {
		var it api.TrashItem
		if err := rows.Scan(&it.ID, &it.Kind, &it.ObjectID, &it.ParentID, &it.Label, &it.DeletedAt); err != nil {
			return nil, fmt.Errorf("trash: list base: %w", err)
		}
		it.DeletedAt = it.DeletedAt.UTC()
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return s.narrowed(ctx, s.pool, actor.UserID, items)
}

// Restore puts one thing back and describes it.
func (s *Service) Restore(ctx context.Context, actor auth.Actor, trashID uuid.UUID) (api.TrashItem, error) {
	var item api.TrashItem
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		snap, err := lock(ctx, tx, actor.UserID, trashID)
		if err != nil {
			return err
		}
		item, err = s.restoreLocked(ctx, tx, actor, trashID, snap)
		return err
	})
	return item, err
}

// RestoreRecords rolls back the entire batch if any entry cannot be restored.
func (s *Service) RestoreRecords(ctx context.Context, actor auth.Actor, tableID uuid.UUID, trashIDs []uuid.UUID) ([]api.TrashItem, error) {
	if len(trashIDs) == 0 || len(trashIDs) > 500 {
		return nil, kernel.Invalid("Restore between 1 and 500 records in one request.")
	}
	ids := slices.Clone(trashIDs)
	// Transactions that overlap take locks in the same order.
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	items := make([]api.TrashItem, 0, len(ids))
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Lock the full batch before any restore hook takes the table lock.
		snapshots := make([]Snapshot, 0, len(ids))
		for i, id := range ids {
			if i > 0 && ids[i-1] == id {
				return kernel.Invalid("The same record was requested more than once.")
			}
			snap, err := lock(ctx, tx, actor.UserID, id)
			if err != nil {
				return err
			}
			if snap.Kind != KindRecord || snap.ParentID == nil || *snap.ParentID != tableID {
				return kernel.NotFound("record trash entry")
			}
			snapshots = append(snapshots, snap)
		}
		for i, snap := range snapshots {
			item, err := s.restoreLocked(ctx, tx, actor, ids[i], snap)
			if err != nil {
				return err
			}
			items = append(items, item)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return items, nil
}

func (s *Service) restoreLocked(ctx context.Context, tx pgx.Tx, actor auth.Actor, trashID uuid.UUID, snap Snapshot) (api.TrashItem, error) {
	if err := checkRestore(ctx, tx, actor, snap); err != nil {
		return api.TrashItem{}, err
	}
	hooks, ok := s.hooks[snap.Kind]
	if !ok {
		return api.TrashItem{}, kernel.Invalid("This kind of object cannot be restored.")
	}
	if err := restoreEntry(ctx, tx, actor, snap, hooks.Restore); err != nil {
		return api.TrashItem{}, err
	}
	item := api.TrashItem{
		ID: trashID, Kind: snap.Kind, ObjectID: snap.ObjectID,
		ParentID: snap.ParentID, Label: snap.Label, DeletedAt: snap.DeletedAt,
	}
	kept, err := s.narrowed(ctx, tx, actor.UserID, []api.TrashItem{item})
	if err != nil {
		return api.TrashItem{}, err
	}
	if len(kept) == 0 {
		item.Label = ""
		return item, nil
	}
	return kept[0], nil
}

// restoreEntry puts one locked entry back with the restore hook of its kind,
// drops the entry and audits the restore.
func restoreEntry(ctx context.Context, tx pgx.Tx, actor auth.Actor, snap Snapshot, restore func(context.Context, pgx.Tx, Snapshot) error) error {
	if err := restore(ctx, tx, snap); err != nil {
		return err
	}
	if err := Remove(ctx, tx, snap.Kind, snap.ObjectID); err != nil {
		return err
	}
	return audit.Add(ctx, tx, audit.Entry{
		WorkspaceID: &snap.WorkspaceID, ActorID: &actor.UserID, Action: audit.TrashRestore,
		ObjectType: snap.Kind, ObjectID: snap.ObjectID.String(),
		IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
		Details: snap.auditDetails(),
	})
}

// RestoreObjectsTx puts back objects of one kind and parent inside a larger
// change that its caller owns and has checked the actor's rights for (an
// undo). restore is the kind's own restore hook. The entries are locked in
// the order of their object ids before any is restored; each is then
// restored, dropped and audited as Restore does. An object that is no longer
// in the trash makes it refuse them all.
func RestoreObjectsTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, kind string, parentID uuid.UUID, objectIDs []uuid.UUID, restore func(context.Context, pgx.Tx, Snapshot) error) error {
	rows, err := tx.Query(ctx, `SELECT `+entryColumns+`
		FROM deskdb.trash tr WHERE kind = $1 AND parent_id = $2 AND object_id = ANY($3)
		ORDER BY object_id FOR UPDATE`, kind, parentID, objectIDs)
	if err != nil {
		return fmt.Errorf("trash: lock %ss: %w", kind, err)
	}
	snaps, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Snapshot, error) { return scanEntry(row) })
	if err != nil {
		return fmt.Errorf("trash: lock %ss: %w", kind, err)
	}
	if len(snaps) != len(objectIDs) {
		return kernel.Conflict(fmt.Sprintf("A %s is no longer in the trash.", kind))
	}
	for _, snap := range snaps {
		if err := restoreEntry(ctx, tx, actor, snap, restore); err != nil {
			return err
		}
	}
	return nil
}

// checkRestore checks that the actor's role may restore the entry. A thing
// in a base is restored with the actor's role in that base, which replaces
// their workspace role there. Restoring a table, field or page changes the
// structure of the base, so it is refused while rules narrow the actor.
func checkRestore(ctx context.Context, tx pgx.Tx, actor auth.Actor, snap Snapshot) error {
	az := authz.New(tx)
	action := snap.action(authz.ActionTrashRestore)
	baseID, err := snapshotBase(ctx, tx, snap)
	if err != nil {
		return err
	}
	if baseID == uuid.Nil {
		return az.Check(ctx, actor.UserID, snap.WorkspaceID, action)
	}
	m, err := az.RequireIn(ctx, actor.UserID, snap.WorkspaceID, baseID, action)
	if err != nil {
		return err
	}
	if snap.Kind == KindTable || snap.Kind == KindField || snap.Kind == KindPage {
		rules, err := az.RulesIn(ctx, baseID, m.Role)
		if err != nil {
			return err
		}
		if !rules.Empty() {
			return authz.RestrictedForbidden()
		}
		// A member who may not see personal data cannot change the
		// structure of a base that holds some (M6-A19).
		if !authz.SeesPersonal(ctx, m) {
			flagged, err := az.PersonalFlagged(ctx, baseID)
			if err != nil {
				return err
			}
			if flagged {
				return authz.PersonalStructureForbidden(ctx, m)
			}
		}
	}
	return nil
}

// snapshotBase returns the base an object in the trash belonged to, or the
// nil id for an object that is not inside a base (a base itself).
func snapshotBase(ctx context.Context, tx pgx.Tx, snap Snapshot) (uuid.UUID, error) {
	var baseID uuid.UUID
	switch {
	case snap.Kind == KindBase || snap.ParentID == nil:
	case snap.Kind == KindTable, snap.Kind == KindPage:
		baseID = *snap.ParentID
	default:
		err := tx.QueryRow(ctx, `SELECT base_id FROM deskdb.tables WHERE id = $1`, *snap.ParentID).Scan(&baseID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, fmt.Errorf("trash: read the base of %s %s: %w", snap.Kind, snap.ObjectID, err)
		}
	}
	return baseID, nil
}

// Purge deletes one thing for good.
func (s *Service) Purge(ctx context.Context, actor auth.Actor, trashID uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		snap, err := lock(ctx, tx, actor.UserID, trashID)
		if err != nil {
			return err
		}
		purge := snap.action(authz.ActionTrashPurge)
		baseID, err := snapshotBase(ctx, tx, snap)
		if err != nil {
			return err
		}
		if baseID == uuid.Nil && snap.Kind == KindBase {
			baseID = snap.ObjectID
		}
		if baseID != uuid.Nil {
			err = s.authz.CheckIn(ctx, actor.UserID, snap.WorkspaceID, baseID, purge)
		} else {
			err = s.authz.Check(ctx, actor.UserID, snap.WorkspaceID, purge)
		}
		if err != nil {
			return err
		}
		hooks, ok := s.hooks[snap.Kind]
		if !ok {
			return kernel.Invalid("This kind of object cannot be purged.")
		}
		if err := hooks.Purge(ctx, tx, snap); err != nil {
			return err
		}
		if err := Remove(ctx, tx, snap.Kind, snap.ObjectID); err != nil {
			return err
		}
		return audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &snap.WorkspaceID, ActorID: &actor.UserID, Action: audit.TrashPurge,
			ObjectType: snap.Kind, ObjectID: snap.ObjectID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: snap.auditDetails(),
		})
	})
}

// action is what restoring or purging the entry takes. Only its owner sees a
// personal entry, such as a personal view, and anyone may manage their own.
func (snap Snapshot) action(shared authz.Action) authz.Action {
	if snap.OwnerID != nil {
		return authz.ActionPersonalViewEdit
	}
	return shared
}

// lock reads a trash entry and locks it, so two requests cannot restore or
// purge the same thing at once.
func lock(ctx context.Context, tx pgx.Tx, userID, trashID uuid.UUID) (Snapshot, error) {
	snap, err := scanEntry(tx.QueryRow(ctx, `SELECT `+entryColumns+`
		FROM deskdb.trash tr
		WHERE id = $1 AND (owner_user_id IS NULL OR owner_user_id = $2)
		  AND `+visibleToMember+`
		FOR UPDATE OF tr`, trashID, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Snapshot{}, kernel.NotFound("trash entry")
	}
	if err != nil {
		return Snapshot{}, fmt.Errorf("trash: read entry: %w", err)
	}
	return snap, nil
}

// entryColumns are the columns of a trash entry that scanEntry reads.
const entryColumns = `workspace_id, kind, object_id, parent_id, label, snapshot, deleted_by, deleted_at, owner_user_id`

func scanEntry(row pgx.Row) (Snapshot, error) {
	var snap Snapshot
	err := row.Scan(&snap.WorkspaceID, &snap.Kind, &snap.ObjectID, &snap.ParentID, &snap.Label,
		&snap.Data, &snap.DeletedBy, &snap.DeletedAt, &snap.OwnerID)
	return snap, err
}

// auditDetails names the entry in its audit event. A record's label is one of
// its values, which the audit log does not keep; its history has it. The name of
// something personal, such as a draft page, is its owner's alone.
func (snap Snapshot) auditDetails() map[string]any {
	if snap.Kind == "record" || snap.OwnerID != nil {
		return nil
	}
	return map[string]any{"label": snap.Label}
}
