package workspaces

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
)

var zoneName = regexp.MustCompile(`^[A-Za-z0-9_+\-]+(/[A-Za-z0-9_+\-]+){0,2}$`)

// TimeZone returns the time zone the workspace's days begin and end in.
func (s *Service) TimeZone(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID) (api.WorkspaceTimeZone, error) {
	if _, err := s.authz.Require(ctx, actor.UserID, workspaceID, authz.ActionRead); err != nil {
		return api.WorkspaceTimeZone{}, err
	}
	var zone string
	if err := s.pool.QueryRow(ctx, `SELECT time_zone FROM deskdb.workspaces WHERE id = $1`, workspaceID).Scan(&zone); err != nil {
		return api.WorkspaceTimeZone{}, fmt.Errorf("workspaces: read time zone: %w", err)
	}
	return api.WorkspaceTimeZone{TimeZone: zone}, nil
}

// UpdateTimeZone sets the workspace's time zone: the default of every
// bucketed aggregate, chart and share link that names no zone. Charts already
// saved keep the zone they were saved with.
func (s *Service) UpdateTimeZone(ctx context.Context, actor auth.Actor, workspaceID uuid.UUID, in api.WorkspaceTimeZone) (api.WorkspaceTimeZone, error) {
	if _, err := s.authz.Require(ctx, actor.UserID, workspaceID, authz.ActionWorkspaceUpdate); err != nil {
		return api.WorkspaceTimeZone{}, err
	}
	name := strings.TrimSpace(in.TimeZone)
	if len(name) > 64 || !zoneName.MatchString(name) {
		return api.WorkspaceTimeZone{}, kernel.Invalid("Use a time zone name such as Europe/Berlin.")
	}
	var zone string
	// PostgreSQL's own zone database computes the buckets, so it decides.
	err := s.pool.QueryRow(ctx, `SELECT name FROM pg_timezone_names WHERE lower(name) = lower($1) LIMIT 1`, name).Scan(&zone)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.WorkspaceTimeZone{}, kernel.Invalid("Unknown time zone '" + name + "'. Use a name such as Europe/Berlin.")
	}
	if err != nil {
		return api.WorkspaceTimeZone{}, fmt.Errorf("workspaces: check time zone: %w", err)
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var before string
		if err := tx.QueryRow(ctx, `SELECT time_zone FROM deskdb.workspaces WHERE id = $1 FOR UPDATE`, workspaceID).Scan(&before); err != nil {
			return fmt.Errorf("workspaces: read time zone: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`UPDATE deskdb.workspaces SET time_zone = $2, updated_at = now() WHERE id = $1`, workspaceID, zone); err != nil {
			return fmt.Errorf("workspaces: update time zone: %w", err)
		}
		if err := audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &workspaceID, ActorID: &actor.UserID, Action: audit.WorkspaceTimeZoneUpdate,
			ObjectType: "workspace", ObjectID: workspaceID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
			Details: map[string]any{"from": before, "to": zone},
		}); err != nil {
			return err
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: workspaceID, Topic: outbox.TopicWorkspace, Key: workspaceID, Name: outbox.EventWorkspaceChanged,
		})
	})
	if err != nil {
		return api.WorkspaceTimeZone{}, err
	}
	return api.WorkspaceTimeZone{TimeZone: zone}, nil
}

type timeZoneInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
}

type timeZoneUpdate struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
	Body        api.WorkspaceTimeZone
}

type timeZoneOutput struct {
	Body api.WorkspaceTimeZone
}

// registerTimeZone adds the time zone endpoints.
func (s *Service) registerTimeZone(srv *httpx.Server) {
	p := httpx.APIPrefix
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodGet, p+"/workspaces/{workspaceId}/time-zone", "getWorkspaceTimeZone",
			"Read the time zone the workspace's days begin and end in."),
		auth.Protected(func(ctx context.Context, in *timeZoneInput, actor auth.Actor) (*timeZoneOutput, error) {
			out, err := s.TimeZone(ctx, actor, in.WorkspaceID)
			if err != nil {
				return nil, httpx.Err(err)
			}
			return &timeZoneOutput{Body: out}, nil
		}))
	httpx.Register(srv,
		httpx.ProtectedOperation(http.MethodPut, p+"/workspaces/{workspaceId}/time-zone", "updateWorkspaceTimeZone",
			"Set the time zone the workspace's days begin and end in. Owners and admins. It is the default of bucketed aggregates, charts and share links that name no zone; saved charts keep their own."),
		auth.Protected(func(ctx context.Context, in *timeZoneUpdate, actor auth.Actor) (*timeZoneOutput, error) {
			out, err := s.UpdateTimeZone(ctx, actor, in.WorkspaceID, in.Body)
			if err != nil {
				return nil, httpx.Err(err)
			}
			return &timeZoneOutput{Body: out}, nil
		}))
}
