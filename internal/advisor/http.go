package advisor

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// BaseAuthz checks a member's action in one base.
type BaseAuthz interface {
	RequireIn(ctx context.Context, userID, workspaceID, baseID uuid.UUID, action authz.Action) (authz.Membership, error)
}

// AutoIndexState is the switch of automatic indexes for one base.
type AutoIndexState struct {
	// Enabled is the base's own choice; null follows the instance setting.
	Enabled *bool `json:"enabled" doc:"The base's own switch for automatic indexes; null follows the instance setting."`
	// Instance is the instance setting storage.auto_index.
	Instance bool `json:"instance"`
	// Effective is what applies to this base now.
	Effective bool `json:"effective"`
}

type autoInput struct {
	BaseID uuid.UUID `path:"baseId"`
}

type autoOutput struct{ Body AutoIndexState }

type autoSetInput struct {
	BaseID uuid.UUID `path:"baseId"`
	Body   struct {
		Enabled *bool `json:"enabled" doc:"true or false for this base; null to follow the instance setting."`
	}
}

// Register adds the REST endpoints of the advisor.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/auto-index", "getBaseAutoIndex",
			"Say whether DeskDB builds indexes by itself for a base"),
		auth.Protected(s.getAuto))
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPut, p+"/bases/{baseId}/auto-index", "setBaseAutoIndex",
			"Switch automatic indexes on or off for a base"),
		auth.Protected(s.setAuto))
}

func (s *Service) baseWorkspace(ctx context.Context, baseID uuid.UUID) (uuid.UUID, error) {
	var ws uuid.UUID
	err := s.pool.QueryRow(ctx, `SELECT workspace_id FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL`, baseID).Scan(&ws)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, kernel.NotFound("base")
	}
	return ws, err
}

func (s *Service) autoState(ctx context.Context, baseID uuid.UUID) (AutoIndexState, error) {
	var st AutoIndexState
	if err := s.pool.QueryRow(ctx, `SELECT (SELECT auto_index FROM deskdb.advisor_bases WHERE base_id = $1)`, baseID).Scan(&st.Enabled); err != nil {
		return st, err
	}
	var err error
	if st.Instance, err = s.instanceAuto(ctx); err != nil {
		return st, err
	}
	st.Effective = st.Instance
	if st.Enabled != nil {
		st.Effective = *st.Enabled
	}
	return st, nil
}

func (s *Service) getAuto(ctx context.Context, in *autoInput, actor auth.Actor) (*autoOutput, error) {
	ws, err := s.baseWorkspace(ctx, in.BaseID)
	if err == nil {
		_, err = s.authz.RequireIn(ctx, actor.UserID, ws, in.BaseID, authz.ActionRead)
	}
	if err != nil {
		return nil, httpx.Err(err)
	}
	st, err := s.autoState(ctx, in.BaseID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &autoOutput{Body: st}, nil
}

func (s *Service) setAuto(ctx context.Context, in *autoSetInput, actor auth.Actor) (*autoOutput, error) {
	ws, err := s.baseWorkspace(ctx, in.BaseID)
	if err == nil {
		_, err = s.authz.RequireIn(ctx, actor.UserID, ws, in.BaseID, authz.ActionSchemaEdit)
	}
	if err != nil {
		return nil, httpx.Err(err)
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if in.Body.Enabled == nil {
			_, err = tx.Exec(ctx, `DELETE FROM deskdb.advisor_bases WHERE base_id = $1`, in.BaseID)
		} else {
			_, err = tx.Exec(ctx, `
				INSERT INTO deskdb.advisor_bases (base_id, auto_index) VALUES ($1, $2)
				ON CONFLICT (base_id) DO UPDATE SET auto_index = EXCLUDED.auto_index, updated_at = now()`, in.BaseID, *in.Body.Enabled)
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &ws, ActorID: &actor.UserID, Action: audit.IndexAutoUpdated,
			ObjectType: "base", ObjectID: in.BaseID.String(), Details: map[string]any{"enabled": in.Body.Enabled},
		})
	})
	if err != nil {
		return nil, httpx.Err(err)
	}
	st, err := s.autoState(ctx, in.BaseID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &autoOutput{Body: st}, nil
}
