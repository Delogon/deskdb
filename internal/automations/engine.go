package automations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/notifications"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/tables"
)

// Run statuses.
const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusSkipped   = "skipped"
)

// ------------------------------------------------------------- chains

type chainKey struct{}

// withChain marks writes made with ctx as made by a run that the chain of
// automations led to, the running one last.
func withChain(ctx context.Context, chain []uuid.UUID) context.Context {
	return context.WithValue(ctx, chainKey{}, chain)
}

// chainFrom returns the chain of the run that ctx writes for, or nil for a
// write that no automation made.
func chainFrom(ctx context.Context) []uuid.UUID {
	chain, _ := ctx.Value(chainKey{}).([]uuid.UUID)
	return chain
}

// allowed reports whether a write made by a run of chain may start a run of
// the automation: the chain must not be at its longest, and the automation's
// own runs may appear in it at most loopLimit times.
func allowed(chain []uuid.UUID, automationID uuid.UUID, loopLimit int) bool {
	if len(chain) >= MaxChain {
		return false
	}
	seen := 0
	for _, id := range chain {
		if id == automationID {
			seen++
		}
	}
	return seen <= loopLimit
}

// ------------------------------------------------------------- firing

// pending is a run about to be queued.
type pending struct {
	automationID uuid.UUID
	trigger      map[string]any
}

// OnRecordWrites is the records module's write hook. It starts a run of every
// enabled automation whose trigger the writes fire, in the transaction of the
// writes, so a run exists exactly when the change that fired it commits.
func (s *Service) OnRecordWrites(ctx context.Context, tx pgx.Tx, w records.Writes) error {
	rows, err := tx.Query(ctx, `
		SELECT id, trigger, loop_limit FROM deskdb.automations
		WHERE trigger_table_id = $1 AND enabled`, w.TableID)
	if err != nil {
		return fmt.Errorf("automations: find triggers: %w", err)
	}
	type candidate struct {
		id        uuid.UUID
		trigger   api.AutomationTrigger
		loopLimit int
	}
	var found []candidate
	for rows.Next() {
		var c candidate
		var raw []byte
		if err := rows.Scan(&c.id, &raw, &c.loopLimit); err != nil {
			rows.Close()
			return fmt.Errorf("automations: find triggers: %w", err)
		}
		if err := json.Unmarshal(raw, &c.trigger); err != nil {
			rows.Close()
			return fmt.Errorf("automations: read trigger: %w", err)
		}
		found = append(found, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("automations: find triggers: %w", err)
	}
	if len(found) == 0 {
		return nil
	}

	chain := chainFrom(ctx)
	var runs []pending
	for _, c := range found {
		wt, ok := s.triggers[c.trigger.Type].(WriteTrigger)
		if !ok {
			continue
		}
		if !allowed(chain, c.id, c.loopLimit) {
			s.log.Debug("automations: loop protection stopped a run", "automation", c.id, "depth", len(chain))
			continue
		}
		for _, r := range w.Records {
			data, ok := wt.Fires(c.trigger, w, r)
			if !ok {
				continue
			}
			if len(runs) >= maxRunsPerWrite {
				s.log.Warn("automations: a write fired too many runs; the rest were not started",
					"table", w.TableID, "limit", maxRunsPerWrite)
				return s.enqueue(ctx, tx, chain, runs)
			}
			runs = append(runs, pending{automationID: c.id, trigger: data})
		}
	}
	return s.enqueue(ctx, tx, chain, runs)
}

// enqueue stores queued runs and their jobs.
func (s *Service) enqueue(ctx context.Context, tx pgx.Tx, chain []uuid.UUID, runs []pending) error {
	if len(runs) == 0 {
		return nil
	}
	if chain == nil {
		chain = []uuid.UUID{}
	}
	ids := kernel.NewIDs(len(runs))
	automationIDs := make([]uuid.UUID, len(runs))
	triggers := make([]string, len(runs))
	args := make([]runArgs, len(runs))
	for i, r := range runs {
		raw, err := json.Marshal(r.trigger)
		if err != nil {
			return fmt.Errorf("automations: encode trigger data: %w", err)
		}
		automationIDs[i], triggers[i], args[i] = r.automationID, string(raw), runArgs{RunID: ids[i]}
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO deskdb.automation_runs (id, automation_id, trigger, chain)
		SELECT id, automation_id, trigger::jsonb, $4::uuid[]
		FROM unnest($1::uuid[], $2::uuid[], $3::text[]) AS r(id, automation_id, trigger)`,
		ids, automationIDs, triggers, chain); err != nil {
		return fmt.Errorf("automations: queue runs: %w", err)
	}
	_, err := s.runKind.EnqueueMany(ctx, tx, args)
	return err
}

// Fire starts a run of an enabled automation with the given trigger data. It
// is how a trigger that is neither a write nor a schedule trigger, such as a
// received webhook, fires. Pass tx to start the run with a change of the
// caller's; it then exists exactly when that change commits.
func (s *Service) Fire(ctx context.Context, tx pgx.Tx, automationID uuid.UUID, data map[string]any) error {
	var enabled bool
	var triggerType string
	err := tx.QueryRow(ctx, `SELECT enabled, trigger_type FROM deskdb.automations WHERE id = $1`, automationID).
		Scan(&enabled, &triggerType)
	if errors.Is(err, pgx.ErrNoRows) {
		return kernel.NotFound("automation")
	}
	if err != nil {
		return fmt.Errorf("automations: fire: %w", err)
	}
	if !enabled {
		return kernel.Conflict("The automation is turned off.")
	}
	run := firing(triggerType)
	for k, v := range data {
		run[k] = v
	}
	return s.enqueue(ctx, tx, chainFrom(ctx), []pending{{automationID: automationID, trigger: run}})
}

// FireSchedules starts a run of every enabled automation whose schedule is
// due, and moves each one to its next time. Runs missed while the server was
// down are made up once. A recurring job calls it every minute.
func (s *Service) FireSchedules(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT a.id, a.trigger, a.next_run_at FROM deskdb.automations a
			JOIN deskdb.bases b ON b.id = a.base_id
			WHERE a.enabled AND a.next_run_at <= now() AND b.deleted_at IS NULL
			ORDER BY a.next_run_at
			LIMIT 500
			FOR UPDATE OF a SKIP LOCKED`)
		if err != nil {
			return fmt.Errorf("automations: find due schedules: %w", err)
		}
		type due struct {
			id      uuid.UUID
			trigger api.AutomationTrigger
			at      time.Time
		}
		dues, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (due, error) {
			var d due
			var raw []byte
			if err := row.Scan(&d.id, &raw, &d.at); err != nil {
				return d, err
			}
			return d, json.Unmarshal(raw, &d.trigger)
		})
		if err != nil {
			return fmt.Errorf("automations: find due schedules: %w", err)
		}
		now := time.Now()
		var runs []pending
		for _, d := range dues {
			var next *time.Time
			if st, ok := s.triggers[d.trigger.Type].(ScheduleTrigger); ok {
				if at, err := st.Next(d.trigger, d.at); err == nil {
					if !at.After(now) {
						at, err = st.Next(d.trigger, now)
					}
					if err == nil {
						at = at.UTC()
						next = &at
					}
				}
				data := firing(d.trigger.Type)
				data["scheduledAt"] = d.at.UTC().Format(time.RFC3339)
				runs = append(runs, pending{automationID: d.id, trigger: data})
			}
			if _, err := tx.Exec(ctx, `UPDATE deskdb.automations SET next_run_at = $2 WHERE id = $1`, d.id, next); err != nil {
				return fmt.Errorf("automations: move schedule: %w", err)
			}
		}
		return s.enqueue(ctx, tx, nil, runs)
	})
}

// ------------------------------------------------------------- running

type runArgs struct {
	RunID uuid.UUID `json:"runId"`
}

// Run is one run as its actions see it.
type Run struct {
	s            *Service
	ID           uuid.UUID
	AutomationID uuid.UUID
	BaseID       uuid.UUID
	WorkspaceID  uuid.UUID
	// Name is the automation's name.
	Name string
	// Owner is who the run acts as: the automation's owner, or whoever
	// started a test run.
	Owner auth.Actor
	// Test is set for a test run started from the builder.
	Test bool
	// Data is what references read: {"trigger": …, "steps": […]}.
	Data map[string]any

	trigger    api.AutomationTrigger
	automation stored
}

// Resolve returns what a value of an action stands for in this run.
func (r *Run) Resolve(v api.AutomationValue) any { return resolve(r.Data, v) }

// runJob carries out one queued run.
func (s *Service) runJob(ctx context.Context, job jobs.Job[runArgs]) error {
	id := job.Args.RunID
	var automationID uuid.UUID
	var rawTrigger []byte
	var chain []uuid.UUID
	err := s.pool.QueryRow(ctx, `
		UPDATE deskdb.automation_runs SET status = 'running', started_at = now()
		WHERE id = $1 AND status = 'queued'
		RETURNING automation_id, trigger, chain`, id).Scan(&automationID, &rawTrigger, &chain)
	if errors.Is(err, pgx.ErrNoRows) {
		// Either the run is finished, its automation was deleted, or an
		// earlier attempt died while running it. Actions are not repeated:
		// the run is recorded as interrupted instead.
		_, err := s.pool.Exec(ctx, `
			UPDATE deskdb.automation_runs SET status = 'failed', finished_at = now(),
				error = 'The run was interrupted before it finished.',
				duration_ms = (extract(epoch FROM now() - started_at) * 1000)::bigint
			WHERE id = $1 AND status = 'running'`, id)
		return err
	}
	if err != nil {
		return fmt.Errorf("automations: start run: %w", err)
	}
	trigger := map[string]any{}
	if err := json.Unmarshal(rawTrigger, &trigger); err != nil {
		return s.finish(ctx, id, StatusFailed, trigger, nil, "The trigger data could not be read.")
	}

	a, err := load(ctx, s.pool, automationID, false)
	if kernel.AsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, s.opts.RunTimeout)
	defer cancel()
	status, steps, reason := s.execute(runCtx, a, id, trigger, append(slices.Clone(chain), a.ID), nil)
	if runCtx.Err() != nil && ctx.Err() == nil && status == StatusFailed {
		reason = fmt.Sprintf("The run took longer than %s and was stopped. %s", s.opts.RunTimeout, reason)
	}
	if ctx.Err() != nil {
		// The worker is shutting down; the next attempt records the run as
		// interrupted.
		return ctx.Err()
	}
	return s.finish(ctx, id, status, trigger, steps, reason)
}

// execute runs an automation's actions for one run and returns how it ended.
// A test run passes who started it as tester: it then acts as them, and runs
// whether or not the automation is turned on.
func (s *Service) execute(ctx context.Context, a stored, runID uuid.UUID, trigger map[string]any, chain []uuid.UUID, tester *auth.Actor) (string, []api.AutomationRunStep, string) {
	var owner auth.Actor
	if tester != nil {
		owner = *tester
	} else {
		if !a.Enabled {
			return StatusSkipped, nil, "The automation was turned off before the run started."
		}
		if a.OwnerID == nil {
			return StatusFailed, nil, "The automation has no owner. Set it up again to run it."
		}
		owner = auth.Actor{UserID: *a.OwnerID}
	}
	if err := s.authz.CheckIn(ctx, owner.UserID, a.WorkspaceID, a.BaseID, authz.ActionAutomationManage); err != nil {
		return StatusFailed, nil, "The automation's owner may no longer run automations in this workspace."
	}
	// The base may have changed since the automation was saved.
	if err := s.validate(ctx, owner, &a, true); err != nil {
		return StatusFailed, nil, "The automation no longer fits the base: " + err.Error()
	}

	t := s.triggers[a.Trigger.Type]
	if table, live := t.Record(a.Trigger); table != nil && live {
		recordID, _ := lookup(trigger, "record.id").(string)
		id, err := uuid.Parse(recordID)
		if err != nil {
			return StatusFailed, nil, "The trigger data names no record."
		}
		record, matches, err := s.records.GetMatching(ctx, owner, *table, id, a.Conditions)
		if kernel.AsNotFound(err) {
			return StatusSkipped, nil, "The record no longer exists."
		}
		if err != nil {
			return StatusFailed, nil, "The record could not be read: " + err.Error()
		}
		plainRecord, err := plain(record)
		if err != nil {
			return StatusFailed, nil, err.Error()
		}
		trigger["record"] = plainRecord
		if !matches {
			return StatusSkipped, nil, "The record does not match the conditions."
		}
	}

	run := &Run{
		s: s, ID: runID, AutomationID: a.ID, BaseID: a.BaseID, WorkspaceID: a.WorkspaceID, Owner: owner,
		Name: a.Name, Test: tester != nil, trigger: a.Trigger, automation: a,
		Data: map[string]any{"trigger": trigger, "steps": []any{}},
	}
	writeCtx := withChain(history.WithSource(ctx, history.SourceAutomation), chain)
	steps := make([]api.AutomationRunStep, 0, len(a.Actions))
	for i, def := range a.Actions {
		if i >= MaxActions {
			break
		}
		started := time.Now()
		step := api.AutomationRunStep{Index: i, Type: def.Type, Status: StatusSucceeded}
		input, output, err := s.actions[def.Type].Run(writeCtx, run, def)
		step.DurationMs = time.Since(started).Milliseconds()
		if input != nil {
			step.Input = input
		}
		var plainOutput map[string]any
		if output != nil {
			var perr error
			if plainOutput, perr = plain(output); perr == nil {
				step.Output = plainOutput
			} else if err == nil {
				err = perr
			}
		}
		if err != nil {
			step.Status, step.Error = StatusFailed, stepError(err)
			steps = append(steps, step)
			return StatusFailed, steps, fmt.Sprintf("Step %d (%s) failed: %s", i+1, def.Type, step.Error)
		}
		steps = append(steps, step)
		run.Data["steps"] = append(run.Data["steps"].([]any), plainOutput)
	}
	return StatusSucceeded, steps, ""
}

// stepError says what went wrong in words a person can act on.
func stepError(err error) string {
	var invalid *kernel.InvalidError
	var forbidden *kernel.ForbiddenError
	var notFound *kernel.NotFoundError
	var conflict *kernel.ConflictError
	switch {
	case errors.As(err, &invalid):
		return invalid.Reason
	case errors.As(err, &forbidden):
		return "The automation's owner may not do this: " + forbidden.Reason
	case errors.As(err, &notFound):
		return "The " + notFound.What + " does not exist."
	case errors.As(err, &conflict):
		return conflict.Reason
	case errors.Is(err, context.DeadlineExceeded):
		return "The step did not finish in time."
	}
	return "An unexpected error occurred."
}

// finish records how a run ended. A run that is not a test also counts
// towards the automation's failures in a row: the run that reaches
// Options.AlertAfter tells the owner, once until a run succeeds again.
func (s *Service) finish(ctx context.Context, id uuid.UUID, status string, trigger map[string]any, steps []api.AutomationRunStep, reason string) error {
	if steps == nil {
		steps = []api.AutomationRunStep{}
	}
	rawTrigger, err := json.Marshal(trigger)
	if err != nil {
		return err
	}
	rawSteps, err := json.Marshal(steps)
	if err != nil {
		return err
	}
	var errText *string
	if reason != "" {
		errText = &reason
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var automationID uuid.UUID
		var test bool
		err := tx.QueryRow(ctx, `
			UPDATE deskdb.automation_runs SET status = $2, trigger = $3, steps = $4, error = $5,
				finished_at = now(), duration_ms = (extract(epoch FROM now() - started_at) * 1000)::bigint
			WHERE id = $1
			RETURNING automation_id, test`, id, status, rawTrigger, rawSteps, errText).Scan(&automationID, &test)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("automations: finish run: %w", err)
		}
		if test {
			return nil
		}
		return s.countFailure(ctx, tx, automationID, status, reason)
	})
}

// countFailure keeps an automation's failures in a row and tells its owner
// when they reach the alert threshold.
func (s *Service) countFailure(ctx context.Context, tx pgx.Tx, automationID uuid.UUID, status, reason string) error {
	switch status {
	case StatusSucceeded:
		_, err := tx.Exec(ctx, `
			UPDATE deskdb.automations SET consecutive_failures = 0, failure_alerted = false
			WHERE id = $1 AND (consecutive_failures <> 0 OR failure_alerted)`, automationID)
		return err
	case StatusFailed:
	default:
		return nil
	}
	var failures int
	var alerted bool
	var owner *uuid.UUID
	var name string
	var workspaceID, baseID uuid.UUID
	err := tx.QueryRow(ctx, `
		UPDATE deskdb.automations SET consecutive_failures = consecutive_failures + 1
		WHERE id = $1
		RETURNING consecutive_failures, failure_alerted, owner_id, name, workspace_id, base_id`, automationID).
		Scan(&failures, &alerted, &owner, &name, &workspaceID, &baseID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("automations: count failure: %w", err)
	}
	if failures < s.opts.AlertAfter || alerted || owner == nil || s.notifier == nil {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE deskdb.automations SET failure_alerted = true WHERE id = $1`, automationID); err != nil {
		return fmt.Errorf("automations: mark alerted: %w", err)
	}
	_, err = s.notifier.Notify(ctx, tx, notifications.Notification{
		Recipient: *owner,
		Kind:      notifications.KindAutomationFailed,
		Target:    notifications.Target{WorkspaceID: workspaceID, BaseID: baseID, AutomationID: automationID},
		Title:     name,
		Excerpt:   fmt.Sprintf("%d runs in a row failed. The last one: %s", failures, reason),
	})
	return err
}

// PruneRuns removes runs older than the retention period and returns how
// many it removed.
func (s *Service) PruneRuns(ctx context.Context) (int64, error) {
	cutoff := time.Now().Add(-s.opts.KeepRuns)
	var total int64
	for {
		tag, err := s.pool.Exec(ctx, `
			DELETE FROM deskdb.automation_runs WHERE id IN (
				SELECT id FROM deskdb.automation_runs
				WHERE created_at < $1 AND (status NOT IN ('queued', 'running') OR test)
				LIMIT 10000)`, cutoff)
		if err != nil {
			return total, fmt.Errorf("automations: prune runs: %w", err)
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() < 10000 {
			return total, nil
		}
	}
}

// ------------------------------------------------------------- history

// Runs returns a page of an automation's runs, newest first.
func (s *Service) Runs(ctx context.Context, actor auth.Actor, automationID uuid.UUID, limit int, cursor string) (api.AutomationRunsPage, error) {
	a, err := s.authorized(ctx, s.pool, actor, automationID, false)
	if err != nil {
		return api.AutomationRunsPage{}, err
	}
	v, err := s.seeingFor(ctx, actor, a.WorkspaceID, a.BaseID)
	if err != nil {
		return api.AutomationRunsPage{}, err
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var after *uuid.UUID
	if cursor != "" {
		id, err := uuid.Parse(cursor)
		if err != nil {
			return api.AutomationRunsPage{}, kernel.Invalid("The cursor is not valid.")
		}
		after = &id
	}
	page := api.AutomationRunsPage{Runs: []api.AutomationRun{}}
	runs, err := s.readRuns(ctx, `WHERE automation_id = $1 AND ($2::uuid IS NULL OR id < $2)
		ORDER BY id DESC LIMIT $3`, automationID, after, limit+1)
	if err != nil {
		return page, err
	}
	page.Runs = append(page.Runs, runs...)
	for i := range page.Runs {
		v.run(&page.Runs[i])
	}
	if len(page.Runs) > limit {
		page.Runs = page.Runs[:limit]
		page.NextCursor = page.Runs[limit-1].ID.String()
	}
	return page, nil
}

// readRuns reads the runs that the rest of a query selects.
func (s *Service) readRuns(ctx context.Context, where string, args ...any) ([]api.AutomationRun, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, automation_id, status, test, trigger, steps, error, cardinality(chain), created_at,
			started_at, finished_at, duration_ms
		FROM deskdb.automation_runs `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("automations: list runs: %w", err)
	}
	defer rows.Close()
	var out []api.AutomationRun
	for rows.Next() {
		var r api.AutomationRun
		var trigger, steps []byte
		var errText *string
		if err := rows.Scan(&r.ID, &r.AutomationID, &r.Status, &r.Test, &trigger, &steps, &errText, &r.Depth,
			&r.CreatedAt, &r.StartedAt, &r.FinishedAt, &r.DurationMs); err != nil {
			return nil, fmt.Errorf("automations: list runs: %w", err)
		}
		if err := json.Unmarshal(trigger, &r.Trigger); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(steps, &r.Steps); err != nil {
			return nil, err
		}
		if r.Steps == nil {
			r.Steps = []api.AutomationRunStep{}
		}
		if errText != nil {
			r.Error = *errText
		}
		r.CreatedAt = r.CreatedAt.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

// Table is a helper for actions added elsewhere: it loads a live table of the
// run's base, as the owner sees it (hidden fields left out).
func (r *Run) Table(ctx context.Context, id uuid.UUID) (tables.Table, error) {
	t, err := r.s.tables.Get(ctx, r.Owner, id, authz.ActionRead)
	if err != nil {
		return tables.Table{}, err
	}
	if t.BaseID != r.BaseID {
		return tables.Table{}, kernel.NotFound("table")
	}
	return t, nil
}
