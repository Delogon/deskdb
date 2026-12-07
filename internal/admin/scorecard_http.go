package admin

import (
	"context"
	"net/http"
	"time"

	"github.com/Delogon/deskdb/internal/admin/adminroute"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/scorecard"
)

// ScorecardReport is the setup scorecard.
type ScorecardReport struct {
	Checks      []scorecard.ScorecardRow   `json:"checks" nullable:"false"`
	Summary     scorecard.ScorecardSummary `json:"summary"`
	EvaluatedAt time.Time                  `json:"evaluatedAt"`
	// UpdateCheck is the setting the scorecard itself changes.
	UpdateCheck bool `json:"updateCheck" doc:"Whether the server looks up the latest release on GitHub once a day. Off by default."`
}

type scorecardOutput struct{ Body ScorecardReport }

func (o *Ops) registerScorecard(srv *httpx.Server) {
	httpx.Register(srv,
		adminroute.Operation(http.MethodGet, adminroute.Path+"/scorecard", "getAdminScorecard",
			"The setup scorecard: one row per check, pass, warning, failing or skipped, why it matters and where to fix it"),
		adminroute.Guard(o.getScorecard))
	httpx.Register(srv,
		adminroute.Operation(http.MethodPut, adminroute.Path+"/scorecard/settings", "updateAdminScorecardSettings",
			"Turn the update check on or off"),
		adminroute.Guard(o.updateScorecard))
}

func (o *Ops) report(ctx context.Context) (ScorecardReport, error) {
	rows := o.scorecard.Evaluate(ctx, o.checkEnv())
	update, err := o.store.Bool(ctx, KeyUpdateCheck)
	if err != nil {
		return ScorecardReport{}, err
	}
	return ScorecardReport{
		Checks: rows, Summary: scorecard.Summarize(rows), EvaluatedAt: time.Now().UTC(),
		UpdateCheck: update,
	}, nil
}

// scorecardInput carries the language the response is written in.
type scorecardInput struct {
	AcceptLanguage string `header:"Accept-Language"`
}

func (o *Ops) getScorecard(ctx context.Context, in *scorecardInput, _ auth.Actor) (*scorecardOutput, error) {
	r, err := o.report(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	r.Checks = o.scorecard.Localize(r.Checks, in.AcceptLanguage)
	return &scorecardOutput{Body: r}, nil
}

// ScorecardSettings is the change an admin makes. An absent field stays as it is.
type ScorecardSettings struct {
	UpdateCheck *bool `json:"updateCheck,omitempty"`
}

type updateScorecardInput struct {
	scorecardInput
	Body ScorecardSettings
}

func (o *Ops) updateScorecard(ctx context.Context, in *updateScorecardInput, actor auth.Actor) (*scorecardOutput, error) {
	changes := map[string]any{}
	if in.Body.UpdateCheck != nil {
		changes[KeyUpdateCheck] = *in.Body.UpdateCheck
	}
	if err := o.store.Update(ctx, actor.UserID, changes); err != nil {
		return nil, httpx.Err(err)
	}
	r, err := o.report(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	r.Checks = o.scorecard.Localize(r.Checks, in.AcceptLanguage)
	return &scorecardOutput{Body: r}, nil
}
