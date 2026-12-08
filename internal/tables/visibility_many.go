package tables

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
)

// Follower is a user who follows a table, the question VisibilityMany answers.
type Follower struct {
	UserID, TableID uuid.UUID
}

// VisibilityMany is Visibility for many users and tables. The tables, the
// memberships and the base roles are read with one query each, however many
// pairs are asked about; the rules are read once for each base and role. A
// pair that Visibility would answer with nothing, because the table does not
// exist or the user is not a member, is answered with nothing.
//
// It is for work that repeats the check for long-lived connections, outside
// any request: no API token's scope applies, and no two-factor mark of the
// context, which Visibility does not apply either.
func (s *Service) VisibilityMany(ctx context.Context, q db.Querier, asked []Follower) (map[Follower]Visibility, error) {
	out := make(map[Follower]Visibility, len(asked))
	if len(asked) == 0 {
		return out, nil
	}
	tableIDs := make([]uuid.UUID, 0, len(asked))
	seen := make(map[uuid.UUID]bool, len(asked))
	for _, a := range asked {
		if !seen[a.TableID] {
			seen[a.TableID] = true
			tableIDs = append(tableIDs, a.TableID)
		}
	}

	type location struct{ workspaceID, baseID, primary uuid.UUID }
	rows, err := q.Query(ctx, `
		SELECT t.id, t.base_id, b.workspace_id,
		       coalesce((SELECT f.id FROM deskdb.fields f
		                 WHERE f.table_id = t.id AND f.is_primary AND f.deleted_at IS NULL LIMIT 1), '00000000-0000-0000-0000-000000000000')
		`+liveTable+` AND t.id = ANY($1)`, tableIDs)
	if err != nil {
		return nil, fmt.Errorf("tables: read followed tables: %w", err)
	}
	where := make(map[uuid.UUID]location, len(tableIDs))
	for rows.Next() {
		var id uuid.UUID
		var l location
		if err := rows.Scan(&id, &l.baseID, &l.workspaceID, &l.primary); err != nil {
			rows.Close()
			return nil, fmt.Errorf("tables: read followed tables: %w", err)
		}
		where[id] = l
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("tables: read followed tables: %w", err)
	}

	questions := make([]authz.Membership, 0, len(asked))
	for _, a := range asked {
		if l, ok := where[a.TableID]; ok {
			questions = append(questions, authz.Membership{UserID: a.UserID, WorkspaceID: l.workspaceID, BaseID: l.baseID})
		}
	}
	decisions, err := authz.New(q).Recheck(ctx, questions)
	if err != nil {
		return nil, err
	}

	// Members of a base with the same role and the same permission to see
	// personal data are given the same access.
	type accessKey struct {
		baseID   uuid.UUID
		role     authz.Role
		personal bool
	}
	accesses := map[accessKey]*Access{}
	for _, a := range asked {
		l, ok := where[a.TableID]
		if !ok {
			continue
		}
		d := decisions[authz.Membership{UserID: a.UserID, WorkspaceID: l.workspaceID, BaseID: l.baseID}]
		if !d.Member {
			continue
		}
		m := d.Membership
		key := accessKey{l.baseID, m.Role, authz.SeesPersonal(ctx, m)}
		acc, done := accesses[key]
		if !done {
			if acc, err = s.AccessForMember(ctx, q, l.baseID, m); err != nil {
				return nil, err
			}
			accesses[key] = acc
		}
		if !acc.TableVisible(a.TableID) {
			continue
		}
		out[a] = Visibility{Table: true, access: acc, primary: l.primary}
	}
	return out, nil
}
