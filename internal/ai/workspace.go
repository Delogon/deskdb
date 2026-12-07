package ai

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
)

// WorkspaceAIState is what a member sees of AI in a workspace.
type WorkspaceAIState struct {
	Enabled bool `json:"enabled" doc:"An owner turned AI features on for this workspace."`
	// Available is true when the instance has a provider; the features need
	// both this and Enabled.
	Available          bool   `json:"available"`
	Host               string `json:"host,omitempty" doc:"Where AI requests of this workspace go, when a provider is set."`
	Redact             bool   `json:"redact"`
	MonthlyTokenBudget int64  `json:"monthlyTokenBudget" doc:"The workspace's own monthly budget in tokens; 0 means none of its own."`
	EffectiveBudget    int64  `json:"effectiveBudget" doc:"The budget that applies: the lower of the instance's and the workspace's own; 0 is unlimited."`
	UsedThisMonth      int64  `json:"usedThisMonth" doc:"Tokens (input and output) used this calendar month."`
	RequestsThisMonth  int64  `json:"requestsThisMonth"`
	// PersonalData is "Personal data may be sent to the AI provider" (A21).
	PersonalData bool `json:"personalData" doc:"An owner allowed values of personal fields to be sent to the AI provider, for people who may see them. Off by default."`
	// HostLocal says whether the provider is on this network (a private or
	// loopback address) and not a hosted service; the dialog shows it.
	HostLocal bool `json:"hostLocal" doc:"The provider's host is on this network (private or loopback), not a hosted service."`
	// MeaningSearchesPerMinute is the limit of searches by meaning per member
	// (M7-D16, setting search.meaning_per_minute); they spend this budget.
	MeaningSearchesPerMinute int64 `json:"meaningSearchesPerMinute,omitempty" doc:"How many searches by meaning one member may make per minute. They send the search text to the provider and spend the budget."`
}

// WorkspaceAIUpdate is what an owner changes.
type WorkspaceAIUpdate struct {
	Enabled            bool  `json:"enabled"`
	MonthlyTokenBudget int64 `json:"monthlyTokenBudget" minimum:"0" doc:"The workspace's own monthly budget in tokens; 0 removes it."`
	// PersonalData switches "Personal data may be sent to the AI provider".
	// Absent keeps it. Switching it on needs the provider's host in
	// PersonalDataHost: the owner confirms to whom it goes.
	PersonalData     *bool  `json:"personalData,omitempty" doc:"Allow values of personal fields to go to the AI provider, for people who may see them. Absent keeps the setting. The owner is responsible for having a reason (a local model, a legal basis)."`
	PersonalDataHost string `json:"personalDataHost,omitempty" doc:"The provider's host, as the dialog showed it. Needed when personalData is switched on."`
}

type wsInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
}

type wsUpdateInput struct {
	WorkspaceID uuid.UUID `path:"workspaceId"`
	Body        WorkspaceAIUpdate
}

type wsOutput struct{ Body WorkspaceAIState }

func (s *Service) registerWorkspace(srv *httpx.Server) {
	p := httpx.APIPrefix
	tag := []string{"AI"}
	get := httpx.ProtectedOperation(http.MethodGet, p+"/workspaces/{workspaceId}/ai", "getWorkspaceAI",
		"Whether AI features are on in the workspace, where requests would go, the budget and this month's use")
	get.Tags = tag
	httpx.Register(srv, get, auth.Protected(s.getWorkspace))
	put := httpx.ProtectedOperation(http.MethodPut, p+"/workspaces/{workspaceId}/ai", "updateWorkspaceAI",
		"Turn AI features on or off for the workspace and set its own monthly budget. Owners only")
	put.Tags = tag
	httpx.Register(srv, put, auth.Protected(s.updateWorkspace))
}

func (s *Service) workspaceState(ctx context.Context, id uuid.UUID) (WorkspaceAIState, error) {
	ws, err := s.workspace(ctx, id)
	if err != nil {
		return WorkspaceAIState{}, err
	}
	c, err := s.config(ctx)
	if err != nil {
		return WorkspaceAIState{}, err
	}
	out := WorkspaceAIState{
		Enabled: ws.Enabled, Available: c.Endpoint != "" && c.Model != "", Redact: c.Redact,
		MonthlyTokenBudget: ws.Budget, EffectiveBudget: effectiveBudget(c.Budget, ws.Budget),
	}
	out.PersonalData = ws.PersonalData
	if out.Available {
		out.Host = hostOf(c.Endpoint)
		if local, err := s.hostPrivate(ctx, out.Host); err == nil {
			out.HostLocal = local
		}
	}
	// M7-D16: the limit on searches by meaning, a setting of the search module.
	if n, err := s.settings.Int(ctx, "search.meaning_per_minute"); err == nil {
		out.MeaningSearchesPerMinute = n
	}
	err = s.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(input_tokens + output_tokens), 0)::bigint, COALESCE(SUM(requests), 0)::bigint
		FROM deskdb.ai_usage WHERE workspace_id = $1 AND day >= $2::date`, id, monthStart(s.now())).
		Scan(&out.UsedThisMonth, &out.RequestsThisMonth)
	if err != nil {
		return WorkspaceAIState{}, fmt.Errorf("ai: read usage: %w", err)
	}
	return out, nil
}

func (s *Service) getWorkspace(ctx context.Context, in *wsInput, actor auth.Actor) (*wsOutput, error) {
	if _, err := s.authz.Require(ctx, actor.UserID, in.WorkspaceID, authz.ActionRead); err != nil {
		return nil, httpx.Err(err)
	}
	st, err := s.workspaceState(ctx, in.WorkspaceID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &wsOutput{Body: st}, nil
}

// updateWorkspace is for owners: it decides that this workspace's text may
// go to the provider.
func (s *Service) updateWorkspace(ctx context.Context, in *wsUpdateInput, actor auth.Actor) (*wsOutput, error) {
	if err := auth.RequireRecent(actor); err != nil {
		return nil, httpx.Err(err)
	}
	id := in.WorkspaceID
	if _, err := s.authz.Require(ctx, actor.UserID, id, authz.ActionSecurityManage); err != nil {
		return nil, httpx.Err(err)
	}
	if in.Body.MonthlyTokenBudget < 0 {
		return nil, httpx.Err(kernel.Invalid("The budget is a number of tokens, 0 or more."))
	}
	personal, err := s.checkPersonalSwitch(ctx, in.Body)
	if err != nil {
		return nil, httpx.Err(err)
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var before, beforePersonal bool
		var beforeBudget *int64
		if err := tx.QueryRow(ctx, `
			SELECT ai_enabled, ai_monthly_token_budget, ai_personal_data FROM deskdb.workspaces WHERE id = $1 FOR UPDATE`, id).
			Scan(&before, &beforeBudget, &beforePersonal); err != nil {
			return fmt.Errorf("ai: read workspace: %w", err)
		}
		var budget *int64
		if in.Body.MonthlyTokenBudget > 0 {
			budget = &in.Body.MonthlyTokenBudget
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.workspaces SET ai_enabled = $2, ai_monthly_token_budget = $3, updated_at = now() WHERE id = $1`,
			id, in.Body.Enabled, budget); err != nil {
			return fmt.Errorf("ai: update workspace: %w", err)
		}
		if before != in.Body.Enabled {
			if err := audit.Record(ctx, tx, audit.Entry{
				WorkspaceID: &id, ActorID: &actor.UserID, Action: audit.WorkspaceAIUpdate,
				ObjectType: "workspace", ObjectID: id.String(), IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
				Details: map[string]any{"enabled": in.Body.Enabled, "changed": true},
			}); err != nil {
				return err
			}
		}
		if personal != nil && *personal != beforePersonal {
			if err := s.setPersonal(ctx, tx, actor, id, *personal, in.Body.PersonalDataHost); err != nil {
				return err
			}
		}
		var was int64
		if beforeBudget != nil {
			was = *beforeBudget
		}
		if was != in.Body.MonthlyTokenBudget {
			if err := audit.Record(ctx, tx, audit.Entry{
				WorkspaceID: &id, ActorID: &actor.UserID, Action: audit.WorkspaceAIBudgetUpdate,
				ObjectType: "workspace", ObjectID: id.String(), IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
				Details: map[string]any{"from": was, "to": in.Body.MonthlyTokenBudget},
			}); err != nil {
				return err
			}
		}
		return outbox.Add(ctx, tx, outbox.Event{
			WorkspaceID: id, Topic: outbox.TopicWorkspace, Key: id, Name: outbox.EventWorkspaceChanged,
		})
	})
	if err != nil {
		return nil, httpx.Err(err)
	}
	st, err := s.workspaceState(ctx, id)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &wsOutput{Body: st}, nil
}
