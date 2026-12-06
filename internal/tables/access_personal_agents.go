package tables

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
)

// PersonalOnlyHidden reports whether the field is left out of the table as
// loaded only because it is personal data the requester does not see: not
// because a field rule hides it. Agent paths use it to say why a field is
// missing, and only to someone who may know it exists.
func (a *Access) PersonalOnlyHidden(id uuid.UUID) bool { return a != nil && a.personalOnly[id] }

// PersonalFieldsHiddenFrom returns those of fieldIDs that are personal data
// and that the actor does not get in clear: hidden, or reduced. The AI layer
// asks it before it lets a personal value go to the provider, so that a
// workspace that allows personal data for the provider still never sends it
// for a person who may not see it. Fields that are not personal are never
// returned. The context carries the request's grant, so a token without the
// capability counts as not seeing.
func (s *Service) PersonalFieldsHiddenFrom(ctx context.Context, actor auth.Actor, fieldIDs []uuid.UUID) ([]uuid.UUID, error) {
	if len(fieldIDs) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT f.id, f.table_id FROM deskdb.fields f WHERE f.id = ANY($1)`, fieldIDs)
	if err != nil {
		return nil, fmt.Errorf("tables: tables of fields: %w", err)
	}
	type pair struct{ field, table uuid.UUID }
	pairs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (pair, error) {
		var p pair
		return p, r.Scan(&p.field, &p.table)
	})
	if err != nil {
		return nil, fmt.Errorf("tables: tables of fields: %w", err)
	}
	personal, err := s.Personal(ctx, fieldIDs)
	if err != nil {
		return nil, err
	}
	isPersonal := map[uuid.UUID]bool{}
	for _, id := range personal {
		isPersonal[id] = true
	}
	loaded := map[uuid.UUID]Table{}
	var out []uuid.UUID
	for _, p := range pairs {
		if !isPersonal[p.field] {
			continue
		}
		t, ok := loaded[p.table]
		if !ok {
			if t, err = s.Get(ctx, actor, p.table, authz.ActionRead); err != nil {
				// A table the actor cannot read gives them no value either.
				out = append(out, p.field)
				continue
			}
			loaded[p.table] = t
		}
		if t.Access.Personal(p.field) != PersonalClear {
			out = append(out, p.field)
		}
	}
	return out, nil
}
