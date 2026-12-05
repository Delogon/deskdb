package workspaces

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/collation"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/outbox"
)

// SetCollations wires the resolver that validates sort locales and turns them
// into collations (M5-S10).
func (s *Service) SetCollations(r *collation.Resolver) { s.collations = r }

// SortLocale returns the language the workspace's text is sorted in.
func (s *Service) SortLocale(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID) (api.WorkspaceSortInfo, error) {
	if _, err := s.authz.Require(ctx, actor.UserID, workspaceID, authz.ActionRead); err != nil {
		return api.WorkspaceSortInfo{}, err
	}
	var locale string
	if err := s.pool.QueryRow(ctx, `SELECT sort_locale FROM deskdb.workspaces WHERE id = $1`, workspaceID).Scan(&locale); err != nil {
		return api.WorkspaceSortInfo{}, fmt.Errorf("workspaces: read sort locale: %w", err)
	}
	return s.sortInfo(ctx, locale)
}

func (s *Service) sortInfo(ctx context.Context, locale string) (api.WorkspaceSortInfo, error) {
	cat, err := s.collations.Catalogue(ctx)
	if err != nil {
		return api.WorkspaceSortInfo{}, err
	}
	name, _ := cat.Resolve(locale)
	return api.WorkspaceSortInfo{Locale: locale, Collation: name, ICU: cat.HasICU()}, nil
}

// UpdateSortLocale sets the language the workspace's text is sorted in. It
// reorders lists and changes nothing that is stored.
func (s *Service) UpdateSortLocale(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID, in api.WorkspaceSortLocale) (api.WorkspaceSortInfo, error) {
	if _, err := s.authz.Require(ctx, actor.UserID, workspaceID, authz.ActionWorkspaceUpdate); err != nil {
		return api.WorkspaceSortInfo{}, err
	}
	locale, err := s.collations.Validate(ctx, in.Locale)
	if err != nil {
		return api.WorkspaceSortInfo{}, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var before string
		if err := tx.QueryRow(ctx, `SELECT sort_locale FROM deskdb.workspaces WHERE id = $1 FOR UPDATE`, workspaceID).Scan(&before); err != nil {
			return fmt.Errorf("workspaces: read sort locale: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`UPDATE deskdb.workspaces SET sort_locale = $2, updated_at = now() WHERE id = $1`, workspaceID, locale); err != nil {
			return fmt.Errorf("workspaces: update sort locale: %w", err)
		}
		if err := audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: audit.WorkspaceSortLocaleUpdate,
			ObjectType: "workspace", ObjectID: workspaceID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{"from": before, "to": locale},
		}); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: workspaceID, Topic: outbox.TopicWorkspace, Key: workspaceID, Name: outbox.EventWorkspaceChanged,
		})
	})
	if err != nil {
		return api.WorkspaceSortInfo{}, err
	}
	s.collations.Forget(workspaceID)
	return s.sortInfo(ctx, locale)
}

type sortLocaleInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
}

type sortLocaleUpdate struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
	Body        api.WorkspaceSortLocale
}

type sortInfoOutput struct {
	Body api.WorkspaceSortInfo
}

// registerSortLocale adds the sort locale endpoints (M5-S10).
func (s *Service) registerSortLocale(srv *httpx.Server) {
	p := httpx.APIPrefix
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/workspaces/{workspaceId}/sort-locale", "getWorkspaceSortLocale",
			"Read the language the workspace's text is sorted in, and the collation it becomes."),
		auth.Protected(func(ctx context.Context, in *sortLocaleInput, actor auth.Actor) (*sortInfoOutput, error) {
			info, err := s.SortLocale(ctx, actor, in.WorkspaceID)
			if err != nil {
				return nil, httpx.Err(err)
			}
			return &sortInfoOutput{Body: info}, nil
		}))
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPut, p+"/workspaces/{workspaceId}/sort-locale", "updateWorkspaceSortLocale",
			"Set the language the workspace's text is sorted in. Owners and admins. Reorders lists; stored values do not change."),
		auth.Protected(func(ctx context.Context, in *sortLocaleUpdate, actor auth.Actor) (*sortInfoOutput, error) {
			info, err := s.UpdateSortLocale(ctx, actor, in.WorkspaceID, in.Body)
			if err != nil {
				return nil, httpx.Err(err)
			}
			return &sortInfoOutput{Body: info}, nil
		}))
}
