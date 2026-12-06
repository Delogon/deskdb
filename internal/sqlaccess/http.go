package sqlaccess

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// SQLAccess is the SQL setting of a base as the API shows it.
type SQLAccess struct {
	Enabled bool `json:"enabled" doc:"A workspace owner opened this base to read-only SQL for agents (deskdb_run_sql)."`
	// Available is false when the instance cannot offer SQL at all;
	// UnavailableReason says why.
	Available         bool   `json:"available"`
	UnavailableReason string `json:"unavailableReason,omitempty"`
	// Schema is the schema of the base's views, which an agent names in its
	// statements' search path.
	Schema string `json:"schema" doc:"The schema that holds the base's SQL views, one view per table."`
}

type baseInput struct {
	BaseID uuid.UUID `path:"baseId"`
}

type updateInput struct {
	BaseID uuid.UUID `path:"baseId"`
	Body   struct {
		Enabled bool `json:"enabled" doc:"Open the base to read-only SQL for agents, or close it."`
	}
}

type accessOutput struct{ Body SQLAccess }

// Register mounts GET and PUT /api/v1/bases/{baseId}/sql-access.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix
	tag := []string{"SQL"}
	get := httpx.ProtectedOperation(http.MethodGet, p+"/bases/{baseId}/sql-access", "getBaseSQLAccess",
		"Whether agents may run read-only SQL on the base, and whether the instance offers SQL at all")
	get.Tags = tag
	httpx.Register(srv, get, auth.Protected(s.getAccess))
	put := httpx.ProtectedOperation(http.MethodPut, p+"/bases/{baseId}/sql-access", "updateBaseSQLAccess",
		"Open the base to read-only SQL for agents, or close it. Workspace owners only")
	put.Tags = tag
	httpx.Register(srv, put, auth.Protected(s.updateAccess))
}

func (s *Service) baseWorkspace(ctx context.Context, baseID uuid.UUID) (uuid.UUID, string, error) {
	var ws uuid.UUID
	var schema string
	err := s.opts.Pool.QueryRow(ctx, `SELECT workspace_id, schema_name FROM deskdb.bases WHERE id = $1 AND deleted_at IS NULL`, baseID).
		Scan(&ws, &schema)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, "", kernel.NotFound("base")
	}
	if err != nil {
		return uuid.Nil, "", fmt.Errorf("sqlaccess: read the base: %w", err)
	}
	return ws, schema, nil
}

func (s *Service) state(ctx context.Context, baseID uuid.UUID, baseSchema string) (SQLAccess, error) {
	st, _, err := settingOf(ctx, s.opts.Pool, baseID)
	if err != nil {
		return SQLAccess{}, err
	}
	out := SQLAccess{Enabled: st.Enabled, Schema: viewSchema(baseSchema)}
	out.UnavailableReason = s.Unavailable(ctx)
	out.Available = out.UnavailableReason == ""
	return out, nil
}

func (s *Service) getAccess(ctx context.Context, in *baseInput, actor auth.Actor) (*accessOutput, error) {
	ws, schema, err := s.baseWorkspace(ctx, in.BaseID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	if _, err := authz.New(s.opts.Pool).RequireIn(ctx, actor.UserID, ws, in.BaseID, authz.ActionRead); err != nil {
		return nil, httpx.Err(err)
	}
	out, err := s.state(ctx, in.BaseID, schema)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &accessOutput{Body: out}, nil
}

// updateAccess is for workspace owners: it decides that agents may read the
// base with SQL.
func (s *Service) updateAccess(ctx context.Context, in *updateInput, actor auth.Actor) (*accessOutput, error) {
	ws, schema, err := s.baseWorkspace(ctx, in.BaseID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	// A base the caller cannot see is not found, before anything else is said.
	if _, err := authz.New(s.opts.Pool).RequireIn(ctx, actor.UserID, ws, in.BaseID, authz.ActionRead); err != nil {
		return nil, httpx.Err(err)
	}
	if err := auth.RequireRecent(actor); err != nil {
		return nil, httpx.Err(err)
	}
	if _, err := authz.New(s.opts.Pool).Require(ctx, actor.UserID, ws, authz.ActionSecurityManage); err != nil {
		return nil, httpx.Err(err)
	}
	if !authz.BaseVisible(ctx, ws, in.BaseID) {
		return nil, httpx.Err(kernel.NotFound("base"))
	}
	if err := s.SetEnabled(ctx, actor, ws, in.BaseID, in.Body.Enabled); err != nil {
		return nil, httpx.Err(err)
	}
	out, err := s.state(ctx, in.BaseID, schema)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &accessOutput{Body: out}, nil
}

// SetEnabled switches SQL access of a base. The caller has checked that the
// actor is an owner. Switching on needs a passing self-check; switching off
// drops the views at once.
func (s *Service) SetEnabled(ctx context.Context, actor auth.Actor, workspaceID, baseID uuid.UUID, enabled bool) error {
	if enabled {
		if !s.Configured() {
			return kernel.Conflict(s.Unavailable(ctx))
		}
		f, err := s.check(ctx, true)
		if err != nil {
			return err
		}
		if len(f) > 0 {
			return kernel.Conflict("SQL access is unavailable: the self-check of the role deskdb_sql failed (" + f[0].String() + "). See the scorecard.")
		}
	}
	return pgx.BeginFunc(ctx, s.opts.Pool, func(tx pgx.Tx) error {
		var before bool
		err := tx.QueryRow(ctx, `SELECT enabled FROM deskdb.sql_bases WHERE base_id = $1 FOR UPDATE`, baseID).Scan(&before)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("sqlaccess: read the setting: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.sql_bases (base_id, enabled, updated_by, updated_at) VALUES ($1, $2, $3, now())
			ON CONFLICT (base_id) DO UPDATE SET enabled = EXCLUDED.enabled, updated_by = EXCLUDED.updated_by, updated_at = now()`,
			baseID, enabled, actor.UserID); err != nil {
			return fmt.Errorf("sqlaccess: store the setting: %w", err)
		}
		if !enabled {
			if err := dropViews(ctx, tx, baseID); err != nil {
				return err
			}
		}
		if before == enabled {
			return nil
		}
		return audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: audit.BaseSQLAccessUpdate,
			ObjectType: "base", ObjectID: baseID.String(), Details: map[string]any{"enabled": enabled},
		})
	})
}
