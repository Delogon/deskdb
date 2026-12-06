package permissions

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/notifications"
	"github.com/Delogon/deskdb/internal/tables"
)

// NotificationVisibility narrows what notifications may show to what the
// recipient's role may see in the base: a notification about a table that
// is hidden from them, or about a record in it, is not created, is shown
// without its content in the inbox, and is left out of the digest.
// Install it with notifications.Service.SetVisibility.
type NotificationVisibility struct {
	// Base is the check it narrows, usually notifications.WorkspaceVisibility.
	Base   notifications.Visibility
	Tables *tables.Service
}

// Visible answers for each target, in order.
func (v NotificationVisibility) Visible(ctx context.Context, q db.Querier, userID uuid.UUID, targets []notifications.Target) ([]bool, error) {
	out, err := v.Base.Visible(ctx, q, userID, targets)
	if err != nil {
		return nil, err
	}
	seen := map[uuid.UUID]bool{}
	for i, t := range targets {
		if !out[i] || t.TableID == uuid.Nil {
			continue
		}
		visible, asked := seen[t.TableID]
		if !asked {
			vis, err := v.Tables.Visibility(ctx, q, userID, t.TableID)
			if err != nil {
				return nil, err
			}
			visible = vis.Table
			seen[t.TableID] = visible
		}
		out[i] = visible
	}
	return out, nil
}

// FieldsVisible answers which of the fields the user may see the values of
// in clear, as their role, the rules and personal data decide today: a field
// hidden from them, given to them only in a reduced form, of a table they
// cannot see, or gone, is not. The inbox and the digest ask it for the
// fields a notification's texts quote (notifications.FieldVisibility).
func (v NotificationVisibility) FieldsVisible(ctx context.Context, q db.Querier, userID uuid.UUID, fieldIDs []uuid.UUID) (map[uuid.UUID]bool, error) {
	out := make(map[uuid.UUID]bool, len(fieldIDs))
	if len(fieldIDs) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `
		SELECT f.id, f.table_id FROM deskdb.fields f
		WHERE f.id = ANY($1) AND f.deleted_at IS NULL`, fieldIDs)
	if err != nil {
		return nil, fmt.Errorf("permissions: tables of fields: %w", err)
	}
	tableOf := map[uuid.UUID]uuid.UUID{}
	for rows.Next() {
		var id, table uuid.UUID
		if err := rows.Scan(&id, &table); err != nil {
			rows.Close()
			return nil, err
		}
		tableOf[id] = table
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("permissions: tables of fields: %w", err)
	}
	// The reader is judged as a person: the inbox is read with a session.
	ctx = authz.WithGrant(ctx, nil)
	seen := map[uuid.UUID]tables.Visibility{}
	for id, table := range tableOf {
		vis, ok := seen[table]
		if !ok {
			if vis, err = v.Tables.Visibility(ctx, q, userID, table); err != nil {
				return nil, err
			}
			seen[table] = vis
		}
		out[id] = vis.Field(id)
	}
	return out, nil
}
