package permissions

import (
	"context"

	"github.com/google/uuid"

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
