package authz

import "slices"

// PageVisible is the one rule of who sees a page of a base, for somebody who
// may read the base. access is the page's access (base, roles or draft), roles
// the roles a page of access roles is shown to, creator says whether the
// person made the page, and role is their role in the base.
//
// A draft is its creator's alone. A page of chosen roles is also seen by its
// creator, and by owners and admins, whom no rule of a base narrows. The trash
// states the same in SQL (internal/trash).
func PageVisible(access string, roles []Role, creator bool, role Role) bool {
	switch access {
	case "base":
		return true
	case "roles":
		return creator || (role != "" && !role.Restricted()) || slices.Contains(roles, role)
	case "draft":
		return creator
	}
	return false
}
