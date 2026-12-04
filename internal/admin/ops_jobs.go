package admin

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/jobs"
)

type listJobsInput struct {
	State  string `query:"state,omitempty" enum:"failed,dead" doc:"Only failed jobs (waiting to retry) or only dead ones. Absent: both."`
	Limit  int    `query:"limit,omitempty" minimum:"1" maximum:"200" default:"25"`
	Offset int    `query:"offset,omitempty" minimum:"0" default:"0"`
}

// JobsOverview is the queue as the admin panel's Jobs section shows it.
type JobsOverview struct {
	// Counts is how many jobs there are of each kind and state, for every
	// state the table holds (finished jobs are removed after a few days).
	Counts []jobs.KindCount `json:"counts"`
	// Items are the failed and dead jobs, newest first.
	Items []jobs.Problem `json:"items"`
	// Total is how many jobs match the state filter.
	Total int `json:"total"`
}

type jobsOutput struct{ Body JobsOverview }

func (o *Ops) listJobs(ctx context.Context, in *listJobsInput, _ auth.Actor) (*jobsOutput, error) {
	counts, err := jobs.CountsByKind(ctx, o.pool)
	if err != nil {
		return nil, httpx.Err(err)
	}
	page, err := o.jobs.Problems(ctx, in.State, in.Limit, in.Offset)
	if err != nil {
		return nil, httpx.Err(err)
	}
	if counts == nil {
		counts = []jobs.KindCount{}
	}
	return &jobsOutput{Body: JobsOverview{Counts: counts, Items: page.Items, Total: page.Total}}, nil
}

func (o *Ops) retryJob(ctx context.Context, in *jobInput, actor auth.Actor) (*httpx.NoContent, error) {
	return o.changeJob(ctx, in, actor, true)
}

func (o *Ops) discardJob(ctx context.Context, in *jobInput, actor auth.Actor) (*httpx.NoContent, error) {
	return o.changeJob(ctx, in, actor, false)
}

// changeJob applies a job action and its audit event in one transaction.
func (o *Ops) changeJob(ctx context.Context, in *jobInput, actor auth.Actor, retry bool) (*httpx.NoContent, error) {
	err := pgx.BeginFunc(ctx, o.pool, func(tx pgx.Tx) error {
		var kind string
		var err error
		action := audit.AdminJobDiscard
		if retry {
			action = audit.AdminJobRetry
			kind, err = o.jobs.Retry(ctx, tx, in.JobID)
		} else {
			kind, err = o.jobs.Discard(ctx, tx, in.JobID)
		}
		if err != nil {
			return err
		}
		id := actor.UserID
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &id, Action: action, ObjectType: "job", ObjectID: in.JobID.String(),
			Details: map[string]any{"kind": kind},
		})
	})
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}
