package notifications

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
)

// Visibility decides whether a user may still see what notifications are
// about. It is the one place where notification content meets permissions:
//
//   - Notify asks it before creating an entry, and creates none when the
//     answer is no;
//   - the inbox asks it every time it is read, and shows an entry the user can
//     no longer see without its title, excerpt, actor, workspace or link;
//   - the digest asks it before sending, and leaves such entries out.
//
// The default (workspaceVisibility) allows what the user's workspace role may
// read, as long as the base and table still exist outside the trash. Granular
// permissions (#47) narrow it, for example to hide a table or the field a
// comment is on, by wrapping it and installing the result with
// Service.SetVisibility. Comments (#55) and automations (#50) can extend it to
// check that the comment or automation still exists.
type Visibility interface {
	// Visible answers for each target, in order.
	Visible(ctx context.Context, q db.Querier, userID uuid.UUID, targets []Target) ([]bool, error)
}

// FieldVisibility is what a Visibility also implements when it knows about
// fields: it answers which of the fields the user may see the values of in
// clear. The inbox and the digest ask it, each time they are read, for the
// fields an entry's title and excerpt quote (Notification.TitleFields), so
// that a permission taken away or a field marked as personal data later also
// reaches entries made before (review AS3). A Visibility without it sees
// every field.
type FieldVisibility interface {
	FieldsVisible(ctx context.Context, q db.Querier, userID uuid.UUID, fieldIDs []uuid.UUID) (map[uuid.UUID]bool, error)
}

// narrowTexts replaces, in the entries that are shown (show[i]), a title or an
// excerpt that quotes a field the user may not see: the title becomes the
// table's name ("a record" without one), the excerpt is dropped.
func (s *Service) narrowTexts(ctx context.Context, q db.Querier, userID uuid.UUID, items []stored, show []bool) error {
	fv, ok := s.visibility.(FieldVisibility)
	if !ok {
		return nil
	}
	var ids []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for i, n := range items {
		if !show[i] {
			continue
		}
		for _, id := range append(slices.Clone(n.titleFields), n.excerptFields...) {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	visible, err := fv.FieldsVisible(ctx, q, userID, ids)
	if err != nil {
		return fmt.Errorf("notifications: check fields: %w", err)
	}
	all := func(fields []uuid.UUID) bool {
		for _, id := range fields {
			if !visible[id] {
				return false
			}
		}
		return true
	}
	for i := range items {
		n := &items[i]
		if !show[i] {
			continue
		}
		if !all(n.titleFields) {
			n.title = neutralTitle
			if n.tableName != nil && *n.tableName != "" {
				n.title = *n.tableName
			}
		}
		if !all(n.excerptFields) {
			n.excerpt = ""
		}
	}
	return nil
}

// neutralTitle names a record whose label the reader may not see, when its
// table is unknown.
const neutralTitle = "a record"

// WorkspaceVisibility is the default check, for a narrower one to wrap.
func WorkspaceVisibility() Visibility { return workspaceVisibility{} }

// workspaceVisibility allows a target when the user's role in its workspace
// allows reading, and its base and table are neither trashed nor gone.
type workspaceVisibility struct{}

func (workspaceVisibility) Visible(ctx context.Context, q db.Querier, userID uuid.UUID, targets []Target) ([]bool, error) {
	out := make([]bool, len(targets))
	if len(targets) == 0 {
		return out, nil
	}

	pairs := make([]authz.Membership, 0, len(targets))
	seen := map[uuid.UUID]bool{}
	var tableIDs, baseIDs []uuid.UUID
	for _, t := range targets {
		if !seen[t.WorkspaceID] {
			seen[t.WorkspaceID] = true
			pairs = append(pairs, authz.Membership{WorkspaceID: t.WorkspaceID, UserID: userID})
		}
		if t.TableID != uuid.Nil {
			tableIDs = append(tableIDs, t.TableID)
		} else if t.BaseID != uuid.Nil {
			baseIDs = append(baseIDs, t.BaseID)
		}
	}
	// The membership is read through the same querier as the rest, so a check
	// inside a transaction sees that transaction's changes.
	roles, err := authz.New(q).Roles(ctx, pairs)
	if err != nil {
		return nil, err
	}

	liveTables := map[uuid.UUID]uuid.UUID{} // table id -> its base
	if len(tableIDs) > 0 {
		rows, err := q.Query(ctx, `
			SELECT t.id, t.base_id FROM deskdb.tables t JOIN deskdb.bases b ON b.id = t.base_id
			WHERE t.id = ANY($1) AND t.deleted_at IS NULL AND b.deleted_at IS NULL`, tableIDs)
		if err != nil {
			return nil, fmt.Errorf("notifications: read tables: %w", err)
		}
		for rows.Next() {
			var id, baseID uuid.UUID
			if err := rows.Scan(&id, &baseID); err != nil {
				rows.Close()
				return nil, err
			}
			liveTables[id] = baseID
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	liveBases := map[uuid.UUID]bool{}
	if len(baseIDs) > 0 {
		rows, err := q.Query(ctx, `SELECT id FROM deskdb.bases WHERE id = ANY($1) AND deleted_at IS NULL`, baseIDs)
		if err != nil {
			return nil, fmt.Errorf("notifications: read bases: %w", err)
		}
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			liveBases[id] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	// A credential that was not signed in with two factors sees nothing of a
	// workspace that requires them, as every request to it is refused. Work
	// the server does on its own (the digest, Notify) carries no mark and is
	// not held to it.
	blocked, err := twoFactorBlocked(ctx, q, pairs)
	if err != nil {
		return nil, err
	}

	for i, t := range targets {
		if blocked[t.WorkspaceID] {
			continue
		}
		role, member := roles[authz.Membership{WorkspaceID: t.WorkspaceID, UserID: userID}]
		if !member || !authz.Can(role, authz.ActionRead) {
			continue
		}
		// A request made with an API token sees what the token reaches:
		// nothing of a workspace outside it, and in a token limited to some
		// bases nothing outside those bases (M6-A01).
		if !authz.Visible(ctx, t.WorkspaceID) {
			continue
		}
		switch {
		case t.TableID != uuid.Nil:
			baseID, live := liveTables[t.TableID]
			out[i] = live && authz.BaseVisible(ctx, t.WorkspaceID, baseID)
		case t.BaseID != uuid.Nil:
			out[i] = liveBases[t.BaseID] && authz.BaseVisible(ctx, t.WorkspaceID, t.BaseID)
		default:
			out[i] = !authz.BaseLimited(ctx, t.WorkspaceID)
		}
	}
	return out, nil
}

// twoFactorBlocked returns the workspaces the context's credential may not
// see for lack of a second factor. It is empty for an unmarked context or one
// that was signed in with two factors.
func twoFactorBlocked(ctx context.Context, q db.Querier, pairs []authz.Membership) (map[uuid.UUID]bool, error) {
	out := map[uuid.UUID]bool{}
	if twoFactor, marked := authz.TwoFactorFrom(ctx); !marked || twoFactor || len(pairs) == 0 {
		return out, nil
	}
	ids := make([]uuid.UUID, len(pairs))
	for i, p := range pairs {
		ids[i] = p.WorkspaceID
	}
	rows, err := q.Query(ctx, `SELECT id FROM deskdb.workspaces WHERE id = ANY($1) AND require_two_factor`, ids)
	if err != nil {
		return nil, fmt.Errorf("notifications: read two-factor requirements: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}
