package authz

import "testing"

func TestPageVisible(t *testing.T) {
	roles := []Role{RoleViewer}
	for _, c := range []struct {
		access  string
		creator bool
		role    Role
		want    bool
	}{
		{"base", false, RoleViewer, true},
		{"roles", false, RoleViewer, true},
		{"roles", false, RoleCommenter, false},
		{"roles", false, RoleEditor, false},
		{"roles", false, RoleAdmin, true},
		{"roles", false, RoleOwner, true},
		{"roles", true, RoleEditor, true},
		{"roles", false, "", false},
		{"draft", false, RoleOwner, false},
		{"draft", true, RoleViewer, true},
		{"other", true, RoleOwner, false},
	} {
		if got := PageVisible(c.access, roles, c.creator, c.role); got != c.want {
			t.Errorf("PageVisible(%q, creator %v, %q) = %v, want %v", c.access, c.creator, c.role, got, c.want)
		}
	}
}
