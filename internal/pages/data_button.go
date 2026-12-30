package pages

// What the data of a button block needs beyond reading tables (M8-P09). Like
// the rest of a DataRequest, it says only what the viewer may know.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
)

// PageID is the page the block is on.
func (r DataRequest) PageID() uuid.UUID { return r.read.snap.page.ID }

// MayWriteRecords reports whether the viewer's role in the base lets them
// change records. Rules on single fields are what Table.Writable tells.
func (r DataRequest) MayWriteRecords(ctx context.Context) (bool, error) {
	if err := r.read.ready(ctx); err != nil {
		return false, err
	}
	snap := r.read.snap
	m, err := authz.New(r.read.tx).MembershipIn(ctx, snap.actor.UserID, snap.page.WorkspaceID, snap.page.BaseID)
	if err != nil {
		return false, err
	}
	return m.Can(authz.ActionRecordWrite), nil
}

// Writable reports whether the viewer's rules let them change a field that
// they see.
func (t *Table) Writable(id uuid.UUID) bool { return t.t.Access.FieldWritable(id) }

// Automation is an automation of the page's base, as far as a button needs it.
type Automation struct {
	Enabled bool
	Trigger api.AutomationTrigger
	// Name and Owner are told only to people who may edit the page.
	Name, Owner string
}

// Automation looks up an automation of the page's base. found is false when
// the base has none with the id.
func (r DataRequest) Automation(ctx context.Context, id uuid.UUID) (a Automation, found bool, err error) {
	if err := r.read.ready(ctx); err != nil {
		return a, false, err
	}
	snap := r.read.snap
	var name, owner string
	var trigger []byte
	err = r.read.tx.QueryRow(ctx, `
		SELECT a.name, a.enabled, a.trigger, coalesce(u.name, '')
		FROM deskdb.automations a LEFT JOIN deskdb.users u ON u.id = a.owner_id
		WHERE a.id = $1 AND a.base_id = $2`, id, snap.page.BaseID).Scan(&name, &a.Enabled, &trigger, &owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, false, nil
	}
	if err != nil {
		return a, false, fmt.Errorf("pages: read the automation of a button: %w", err)
	}
	if err := json.Unmarshal(trigger, &a.Trigger); err != nil {
		return a, false, fmt.Errorf("pages: read the automation of a button: %w", err)
	}
	if snap.canEdit {
		a.Name, a.Owner = name, owner
	}
	return a, true, nil
}
