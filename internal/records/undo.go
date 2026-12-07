package records

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/trash"
)

// Undo (M6-A02) reverses a change as a new change of kind undo. It runs as the
// person (or token) asking, through the normal write functions, so history,
// outbox, webhooks, automations, realtime and field rules behave as for any
// write. An undo is itself a change and can be undone: that redoes it.

const (
	// maxUndoInRequest is how many records an undo reverses within the
	// request. A larger change runs as a job (records.undo).
	maxUndoInRequest = 5000
	// undoChunk is how many records one write of an undo handles.
	undoChunk = 500
	// undoPage is how many history entries are read at once.
	undoPage = 2000
)

// errUndoRefused rolls the undo back when conflicts forbid it; the answer
// carries the conflicts.
var errUndoRefused = errors.New("records: undo refused")

type undoArgs struct {
	ChangeID uuid.UUID `json:"changeId"`
	UndoID   uuid.UUID `json:"undoId"`
	UserID   uuid.UUID `json:"userId"`
	TokenID  uuid.UUID `json:"tokenId,omitempty"`
	Source   string    `json:"source"`
	Partial  bool      `json:"partial"`
}

// RegisterUndoJob adds the job that runs the undo of a large change. Call it
// while the app is built, before the queue starts.
func (s *Service) RegisterUndoJob(q *jobs.Queue) error {
	// The work is one transaction and undoInTx refuses a change that was
	// undone, so a run the crash of the server cut short may safely run again.
	// Every error of the work itself is permanent (see runUndoJob).
	s.undoJob = jobs.Register(q, "records.undo", jobs.KindOptions{MaxAttempts: 3, Timeout: 2 * time.Hour},
		func(ctx context.Context, j jobs.Job[undoArgs]) error { return s.runUndoJob(ctx, j.Args) })
	s.undoJobSet = true
	sweep := jobs.Register(q, UndoSweepKind, jobs.KindOptions{MaxAttempts: 3},
		func(ctx context.Context, _ jobs.Job[struct{}]) error {
			_, err := s.SweepUndos(ctx)
			return err
		})
	return sweep.Every(UndoSweepKind, "@every 10m", struct{}{})
}

// UndoSweepKind is the job that ends undos whose job is gone.
const UndoSweepKind = "records.undo_sweep"

// undoSweepMargin is how long an undo change may be running without a live job
// before the sweep fails it: the job row is written in the transaction that
// starts the change, so any gap is a job that ended without finishing it.
const undoSweepMargin = 5 * time.Minute

// SweepUndos marks every undo change that is still running although its job
// is dead, gone or finished as failed ("interrupted"), so the original change
// can be undone again and history retention can prune the row. It returns how
// many it ended.
func (s *Service) SweepUndos(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE deskdb.changes c SET state = 'failed',
			error = 'The undo was interrupted before it finished. Nothing was undone; try again.'
		WHERE c.kind = 'undo' AND c.state = 'running'
		  AND c.created_at < now() - $1::interval
		  AND NOT EXISTS (
			SELECT 1 FROM deskdb.jobs j
			WHERE j.kind = 'records.undo' AND j.payload->>'undoId' = c.id::text
			  AND j.state IN ('queued', 'running', 'failed'))`,
		fmt.Sprintf("%d seconds", int(undoSweepMargin.Seconds())))
	if err != nil {
		return 0, fmt.Errorf("records: sweep interrupted undos: %w", err)
	}
	return tag.RowsAffected(), nil
}

// UndoConflictsError is the answer of an undo that conflicts forbid: nothing
// was undone. It is a problem document with the conflicts in it.
type UndoConflictsError struct {
	Result api.UndoResult
}

func (e *UndoConflictsError) Error() string {
	return fmt.Sprintf("%d records have a conflict, so nothing was undone", len(e.Result.Conflicts))
}

// Undo reverses a change. Without partial, a single conflict undoes nothing
// and the answer is an *UndoConflictsError that lists them; with it the
// records without a conflict are reversed and the conflicts come back in the
// result. A change of more than 5,000 records runs as a job: the result says
// so (state running) and the change view shows when it is done.
func (s *Service) Undo(ctx context.Context, actor auth.Actor, changeID uuid.UUID, partial bool) (api.UndoResult, error) {
	c, caller, err := s.loadChange(ctx, s.pool, actor, changeID, false)
	if err != nil {
		return api.UndoResult{}, err
	}
	if err := s.undoAllowed(ctx, actor, caller, &c); err != nil {
		return api.UndoResult{}, err
	}
	if why, err := s.tooOld(ctx, s.pool, &c); err != nil {
		return api.UndoResult{}, err
	} else if why != "" {
		return api.UndoResult{}, kernel.Conflict(why)
	}
	ctx, uc := history.NewChange(ctx, history.KindUndo, c.TableID)
	uc.UndoOf = c.ID
	if err := s.safeguard(ctx, actor, c.TableID, authz.ActionRecordWrite, c.RecordCount); err != nil {
		return api.UndoResult{}, err
	}

	if c.RecordCount > maxUndoInRequest && s.undoJobSet {
		result, err := s.startUndoJob(ctx, actor, c, uc, partial)
		result.Warning = uc.Warning()
		return result, err
	}
	var result api.UndoResult
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		result, err = s.undoInTx(ctx, tx, actor, caller, c.ID, uc, partial)
		return err
	})
	result.Warning = uc.Warning()
	if errors.Is(err, errUndoRefused) {
		return result, &UndoConflictsError{Result: result}
	}
	return result, err
}

// undoAllowed turns a refusing verdict into the error a client gets: 403 for
// who may not, 409 for a change that cannot be undone now.
func (s *Service) undoAllowed(ctx context.Context, actor auth.Actor, caller baseCaller, c *changeRow) error {
	ok, why := s.undoVerdict(ctx, actor, caller, c)
	if ok {
		return nil
	}
	if c.State == "running" || c.State == "failed" || c.UndoneBy != nil {
		return kernel.Conflict(why)
	}
	return kernel.Forbidden(why)
}

// startUndoJob records the undo as a running change and queues the work.
func (s *Service) startUndoJob(ctx context.Context, actor auth.Actor, c changeRow, uc *history.Change, partial bool) (api.UndoResult, error) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var busy bool
		if err := tx.QueryRow(ctx, `
			SELECT undone_by IS NOT NULL OR EXISTS (SELECT 1 FROM deskdb.changes WHERE undo_of = $1 AND state = 'running')
			FROM deskdb.changes WHERE id = $1 FOR UPDATE`, c.ID).Scan(&busy); err != nil {
			return kernel.NotFound("change")
		}
		if busy {
			return kernel.Conflict("This change is already being undone, or was undone.")
		}
		var tokenID any
		if actor.TokenID != uuid.Nil {
			tokenID = actor.TokenID
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.changes (id, workspace_id, base_id, table_id, actor_id, token_id, source, kind, record_count, undo_of, state)
			VALUES ($1, $2, $3, $4, $5, $6, $7, 'undo', 0, $8, 'running')`,
			uc.ID, c.workspaceID, c.BaseID, c.TableID, actor.UserID, tokenID, sourceOf(ctx), c.ID); err != nil {
			return fmt.Errorf("records: start undo: %w", err)
		}
		_, err := s.undoJob.Enqueue(ctx, tx, undoArgs{
			ChangeID: c.ID, UndoID: uc.ID, UserID: actor.UserID, TokenID: actor.TokenID,
			Source: string(history.SourceFrom(ctx)), Partial: partial,
		})
		return err
	})
	if err != nil {
		return api.UndoResult{}, err
	}
	id := uc.ID
	return api.UndoResult{ChangeID: &id, State: "running", Conflicts: []api.UndoConflict{}}, nil
}

// sourceOf is the source a write made with ctx names in the changes table.
func sourceOf(ctx context.Context) string {
	source := history.SourceFrom(ctx)
	if source == history.SourceAPI && auth.ChannelFrom(ctx) == auth.ChannelMCP {
		source = history.SourceMCP
	}
	return string(source)
}

// runUndoJob is the job of an undo that was too large for its request.
func (s *Service) runUndoJob(ctx context.Context, a undoArgs) (err error) {
	actor := auth.Actor{UserID: a.UserID, TokenID: a.TokenID}
	ctx = history.WithSource(ctx, history.Source(a.Source))
	ctx = auth.WithActor(ctx, actor)
	defer func() {
		state, msg := "done", ""
		if err != nil {
			state, msg = "failed", err.Error()
			var refused *UndoConflictsError
			if errors.As(err, &refused) {
				msg = fmt.Sprintf("%d records have a conflict, so nothing was undone.", len(refused.Result.Conflicts))
			}
		}
		_, uerr := s.pool.Exec(context.WithoutCancel(ctx), `UPDATE deskdb.changes SET state = $2, error = nullif($3, '') WHERE id = $1`, a.UndoID, state, msg)
		if uerr != nil && err == nil {
			err = uerr
		}
		if err != nil {
			err = jobs.Permanent(err)
		}
	}()
	// The job acts with the token's grant as it stands now, as the request
	// did: a token revoked or narrowed since may no longer undo.
	if a.TokenID != uuid.Nil {
		live, lerr := auth.LiveTokens(ctx, s.pool, []uuid.UUID{a.TokenID})
		if lerr != nil {
			return lerr
		}
		lt, ok := live[a.TokenID]
		if !ok {
			return kernel.Forbidden("The token that asked for this undo no longer works.")
		}
		ctx = authz.WithGrant(auth.Assured(ctx, lt.Actor), lt.Grant)
	}
	c, caller, err := s.loadChange(ctx, s.pool, actor, a.ChangeID, false)
	if err != nil {
		return err
	}
	if err := s.undoAllowed(ctx, actor, caller, &c); err != nil {
		return err
	}
	ctx, _ = history.ResumeChange(ctx, a.UndoID, history.KindUndo, c.TableID, c.ID)
	uc := history.CurrentChange(ctx)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		_, err := s.undoInTx(ctx, tx, actor, caller, c.ID, uc, a.Partial)
		return err
	})
	if errors.Is(err, errUndoRefused) {
		return &UndoConflictsError{}
	}
	return err
}

// undoInTx plans and applies the undo of a change in tx. When conflicts forbid
// it, it returns errUndoRefused with the conflicts in the result.
func (s *Service) undoInTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, caller baseCaller, changeID uuid.UUID, uc *history.Change, partial bool) (api.UndoResult, error) {
	result := api.UndoResult{State: "done", Conflicts: []api.UndoConflict{}}
	c, _, err := s.loadChange(ctx, tx, actor, changeID, true)
	if err != nil {
		return result, err
	}
	// The change may have been undone since the request looked at it.
	if c.UndoneBy != nil {
		return result, kernel.Conflict("This change was already undone.")
	}
	plan, err := s.planUndo(ctx, tx, actor, caller, changeID, partial, c.RecordCount)
	if err != nil {
		return result, err
	}
	if len(plan.conflicts) > 0 && !partial {
		result.Conflicts, err = s.labelConflicts(ctx, tx, plan)
		if err != nil {
			return result, err
		}
		return result, errUndoRefused
	}

	undone := 0
	failed := func(n *recNet, err error) {
		reason := "The record could not be changed back."
		var invalid *kernel.InvalidError
		var conflict *kernel.ConflictError
		var forbidden *kernel.ForbiddenError
		switch {
		case errors.As(err, &invalid):
			reason = invalid.Reason
		case errors.As(err, &conflict):
			reason = conflict.Reason
		case errors.As(err, &forbidden):
			reason = forbidden.Reason
		}
		plan.conflicts = append(plan.conflicts, api.UndoConflict{RecordID: n.key.record, TableID: n.key.table, Reason: reason})
		plan.conflicted[n.key] = n
	}
	// A created record is trashed first, so that a record the change deleted
	// can come back with a value that was unique only between them.
	for _, tableID := range plan.tableOrder {
		t := plan.tables[tableID]
		n, err := guarded(ctx, tx, partial, plan.trash[tableID], failed, func(sp pgx.Tx, batch []*recNet) error {
			_, err := s.deleteInTx(ctx, sp, actor, t, recordIDs(batch))
			return err
		})
		if err != nil {
			return result, err
		}
		undone += n
	}
	for _, tableID := range plan.tableOrder {
		n, err := guarded(ctx, tx, partial, plan.restore[tableID], failed, func(sp pgx.Tx, batch []*recNet) error {
			return s.restoreRecordsTx(ctx, sp, actor, plan.tables[tableID], batch)
		})
		if err != nil {
			return result, err
		}
		undone += n
	}
	for _, tableID := range plan.tableOrder {
		t := plan.tables[tableID]
		n, err := guarded(ctx, tx, partial, plan.write[tableID], failed, func(sp pgx.Tx, batch []*recNet) error {
			patches := make([]api.RecordPatch, len(batch))
			for i, n := range batch {
				patches[i] = patchOf(n)
			}
			_, err := s.UpdateTx(ctx, sp, actor, t, patches)
			return err
		})
		if err != nil {
			return result, err
		}
		undone += n
	}
	if len(plan.conflicts) > 0 && !partial {
		// A write that failed only now (a unique value, say) is a conflict too.
		result.Conflicts, err = s.labelConflicts(ctx, tx, plan)
		if err != nil {
			return result, err
		}
		return result, errUndoRefused
	}
	result.Undone = undone
	if result.Conflicts, err = s.labelConflicts(ctx, tx, plan); err != nil {
		return result, err
	}
	if undone > 0 {
		id := uc.ID
		result.ChangeID = &id
		if _, err := tx.Exec(ctx, `UPDATE deskdb.changes SET undone_by = $2 WHERE id = $1`, c.ID, uc.ID); err != nil {
			return result, fmt.Errorf("records: undo: mark the change: %w", err)
		}
		// Undoing an undo applies the original change again: it can be undone
		// once more.
		if c.UndoOf != nil {
			if _, err := tx.Exec(ctx, `UPDATE deskdb.changes SET undone_by = NULL WHERE id = $1 AND undone_by = $2`, *c.UndoOf, c.ID); err != nil {
				return result, fmt.Errorf("records: undo: mark the change: %w", err)
			}
		}
		if err := s.auditUndo(ctx, tx, actor, c, uc.ID, undone, len(result.Conflicts)); err != nil {
			return result, err
		}
	}
	return result, nil
}

func (s *Service) auditUndo(ctx context.Context, tx pgx.Tx, actor auth.Actor, c changeRow, undoID uuid.UUID, undone, conflicts int) error {
	var actorID *uuid.UUID
	if actor.UserID != uuid.Nil {
		actorID = &actor.UserID
	}
	return audit.Add(ctx, tx, audit.Entry{
		WorkspaceID: &c.workspaceID, ActorID: actorID, Action: audit.ChangeUndo,
		ObjectType: "base", ObjectID: c.BaseID.String(),
		IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
		Details: map[string]any{"changeId": c.ID, "undoId": undoID, "undone": undone, "conflicts": conflicts},
	})
}

// guarded applies fn to items in chunks, each in a savepoint. Without partial,
// an error ends the undo. With it, a chunk that fails is split until the
// records that cannot be changed are found; those become conflicts.
func guarded(ctx context.Context, tx pgx.Tx, partial bool, items []*recNet, failed func(*recNet, error), fn func(pgx.Tx, []*recNet) error) (int, error) {
	done := 0
	var run func(batch []*recNet) error
	run = func(batch []*recNet) error {
		sp, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		err = fn(sp, batch)
		if err == nil {
			if err := sp.Commit(ctx); err != nil {
				return err
			}
			done += len(batch)
			return nil
		}
		_ = sp.Rollback(ctx)
		if !partial || !isRecordError(err) {
			return err
		}
		if len(batch) == 1 {
			failed(batch[0], err)
			return nil
		}
		mid := len(batch) / 2
		if err := run(batch[:mid]); err != nil {
			return err
		}
		return run(batch[mid:])
	}
	for start := 0; start < len(items); start += undoChunk {
		if err := run(items[start:min(start+undoChunk, len(items))]); err != nil {
			return done, err
		}
	}
	return done, nil
}

// isRecordError reports whether an error is about the records written, as
// opposed to the database failing.
func isRecordError(err error) bool {
	var invalid *kernel.InvalidError
	var conflict *kernel.ConflictError
	var forbidden *kernel.ForbiddenError
	var notFound *kernel.NotFoundError
	return errors.As(err, &invalid) || errors.As(err, &conflict) || errors.As(err, &forbidden) || errors.As(err, &notFound)
}

// restoreRecordsTx puts the records back from the trash, as a restore does.
func (s *Service) restoreRecordsTx(ctx context.Context, tx pgx.Tx, actor auth.Actor, t tables.Table, nets []*recNet) error {
	return trash.RestoreObjectsTx(ctx, tx, actor, trash.KindRecord, t.ID, recordIDs(nets), s.restore)
}

// labelConflicts names the records of the conflicts, as far as the caller may
// see them.
func (s *Service) labelConflicts(ctx context.Context, tx pgx.Tx, plan *undoPlan) ([]api.UndoConflict, error) {
	out := append([]api.UndoConflict{}, plan.conflicts...)
	byTable := map[uuid.UUID][]int{}
	var items []diffSource
	for _, c := range out {
		n := plan.conflicted[recKey{c.TableID, c.RecordID}]
		if n == nil {
			continue
		}
		byTable[c.TableID] = append(byTable[c.TableID], len(items))
		items = append(items, diffSource{table: c.TableID, record: c.RecordID, action: n.lastAction, changes: n.changes()})
	}
	for tableID, idx := range byTable {
		t, ok := plan.tables[tableID]
		if !ok {
			continue
		}
		labels := s.recordLabels(ctx, tx, t, items, idx)
		for i := range out {
			if out[i].TableID == tableID {
				out[i].Label = labels[out[i].RecordID]
			}
		}
	}
	return out, nil
}

// sameJSON reports whether two canonical values are the same value. The
// history stores values as jsonb, which rewrites white space and the order of
// keys, so they are compared as values.
func sameJSON(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	if bytes.Equal(a, b) {
		return true
	}
	decode := func(raw json.RawMessage) (any, bool) {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var v any
		return v, dec.Decode(&v) == nil
	}
	x, okX := decode(a)
	y, okY := decode(b)
	return okX && okY && reflect.DeepEqual(x, y)
}
