package pages

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Who sees a page. The rule is authz.PageVisible; everything here that opens,
// lists or changes a page goes through visibleTo.

// visibleTo reports whether somebody who may read the base, with the role
// they have in it, sees the page.
func (p *Stored) visibleTo(actor auth.Actor, role authz.Role) bool {
	return authz.PageVisible(p.Access, p.Roles, p.isCreator(actor), role)
}

func (p *Stored) isCreator(actor auth.Actor) bool {
	return p.CreatedBy != nil && *p.CreatedBy == actor.UserID
}

// pageRoles puts the roles a page is shown to in the order of
// authz.RestrictedRoles, each once.
func pageRoles(given []authz.Role) []authz.Role {
	var out []authz.Role
	for _, r := range authz.RestrictedRoles {
		if slices.Contains(given, r) {
			out = append(out, r)
		}
	}
	return out
}

// checkAccess checks a wanted access and its roles, and returns the roles as
// they are stored.
func checkAccess(access string, roles []string) ([]authz.Role, error) {
	switch access {
	case AccessBase, AccessDraft:
		if len(roles) > 0 {
			return nil, kernel.Invalid("Roles belong to the access roles only.")
		}
		return nil, nil
	case AccessRoles:
		if len(roles) == 0 {
			return nil, kernel.Invalid("Name at least one role: editor, commenter or viewer. Owners and admins always see the page.")
		}
		given := make([]authz.Role, len(roles))
		for i, name := range roles {
			given[i] = authz.Role(name)
			if !given[i].Restricted() {
				return nil, kernel.Invalid(fmt.Sprintf("A page can be limited to the roles editor, commenter and viewer, not %q. Owners and admins always see it.", name))
			}
		}
		return pageRoles(given), nil
	}
	return nil, kernel.Invalid("A page's access is base, roles or draft.")
}

func roleNames(roles []authz.Role) []string {
	out := make([]string, len(roles))
	for i, r := range roles {
		out[i] = string(r)
	}
	return out
}

// describeAccess is an access for the audit log.
func describeAccess(p Stored) string {
	if p.Access != AccessRoles {
		return p.Access
	}
	return p.Access + ":" + strings.Join(roleNames(p.Roles), ",")
}

func sameAccess(a, b Stored) bool { return a.Access == b.Access && slices.Equal(a.Roles, b.Roles) }

// writeRoles stores the roles of p, and none unless its access is roles.
func writeRoles(ctx context.Context, tx pgx.Tx, p *Stored) error {
	if _, err := tx.Exec(ctx, `DELETE FROM deskdb.page_access WHERE page_id = $1`, p.ID); err != nil {
		return fmt.Errorf("pages: write access: %w", err)
	}
	if p.Access != AccessRoles {
		return nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO deskdb.page_access (page_id, role) SELECT $1, unnest($2::text[])`,
		p.ID, roleNames(p.Roles)); err != nil {
		return fmt.Errorf("pages: write access: %w", err)
	}
	return nil
}

// changedAccess is p with the access and roles that the input asks for, after
// checking that the actor may ask. role is the actor's role in the base; the
// caller has checked that they may change the page.
//
// Changing who sees a page takes page.access, also for the creator's own
// draft: an API token needs manage for it.
func (s *Service) changedAccess(ctx context.Context, tx pgx.Tx, actor auth.Actor, p Stored, role authz.Role, access *string, roles *[]string) (Stored, error) {
	next := p
	if access != nil {
		next.Access = *access
	}
	var given []string
	switch {
	case roles != nil:
		given = *roles
	case next.Access == AccessRoles && p.Access == AccessRoles:
		given = roleNames(p.Roles)
	}
	var err error
	if next.Roles, err = checkAccess(next.Access, given); err != nil {
		return p, err
	}
	if sameAccess(p, next) {
		return p, nil
	}
	if _, err := s.tables.AuthorizeBase(ctx, tx, actor, p.WorkspaceID, p.BaseID, authz.ActionPageAccess, true); err != nil {
		return p, err
	}
	if next.Access == AccessDraft && !p.isCreator(actor) {
		return p, kernel.Forbidden("Only its creator can make a page a draft.")
	}
	if !next.visibleTo(actor, role) {
		return p, kernel.Invalid("You would no longer see this page. Include your own role.")
	}
	return next, nil
}
