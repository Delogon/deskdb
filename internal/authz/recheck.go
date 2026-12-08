package authz

import (
	"context"
	"fmt"

	"github.com/google/uuid"
)

// Decision is what Recheck found for one user in one workspace, and in one
// base when the question named a base.
type Decision struct {
	// Member is false when the user is not a member of the workspace, or the
	// workspace does not exist. The other fields are then empty.
	Member bool
	// Membership is what Membership, or MembershipIn when the question named a
	// base, would return: the role (the base role in a base), the workspace's
	// two-factor setting and the personal-data permission.
	Membership Membership
}

// TwoFactorMissing reports whether the workspace requires two-factor
// authentication and a credential signed in without it would be refused
// (CheckTwoFactor).
func (d Decision) TwoFactorMissing(signedInWithTwoFactor bool) bool {
	return d.Member && d.Membership.RequireTwoFactor && !signedInWithTwoFactor
}

// Recheck answers many "may this user still be here" questions with one
// query, for work that repeats the check over a set of long-lived
// connections. Each question names a UserID, a WorkspaceID and optionally a
// BaseID; other fields are ignored. The answer is keyed by the question as
// asked, so a question that is repeated has one answer.
//
// It reads what Membership and MembershipIn read, and applies no scope of an
// API token and no two-factor mark of a context: the caller holds the
// credential and decides with Decision.TwoFactorMissing.
func (s *Service) Recheck(ctx context.Context, asked []Membership) (map[Membership]Decision, error) {
	out := make(map[Membership]Decision, len(asked))
	if len(asked) == 0 {
		return out, nil
	}
	users := make([]uuid.UUID, len(asked))
	workspaces := make([]uuid.UUID, len(asked))
	bases := make([]uuid.UUID, len(asked))
	for i, a := range asked {
		users[i], workspaces[i], bases[i] = a.UserID, a.WorkspaceID, a.BaseID
	}
	rows, err := s.q.Query(ctx, `
		SELECT i.user_id, i.workspace_id, i.base_id, m.role, br.role, w.require_two_factor, m.personal_data, br.personal_data
		FROM unnest($1::uuid[], $2::uuid[], $3::uuid[]) AS i(user_id, workspace_id, base_id)
		JOIN deskdb.memberships m ON m.user_id = i.user_id AND m.workspace_id = i.workspace_id
		JOIN deskdb.workspaces w ON w.id = m.workspace_id
		LEFT JOIN deskdb.base_roles br
		  ON br.base_id = i.base_id AND br.workspace_id = m.workspace_id AND br.user_id = m.user_id`,
		users, workspaces, bases)
	if err != nil {
		return nil, fmt.Errorf("authz: recheck memberships: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var key, m Membership
		var baseRole *Role
		var basePersonal *bool
		if err := rows.Scan(&key.UserID, &key.WorkspaceID, &key.BaseID, &m.Role, &baseRole,
			&m.RequireTwoFactor, &m.PersonalData, &basePersonal); err != nil {
			return nil, fmt.Errorf("authz: recheck memberships: %w", err)
		}
		m.UserID, m.WorkspaceID = key.UserID, key.WorkspaceID
		if key.BaseID != uuid.Nil {
			m.inBase(key.BaseID, baseRole, basePersonal)
		} else {
			m.PersonalData = m.Role.SeesPersonal(m.PersonalData)
		}
		out[key] = Decision{Member: true, Membership: m}
	}
	return out, rows.Err()
}
