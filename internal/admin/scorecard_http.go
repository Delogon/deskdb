package admin

import (
	"context"
	"net/http"
	"time"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// ScorecardReport is the setup scorecard.
type ScorecardReport struct {
	Checks      []ScorecardRow   `json:"checks" nullable:"false"`
	Summary     ScorecardSummary `json:"summary"`
	EvaluatedAt time.Time        `json:"evaluatedAt"`
	// SecretKeyConfirmed and UpdateCheck are the two settings the scorecard
	// itself changes.
	SecretKeyConfirmed bool `json:"secretKeyConfirmed"`
	UpdateCheck        bool `json:"updateCheck" doc:"Whether the server looks up the latest release on GitHub once a day. Off by default."`
}

type scorecardOutput struct{ Body ScorecardReport }

func (o *Ops) registerScorecard(srv *httpx.Server) {
	httpx.Register(srv,
		Operation(http.MethodGet, Path+"/scorecard", "getAdminScorecard",
			"The setup scorecard: one row per check, pass, warning, failing or skipped, why it matters and where to fix it"),
		Guard(o.getScorecard))
	httpx.Register(srv,
		Operation(http.MethodPut, Path+"/scorecard/settings", "updateAdminScorecardSettings",
			"Confirm that the secret key is backed up, or turn the update check on or off"),
		Guard(o.updateScorecard))
}

func (o *Ops) report(ctx context.Context) (ScorecardReport, error) {
	rows := o.scorecard.Evaluate(ctx, o.checkEnv())
	confirmed, err := o.store.Bool(ctx, KeySecretKeyConfirmed)
	if err != nil {
		return ScorecardReport{}, err
	}
	update, err := o.store.Bool(ctx, KeyUpdateCheck)
	if err != nil {
		return ScorecardReport{}, err
	}
	return ScorecardReport{
		Checks: rows, Summary: Summarize(rows), EvaluatedAt: time.Now().UTC(),
		SecretKeyConfirmed: confirmed, UpdateCheck: update,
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
	r.Checks = LocalizeRows(r.Checks, in.AcceptLanguage)
	return &scorecardOutput{Body: r}, nil
}

// ScorecardSettings is the change an admin makes. An absent field stays as it is.
type ScorecardSettings struct {
	SecretKeyConfirmed *bool `json:"secretKeyConfirmed,omitempty"`
	UpdateCheck        *bool `json:"updateCheck,omitempty"`
}

type updateScorecardInput struct {
	scorecardInput
	Body ScorecardSettings
}

func (o *Ops) updateScorecard(ctx context.Context, in *updateScorecardInput, actor auth.Actor) (*scorecardOutput, error) {
	changes := map[string]any{}
	if in.Body.SecretKeyConfirmed != nil {
		changes[KeySecretKeyConfirmed] = *in.Body.SecretKeyConfirmed
	}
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
	r.Checks = LocalizeRows(r.Checks, in.AcceptLanguage)
	return &scorecardOutput{Body: r}, nil
}
