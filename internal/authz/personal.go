package authz

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/kernel"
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

// PersonalStructureForbidden is the error for a change to the structure of a
// base (tables, fields, shared views, share links, pages, the base template) that is
// refused only because the base holds personal data the request may not see
// in clear. It names the cause: the token's missing capability, or the
// member's missing permission.
func PersonalStructureForbidden(ctx context.Context, m Membership) error {
	if TokenLacksPersonal(ctx, m) {
		return kernel.Forbidden("This API token may not see personal data, and this base holds some, so the token cannot change its tables, fields, shared views, share links or pages. Give the token the capability \"See personal data\" (personal) to allow it.")
	}
	return kernel.Forbidden("This base holds personal data you may not see, so you cannot change its tables, fields, shared views, share links or pages. An owner or admin can give you the permission to see personal data.")
}

// TokenLacksPersonal reports whether the request is refused personal data
// only because of its API token: the member has the permission, the token
// lacks the capability personal.
func TokenLacksPersonal(ctx context.Context, m Membership) bool {
	return m.PersonalData && !PersonalData(ctx, m.WorkspaceID)
}

// PersonalWriteForbidden is the error for a value written to a personal
// field the request may not see in clear (hidden, masked or pseudonym): a
// value one cannot read back is not written either, or the reduced form
// would answer whether a guessed value is anyone's. tokenOnly is
// TokenLacksPersonal; name is the field's name when the requester may know
// the field, else "".
func PersonalWriteForbidden(tokenOnly bool, name string) error {
	what := "A value is for a field that holds personal data"
	if name != "" {
		what = fmt.Sprintf("The field \"%s\" holds personal data", name)
	}
	if tokenOnly {
		return kernel.Forbidden(what + " this API token may not see in clear, so it cannot set it. Give the token the capability \"See personal data\" (personal) to allow it.")
	}
	return kernel.Forbidden(what + " you may not see in clear, so you cannot set it. An owner or admin can give you the permission to see personal data.")
}
