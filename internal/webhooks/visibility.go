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

// payloadFields is the one place that decides which fields of a table a
// webhook's payloads may carry: those its owner may see. Every payload and
// every template check goes through it.
//
// Today a member who may read the workspace sees every field of every table
// (docs/PERMISSIONS.md), so the answer is all fields, or errOwnerGone when the
// owner left or was removed. Field and table permissions (#47) narrow the
// answer here: return only the fields the owner may read, and errOwnerGone
// when the owner may not read the table at all.
func (s *Service) payloadFields(ctx context.Context, owner *uuid.UUID, t tables.Table) ([]tables.Field, error) {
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
	return t.Fields, nil
}
