package comments

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/notifications"
)

// NotificationVisibility narrows what notifications may show about comments:
// a notification about a comment that was deleted, or whose record is in the
// trash, is unavailable, on top of what Base decides (the workspace role and
// the granular permissions of the table). Install it with
// notifications.Service.SetVisibility.
type NotificationVisibility struct {
	Base notifications.Visibility
}

// Visible answers for each target, in order.
func (v NotificationVisibility) Visible(ctx context.Context, q db.Querier, userID uuid.UUID, targets []notifications.Target) ([]bool, error) {
	out, err := v.Base.Visible(ctx, q, userID, targets)
	if err != nil {
		return nil, err
	}
	var ids []uuid.UUID
	for i, t := range targets {
		if out[i] && t.CommentID != uuid.Nil {
			ids = append(ids, t.CommentID)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `
		SELECT c.id FROM deskdb.record_comments c
		WHERE c.id = ANY($1) AND NOT EXISTS (
			SELECT 1 FROM deskdb.trash t WHERE t.kind = 'record' AND t.object_id = c.record_id)`, ids)
	if err != nil {
		return nil, fmt.Errorf("comments: notification visibility: %w", err)
	}
	live := map[uuid.UUID]bool{}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		live[id] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, t := range targets {
		if out[i] && t.CommentID != uuid.Nil {
			out[i] = live[t.CommentID]
		}
	}
	return out, nil
}

// FieldsVisible passes the question of which fields the user may see on to
// Base (notifications.FieldVisibility); a Base that does not know about
// fields sees them all.
func (v NotificationVisibility) FieldsVisible(ctx context.Context, q db.Querier, userID uuid.UUID, fieldIDs []uuid.UUID) (map[uuid.UUID]bool, error) {
	if fv, ok := v.Base.(notifications.FieldVisibility); ok {
		return fv.FieldsVisible(ctx, q, userID, fieldIDs)
	}
	out := make(map[uuid.UUID]bool, len(fieldIDs))
	for _, id := range fieldIDs {
		out[id] = true
	}
	return out, nil
}
