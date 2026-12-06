package authz

import (
	"context"
	"fmt"

	"github.com/google/uuid"
)

// SeesPersonal reports whether the request sees personal data in clear
// (docs/PERMISSIONS.md, "Personal data"): the member has the permission in
// the workspace or base the membership was loaded for, and, when the request
// is made with an API token, the token has the capability personal. A
// session needs the permission only. Anything that is not both is handled as
// the field's handling says, which is "hidden" until the reduced forms exist.
func SeesPersonal(ctx context.Context, m Membership) bool {
	return m.PersonalData && PersonalData(ctx, m.WorkspaceID)
}

// PersonalFlagged reports whether anything in the base is marked as personal
// data: a flagged field or table. Code that must refuse a member who may not
// see personal data something that would reach the whole base (a template, a
// restore of structure) asks it first; a base without a flag costs one query.
func (s *Service) PersonalFlagged(ctx context.Context, baseID uuid.UUID) (bool, error) {
	var flagged bool
	err := s.q.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.tables t
		               WHERE t.base_id = $1 AND t.deleted_at IS NULL AND t.personal_data)
		    OR EXISTS (SELECT 1 FROM deskdb.fields f JOIN deskdb.tables t ON t.id = f.table_id
		               WHERE t.base_id = $1 AND t.deleted_at IS NULL AND f.deleted_at IS NULL AND f.personal_data)`,
		baseID).Scan(&flagged)
	if err != nil {
		return false, fmt.Errorf("authz: check personal data: %w", err)
	}
	return flagged, nil
}
