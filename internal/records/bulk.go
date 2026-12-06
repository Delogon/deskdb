package records

// Edits and deletes over a filter (M7-D08). "Select all" on a large table
// selects by filter, not by loading ids: the request carries the filter and
// a job walks the matching records in batches by id, under one change set.
// The change set counts the records changed so far; the job row says how
// many there will be.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// BulkMaxRecords is the most records one bulk job changes. A change set is
// undone in one transaction that holds what the change did to every record
// (M6-A02), so a job stops short of a size that could not be undone.
const BulkMaxRecords = 1_000_000

// bulkChunk is how many records one write of a bulk job handles.
const bulkChunk = maxBatch

type bulkArgs struct {
	JobID   uuid.UUID `json:"jobId"`
	UserID  uuid.UUID `json:"userId"`
	TokenID uuid.UUID `json:"tokenId,omitempty"`
	Source  string    `json:"source"`
	// Channel is how the request came in, for the audit and the history.
	Spec api.BulkRecordsRequest `json:"spec"`
	// Table is the table the job writes to.
	Table uuid.UUID `json:"table"`
}

type snapshotTakenKey struct{}

// snapshotTaken reports that the safety snapshot of the write was taken already.
func snapshotTaken(ctx context.Context) bool { return ctx.Value(snapshotTakenKey{}) != nil }

// RegisterBulkJob adds the job that runs edits and deletes over a filter.
// Call it while the app is built, before the queue starts.
func (s *Service) RegisterBulkJob(q *jobs.Queue) {
	s.bulkJob = jobs.Register(q, "records.bulk", jobs.KindOptions{MaxAttempts: 1, Timeout: 12 * time.Hour},
		func(ctx context.Context, j jobs.Job[bulkArgs]) error { return s.runBulk(ctx, j.Args) })
	s.bulkJobSet = true
}

// SetBulkLimit lowers the most records a bulk job changes (tests).
func (s *Service) SetBulkLimit(n int64) { s.bulkLimit = n }

func (s *Service) bulkMax() int64 {
	if s.bulkLimit > 0 {
		return s.bulkLimit
	}
	return BulkMaxRecords
}

// bulkAction is the right a kind of bulk job needs.
func bulkAction(kind string) (authz.Action, error) {
	switch kind {
	case "update":
		return authz.ActionRecordWrite, nil
	case "delete":
		return authz.ActionRecordDelete, nil
	}
	return "", kernel.Invalid("Choose \"update\" or \"delete\".")
}

// matchWhere writes the WHERE of the records a bulk request selects, without
// the leading keyword; empty when everything matches.
func (s *Service) matchWhere(b *sqlbuilder.Builder, t tables.Table, spec api.BulkRecordsRequest) (string, error) {
	predicates, err := s.viewPredicates(b, t, Query{Filter: spec.Filter, Search: spec.Search, SearchFieldIDs: spec.SearchFieldIDs, collation: b.Collation()})
	if err != nil {
		return "", err
	}
	if len(predicates) == 0 {
		return "", nil
	}
	return sqlbuilder.And(predicates), nil
}

// matchCount counts the records the spec selects, up to limit+1.
func (s *Service) matchCount(ctx context.Context, tx pgx.Tx, t tables.Table, spec api.BulkRecordsRequest, limit int64) (int64, error) {
	collation, err := s.collationFor(ctx, t)
	if err != nil {
		return 0, err
	}
	b := sqlbuilder.New().WithCollation(collation).SQL("SELECT count(*) FROM (SELECT 1 FROM ").QualIdent(t.SchemaName, t.PhysicalName)
	where, err := s.matchWhere(b, t, spec)
	if err != nil {
		return 0, err
	}
	if where != "" {
		b.SQL(" WHERE ").SQL(where)
	}
	b.SQL(fmt.Sprintf(" LIMIT %d) c", limit+1))
	sql, args := b.Build()
	var n int64
	if err := tx.QueryRow(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// StartBulk validates a bulk request, counts what it selects and queues the
// job. The answer is the job, whose id is the change set it writes under.
func (s *Service) StartBulk(ctx context.Context, actor auth.Actor, tableID uuid.UUID, req api.BulkRecordsRequest) (api.BulkJob, error) {
	action, err := bulkAction(req.Kind)
	if err != nil {
		return api.BulkJob{}, err
	}
	if !s.bulkJobSet {
		return api.BulkJob{}, kernel.Conflict("Edits over a filter are not available here.")
	}
	if req.Kind == "update" && len(req.Values) == 0 {
		return api.BulkJob{}, kernel.Invalid("An edit needs at least one value.")
	}
	if req.Kind == "delete" && len(req.Values) > 0 {
		return api.BulkJob{}, kernel.Invalid("A delete takes no values.")
	}
	var job api.BulkJob
	var t tables.Table
	var total int64
	check := func() error {
		return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			var err error
			if t, err = s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, action); err != nil {
				return err
			}
			if req.Kind == "update" {
				if _, _, _, err := s.prepare(t, req.Values); err != nil {
					return err
				}
			}
			_, large := s.largeTable(ctx, t)
			if large {
				restore, err := limitStatements(ctx, tx, s.large.ListTimeout(ctx))
				if err != nil {
					return err
				}
				defer restore(ctx)
			}
			total, err = s.matchCount(ctx, tx, t, req, s.bulkMax())
			if err != nil {
				if isTimeout(err) {
					return s.slowListError(ctx, t, Query{Filter: req.Filter}, s.large.ListTimeout(ctx))
				}
				return fmt.Errorf("records: count a bulk request: %w", err)
			}
			return nil
		})
	}
	if err := check(); err != nil {
		return job, err
	}
	switch {
	case total == 0:
		return job, kernel.Invalid("No record matches the filter.")
	case total > s.bulkMax():
		return job, kernel.Invalid(fmt.Sprintf(
			"The filter selects more than %d records. One change holds at most that many, so that it can be undone; narrow the filter and repeat.", s.bulkMax()))
	}
	// A token's write takes its safety snapshot once, before the job.
	if err := s.safeguard(ctx, actor, tableID, action, int(total)); err != nil { // #nosec G115 -- bounded by bulkMax
		return job, err
	}
	id := kernel.NewID()
	var tokenID any
	if actor.TokenID != uuid.Nil {
		tokenID = actor.TokenID
	}
	var actorID any
	if actor.UserID != uuid.Nil {
		actorID = actor.UserID
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.changes (id, workspace_id, base_id, table_id, actor_id, token_id, source, kind, record_count, state)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 0, 'running')`,
			id, t.WorkspaceID, t.BaseID, t.ID, actorID, tokenID, sourceOf(ctx), req.Kind); err != nil {
			return fmt.Errorf("records: start bulk change: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.bulk_jobs (id, base_id, table_id, actor_id, token_id, kind, total)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, t.BaseID, t.ID, actorID, tokenID, req.Kind, total); err != nil {
			return fmt.Errorf("records: start bulk job: %w", err)
		}
		if _, err := s.bulkJob.Enqueue(ctx, tx, bulkArgs{
			JobID: id, UserID: actor.UserID, TokenID: actor.TokenID, Source: string(history.SourceFrom(ctx)), Spec: req, Table: t.ID,
		}); err != nil {
			return err
		}
		fields := []string{}
		for k := range req.Values {
			fields = append(fields, k)
		}
		return audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &t.WorkspaceID, ActorID: actorPtr(actor), Action: audit.RecordsBulkStarted,
			ObjectType: "table", ObjectID: t.ID.String(),
			Details: map[string]any{"baseId": t.BaseID, "kind": req.Kind, "fieldIds": fields, "records": total, "changeId": id},
		})
	})
	if err != nil {
		return job, err
	}
	return s.BulkJob(ctx, actor, tableID, id)
}

func actorPtr(actor auth.Actor) *uuid.UUID {
	if actor.UserID == uuid.Nil {
		return nil
	}
	id := actor.UserID
	return &id
}

// BulkJob reads the progress of a bulk job of a table the caller may read.
func (s *Service) BulkJob(ctx context.Context, actor auth.Actor, tableID, jobID uuid.UUID) (api.BulkJob, error) {
	var job api.BulkJob
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRead); err != nil {
			return err
		}
		var msg *string
		err := tx.QueryRow(ctx, `
			SELECT id, table_id, kind, state, total, done, error, created_at, finished_at
			FROM deskdb.bulk_jobs WHERE id = $1 AND table_id = $2`, jobID, tableID).
			Scan(&job.ID, &job.TableID, &job.Kind, &job.State, &job.Total, &job.Done, &msg, &job.CreatedAt, &job.FinishedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.NotFound("job")
		}
		if msg != nil {
			job.Error = *msg
		}
		return err
	})
	return job, err
}

// CancelBulk asks a running bulk job to stop after its current batch. What it
// changed so far stays one change set that can be undone.
func (s *Service) CancelBulk(ctx context.Context, actor auth.Actor, tableID, jobID uuid.UUID) (api.BulkJob, error) {
	job, err := s.BulkJob(ctx, actor, tableID, jobID)
	if err != nil {
		return job, err
	}
	action, _ := bulkAction(job.Kind)
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, action); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE deskdb.bulk_jobs SET cancel = true WHERE id = $1 AND state = 'running'`, jobID)
		return err
	}); err != nil {
		return job, err
	}
	return s.BulkJob(ctx, actor, tableID, jobID)
}

// matchingIDs returns the ids of the next records after the given one that the
// spec selects, in id order.
func (s *Service) matchingIDs(ctx context.Context, actor auth.Actor, tableID uuid.UUID, action authz.Action, spec api.BulkRecordsRequest, after uuid.UUID, n int) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, action)
		if err != nil {
			return err
		}
		collation, err := s.collationFor(ctx, t)
		if err != nil {
			return err
		}
		b := sqlbuilder.New().WithCollation(collation).SQL("SELECT ").SQL(column(t, colID)).SQL(" FROM ").QualIdent(t.SchemaName, t.PhysicalName)
		where, err := s.matchWhere(b, t, spec)
		if err != nil {
			return err
		}
		b.SQL(" WHERE ").SQL(column(t, colID)).SQL(" > ").Param(after)
		if where != "" {
			b.SQL(" AND ").SQL(where)
		}
		b.SQL(" ORDER BY ").SQL(column(t, colID)).SQL(fmt.Sprintf(" LIMIT %d", n))
		sql, args := b.Build()
		rows, err := tx.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
		if err != nil {
			return fmt.Errorf("records: match a bulk batch: %w", err)
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	return ids, err
}

// runBulk is the job of a bulk request.
func (s *Service) runBulk(ctx context.Context, a bulkArgs) (err error) {
	actor := auth.Actor{UserID: a.UserID, TokenID: a.TokenID}
	ctx = history.WithSource(ctx, history.Source(a.Source))
	ctx = auth.WithActor(ctx, actor)
	state, done := "done", int64(0)
	defer func() {
		if err != nil && state == "done" {
			state = "failed"
		}
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		s.finishBulk(context.WithoutCancel(ctx), a, state, msg)
		if err != nil {
			err = jobs.Permanent(err)
		}
	}()
	if a.TokenID != uuid.Nil {
		live, lerr := auth.LiveTokens(ctx, s.pool, []uuid.UUID{a.TokenID})
		if lerr != nil {
			return lerr
		}
		lt, ok := live[a.TokenID]
		if !ok {
			return kernel.Forbidden("The token that asked for this change no longer works.")
		}
		ctx = authz.WithGrant(auth.Assured(ctx, lt.Actor), lt.Grant)
	}
	action, err := bulkAction(a.Spec.Kind)
	if err != nil {
		return err
	}
	ctx, _ = history.ResumeChange(ctx, a.JobID, a.Spec.Kind, a.Table, uuid.Nil)
	ctx = context.WithValue(ctx, snapshotTakenKey{}, true)

	var after uuid.UUID
	for {
		ids, err := s.matchingIDs(ctx, actor, a.Table, action, a.Spec, after, bulkChunk)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		after = ids[len(ids)-1]
		switch a.Spec.Kind {
		case "update":
			patches := make([]api.RecordPatch, len(ids))
			for i, id := range ids {
				patches[i] = api.RecordPatch{ID: id, Values: a.Spec.Values}
			}
			_, err = s.Update(ctx, actor, a.Table, patches)
		default:
			_, err = s.Delete(ctx, actor, a.Table, ids)
		}
		if err != nil && !kernel.AsNotFound(err) {
			return err
		}
		done += int64(len(ids))
		var cancel bool
		if err := s.pool.QueryRow(ctx, `UPDATE deskdb.bulk_jobs SET done = $2 WHERE id = $1 RETURNING cancel`, a.JobID, done).Scan(&cancel); err != nil {
			return err
		}
		if cancel {
			state = "cancelled"
			return nil
		}
	}
}

// finishBulk ends the job and its change set. A change that wrote nothing
// leaves no row; one that wrote something stays, done, and can be undone.
func (s *Service) finishBulk(ctx context.Context, a bulkArgs, state, msg string) {
	var done int64
	var workspace uuid.UUID
	var base uuid.UUID
	_ = s.pool.QueryRow(ctx, `
		UPDATE deskdb.bulk_jobs j SET state = $2, error = nullif($3, ''), finished_at = now()
		FROM deskdb.bases b WHERE j.id = $1 AND b.id = j.base_id
		RETURNING j.done, b.workspace_id, j.base_id`, a.JobID, state, msg).Scan(&done, &workspace, &base)
	var written int
	_ = s.pool.QueryRow(ctx, `SELECT record_count FROM deskdb.changes WHERE id = $1`, a.JobID).Scan(&written)
	if written == 0 {
		_, _ = s.pool.Exec(ctx, `DELETE FROM deskdb.changes WHERE id = $1`, a.JobID)
	} else {
		_, _ = s.pool.Exec(ctx, `UPDATE deskdb.changes SET state = 'done', error = nullif($2, '') WHERE id = $1`, a.JobID, msg)
	}
	_ = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return audit.Record(ctx, tx, audit.Entry{
			WorkspaceID: &workspace, ActorID: actorPtr(auth.Actor{UserID: a.UserID}), Action: audit.RecordsBulkFinished,
			ObjectType: "table", ObjectID: a.Table.String(),
			Details: map[string]any{"baseId": base, "kind": a.Spec.Kind, "state": state, "records": written, "changeId": a.JobID},
		})
	})
}
