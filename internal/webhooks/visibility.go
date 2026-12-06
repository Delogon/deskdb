package webhooks

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// errOwnerGone means the webhook's owner may no longer read the workspace, so
// nothing may be sent on the owner's behalf.
var errOwnerGone = errors.New("webhooks: the owner can no longer read the workspace")

// errOwnerDemoted means the webhook's owner may still read the workspace but
// no longer manage webhooks, so nobody at the owner's level could see or stop
// it: it is turned off, as an automation fails when its owner loses
// automations.manage.
var errOwnerDemoted = errors.New("webhooks: the owner can no longer manage webhooks")

// visibleTables leaves out of a base's table list the tables hidden from the
// webhook's owner (granular permissions, docs/PERMISSIONS.md).
func (s *Service) visibleTables(ctx context.Context, w stored, baseID uuid.UUID, list []map[string]any) ([]map[string]any, error) {
	if w.CreatedBy == nil {
		return nil, errOwnerGone
	}
	access, err := s.tables.AccessOf(ctx, s.pool, *w.CreatedBy, w.WorkspaceID, baseID)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list))
	for _, t := range list {
		if id, ok := t["id"].(uuid.UUID); ok && !access.TableVisible(id) {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

// payloadFields is the one place that decides which fields of a table a
// webhook's payloads may carry: those its owner may see. Every payload and
// every template check goes through it.
//
// The answer is errOwnerGone when the owner left or was removed, or when the
// table is hidden from the owner's role in its base, and errOwnerDemoted when
// the owner lost the right to manage webhooks; otherwise the fields the
// owner may see there (granular permissions, docs/PERMISSIONS.md): a hidden
// field, and every formula, lookup or rollup reading it, is left out. A
// table without an id (a base event) carries no fields. Personal fields are
// left out unless includePersonal is set.
func (s *Service) payloadFields(ctx context.Context, owner *uuid.UUID, t tables.Table, includePersonal bool) ([]tables.Field, error) {
	if owner == nil {
		return nil, errOwnerGone
	}
	m, err := s.authz.Membership(ctx, *owner, t.WorkspaceID)
	if kernel.AsNotFound(err) {
		return nil, errOwnerGone
	}
	if err != nil {
		return nil, err
	}
	if !m.Can(authz.ActionRead) {
		return nil, errOwnerGone
	}
	if !m.Can(authz.ActionWebhooksManage) {
		return nil, errOwnerDemoted
	}
	if t.ID == uuid.Nil {
		return t.Fields, nil
	}
	vis, err := s.tables.Visibility(ctx, s.pool, *owner, t.ID)
	if err != nil {
		return nil, err
	}
	if !vis.Table {
		return nil, errOwnerGone
	}
	fields := make([]tables.Field, 0, len(t.Fields))
	for _, f := range t.Fields {
		// Personal fields travel only when the webhook says so, and then only
		// while the owner may see them (M6-A19): Visibility already leaves
		// out what the owner may not.
		if vis.Field(f.ID) && (includePersonal || !vis.Personal(f.ID)) {
			fields = append(fields, f)
		}
	}
	return fields, nil
}
