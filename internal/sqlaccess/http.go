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
	// PersonalData is the option of M6-A21: the views hold personal fields,
	// and only tokens that may see personal data in clear get SQL.
	PersonalData bool `json:"personalData" doc:"The views include fields that are personal data. Only tokens with the personal capability whose owner has the permission may then use SQL in this base."`
}

type baseInput struct {
	BaseID uuid.UUID `path:"baseId"`
}

type updateInput struct {
	BaseID uuid.UUID `path:"baseId"`
	Body   struct {
		Enabled bool `json:"enabled" doc:"Open the base to read-only SQL for agents, or close it."`
		// PersonalData left out keeps the stored choice.
		PersonalData *bool `json:"personalData,omitempty" doc:"Include personal data in the SQL views. Off by default; leave out to keep the current choice."`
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
	out := SQLAccess{Enabled: st.Enabled, PersonalData: st.Personal, Schema: viewSchema(baseSchema)}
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
	out, err := s.UpdateAccess(ctx, actor, in.BaseID, in.Body.Enabled, in.Body.PersonalData)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &accessOutput{Body: out}, nil
}

// UpdateAccess switches SQL access of a base, and the personal data option
// when personal is set, and returns the new state. Only an owner of the
// workspace may; a base the actor cannot see is not found, before anything
// else is said, and the owner must have signed in recently. Both settings, the
// views they drop and the audit entries are one transaction. Switching on
// needs a passing self-check; switching off drops the views at once.
func (s *Service) UpdateAccess(ctx context.Context, actor auth.Actor, baseID uuid.UUID, enabled bool, personal *bool) (SQLAccess, error) {
	ws, schema, err := s.baseWorkspace(ctx, baseID)
	if err != nil {
		return SQLAccess{}, err
	}
	if _, err := authz.New(s.opts.Pool).RequireIn(ctx, actor.UserID, ws, baseID, authz.ActionRead); err != nil {
		return SQLAccess{}, err
	}
	if err := auth.RequireRecent(actor); err != nil {
		return SQLAccess{}, err
	}
	if _, err := authz.New(s.opts.Pool).Require(ctx, actor.UserID, ws, authz.ActionSecurityManage); err != nil {
		return SQLAccess{}, err
	}
	if !authz.BaseVisible(ctx, ws, baseID) {
		return SQLAccess{}, kernel.NotFound("base")
	}
	if enabled {
		if !s.Configured() {
			return SQLAccess{}, kernel.Conflict(s.Unavailable(ctx))
		}
		f, err := s.check(ctx, true)
		if err != nil {
			return SQLAccess{}, err
		}
		if len(f) > 0 {
			return SQLAccess{}, kernel.Conflict("SQL access is unavailable: the self-check of the role deskdb_sql failed (" + f[0].String() + "). See the scorecard.")
		}
	}
	err = pgx.BeginFunc(ctx, s.opts.Pool, func(tx pgx.Tx) error {
		if err := setEnabled(ctx, tx, actor, ws, baseID, enabled); err != nil {
			return err
		}
		if personal != nil {
			return setPersonalData(ctx, tx, actor, ws, baseID, *personal)
		}
		return nil
	})
	if err != nil {
		return SQLAccess{}, err
	}
	return s.state(ctx, baseID, schema)
}

func setEnabled(ctx context.Context, tx pgx.Tx, actor auth.Actor, workspaceID, baseID uuid.UUID, enabled bool) error {
	var before bool
	if err := lockViews(ctx, tx, baseID); err != nil {
		return err
	}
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
}

// setPersonalData switches the option of M6-A21 for a base: personal fields
// in the SQL views. It is offered only where SQL access is on. Switching it
// either way drops the views, so the next statement builds them anew.
func setPersonalData(ctx context.Context, tx pgx.Tx, actor auth.Actor, workspaceID, baseID uuid.UUID, on bool) error {
	var enabled, before bool
	if err := lockViews(ctx, tx, baseID); err != nil {
		return err
	}
	err := tx.QueryRow(ctx, `SELECT enabled, personal_data FROM deskdb.sql_bases WHERE base_id = $1 FOR UPDATE`, baseID).Scan(&enabled, &before)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("sqlaccess: read the setting: %w", err)
	}
	if on && !enabled {
		return kernel.Conflict("Open the base to SQL first; personal data in SQL is an option of SQL access.")
	}
	if before == on {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE deskdb.sql_bases SET personal_data = $2, updated_by = $3, updated_at = now() WHERE base_id = $1`,
		baseID, on, actor.UserID); err != nil {
		return fmt.Errorf("sqlaccess: store the setting: %w", err)
	}
	if err := dropViews(ctx, tx, baseID); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Entry{
		WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: audit.BaseSQLAccessUpdate,
		ObjectType: "base", ObjectID: baseID.String(), Details: map[string]any{"personalData": on},
	})
}
