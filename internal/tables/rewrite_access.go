package tables

// M7 wave 3: the rights of a job that rewrites a whole table or removes
// records of it for good (a conversion, retention).

import (
	"context"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
)

// GetForRewrite returns a table for a member whose role, and token, allow
// every one of actions. Such a job changes the table's structure and every
// record, so it is refused while any rule or the personal data handling
// narrows the member in the base, as any structural change is. The write
// block is not checked: the caller checks it where it changes the table.
func (s *Service) GetForRewrite(ctx context.Context, actor auth.Actor, tableID uuid.UUID, actions ...authz.Action) (Table, error) {
	t, err := s.Load(ctx, tableID)
	if err != nil {
		return Table{}, err
	}
	m, err := authz.New(s.pool).MembershipIn(ctx, actor.UserID, t.WorkspaceID, t.BaseID)
	if err != nil {
		return Table{}, err
	}
	a, err := s.AccessForMember(ctx, s.pool, t.BaseID, m)
	if err != nil {
		return Table{}, err
	}
	if !a.TableVisible(t.ID) {
		return Table{}, kernel.NotFound("table")
	}
	for _, action := range actions {
		if err := m.Allow(ctx, action); err != nil {
			return Table{}, err
		}
	}
	if a.Narrows() {
		return Table{}, a.narrowedError(ctx, m)
	}
	return a.narrow(t), nil
}
