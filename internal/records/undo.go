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
	"github.com/Delogon/deskdb/internal/fieldtypes"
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

// recKey names a record of a table.
type recKey struct{ table, record uuid.UUID }

// fieldNet is what a change did to one field of one record in the end: the
// value before the first write and the value after the last.
type fieldNet struct {
	change   historyChange
	old, new json.RawMessage
}

// recNet is what a change did to one record in the end.
type recNet struct {
	key                     recKey
	firstAction, lastAction string
	lastID                  int64
	fields                  map[uuid.UUID]*fieldNet
	order                   []uuid.UUID
}

func (n *recNet) existedBefore() bool {
	return n.firstAction != historyCreate && n.firstAction != historyRestore
}

func (n *recNet) existsAfter() bool { return n.lastAction != historyDelete }

// changes returns the net field changes of the record as history changes.
func (n *recNet) changes() []historyChange {
	out := make([]historyChange, 0, len(n.order))
	for _, id := range n.order {
		f := n.fields[id]
		c := f.change
		c.Old, c.New = f.old, f.new
		out = append(out, c)
	}
	return out
}

// undoPlan is what an undo does, record by record.
type undoPlan struct {
	tables     map[uuid.UUID]tables.Table
	tableOrder []uuid.UUID
	trash      map[uuid.UUID][]*recNet
	restore    map[uuid.UUID][]*recNet
	write      map[uuid.UUID][]*recNet
	conflicts  []api.UndoConflict
	// conflicted lists the nets that have a conflict, for their labels.
	conflicted map[recKey]*recNet
}

// readNets reads the history entries of a change and folds them into what the
// change did to each record.
func (s *Service) readNets(ctx context.Context, tx pgx.Tx, changeID uuid.UUID) ([]*recNet, int, error) {
	// M7-D13: a batch of readings kept only its ids.
	if nets, ok, err := s.ingestNets(ctx, tx, changeID); err != nil || ok {
		return nets, len(nets), err
	}
	var out []*recNet
	entries := 0
	byKey := map[recKey]*recNet{}
	var after int64
	for {
		rows, err := tx.Query(ctx, `
			SELECT id, table_id, record_id, action, changes FROM deskdb.record_history
			WHERE change_id = $1 AND id > $2 ORDER BY id LIMIT $3`, changeID, after, undoPage)
		if err != nil {
			return nil, 0, fmt.Errorf("records: undo: read history: %w", err)
		}
		n := 0
		for rows.Next() {
			var id int64
			var key recKey
			var action string
			var raw []byte
			if err := rows.Scan(&id, &key.table, &key.record, &action, &raw); err != nil {
				rows.Close()
				return nil, 0, fmt.Errorf("records: undo: read history: %w", err)
			}
			var changes []historyChange
			if err := json.Unmarshal(raw, &changes); err != nil {
				rows.Close()
				return nil, 0, fmt.Errorf("records: undo: history entry %d: %w", id, err)
			}
			n++
			entries++
			after = id
			net, ok := byKey[key]
			if !ok {
				net = &recNet{key: key, firstAction: action, fields: map[uuid.UUID]*fieldNet{}}
				byKey[key] = net
				out = append(out, net)
			}
			net.lastAction, net.lastID = action, id
			for _, c := range changes {
				f, ok := net.fields[c.Field]
				if !ok {
					f = &fieldNet{old: c.Old}
					net.fields[c.Field] = f
					net.order = append(net.order, c.Field)
				}
				f.change, f.new = c, c.New
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, 0, fmt.Errorf("records: undo: read history: %w", err)
		}
		if n < undoPage {
			return out, entries, nil
		}
	}
}

// chainOf returns the change and the changes that undid it, redid it and so on:
// their history entries are not conflicts for an undo of the change.
func chainOf(ctx context.Context, tx pgx.Tx, changeID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `
		WITH RECURSIVE chain(id) AS (
			SELECT $1::uuid
			UNION
			SELECT c.id FROM deskdb.changes c JOIN chain ON c.undo_of = chain.id)
		SELECT id FROM chain`, changeID)
	if err != nil {
		return nil, fmt.Errorf("records: undo: chain: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// planUndo decides, for every record the change touched, what undoing it does
// or why it cannot be done.
func (s *Service) planUndo(ctx context.Context, tx pgx.Tx, actor auth.Actor, caller baseCaller, changeID uuid.UUID, partial bool, recordCount int) (*undoPlan, error) {
	nets, entries, err := s.readNets(ctx, tx, changeID)
	if err != nil {
		return nil, err
	}
	// Entries that are gone were pruned with the retention, or went with a
	// record purged from the trash. What is left can be undone only on request.
	if entries < recordCount && !partial {
		return nil, kernel.Conflict(fmt.Sprintf(
			"The history of %d of the %d records of this change is gone (older than the retention, or purged from the trash). Undo the rest with partial.",
			recordCount-entries, recordCount))
	}
	chain, err := chainOf(ctx, tx, changeID)
	if err != nil {
		return nil, err
	}
	plan := &undoPlan{
		tables: map[uuid.UUID]tables.Table{}, conflicted: map[recKey]*recNet{},
		trash: map[uuid.UUID][]*recNet{}, restore: map[uuid.UUID][]*recNet{}, write: map[uuid.UUID][]*recNet{},
	}
	byTable := map[uuid.UUID][]*recNet{}
	for _, n := range nets {
		if _, ok := byTable[n.key.table]; !ok {
			plan.tableOrder = append(plan.tableOrder, n.key.table)
		}
		byTable[n.key.table] = append(byTable[n.key.table], n)
	}
	deleteErr := caller.m.Allow(ctx, authz.ActionRecordDelete)
	if deleteErr != nil && actor.ViaToken() && caller.m.Can(authz.ActionRecordDelete) {
		// A token undoes only its own changes (undoVerdict). Taking back the
		// records its own change created, which nobody changed since, needs
		// no capability to delete: every change of an agent can be undone.
		deleteErr = nil
	}
	for _, tableID := range plan.tableOrder {
		group := byTable[tableID]
		conflict := func(n *recNet, reason, field string) {
			plan.conflicts = append(plan.conflicts, api.UndoConflict{
				RecordID: n.key.record, TableID: tableID, Reason: reason, FieldName: field,
			})
			plan.conflicted[n.key] = n
		}
		t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRecordWrite)
		if err != nil {
			if kernel.AsNotFound(err) || kernel.AsForbidden(err) {
				for _, n := range group {
					conflict(n, "The table of this record is gone or not available to you.", "")
				}
				continue
			}
			return nil, err
		}
		plan.tables[tableID] = t
		for start := 0; start < len(group); start += undoChunk {
			chunk := group[start:min(start+undoChunk, len(group))]
			if err := s.planChunk(ctx, tx, plan, t, chunk, chain, deleteErr, conflict); err != nil {
				return nil, err
			}
		}
	}
	return plan, nil
}

// planChunk plans the records of one table that a change touched.
func (s *Service) planChunk(ctx context.Context, tx pgx.Tx, plan *undoPlan, t tables.Table, chunk []*recNet, chain []uuid.UUID, deleteErr error, conflict func(*recNet, string, string)) error {
	ids := make([]uuid.UUID, len(chunk))
	var lowest int64
	for i, n := range chunk {
		ids[i] = n.key.record
		if i == 0 || n.lastID < lowest {
			lowest = n.lastID
		}
	}
	// What was written to these records after the change, by someone else.
	later := map[uuid.UUID][]historyEntry{}
	rows, err := tx.Query(ctx, `
		SELECT id, record_id, action, changes FROM deskdb.record_history
		WHERE table_id = $1 AND record_id = ANY($2) AND id > $3 AND action <> 'comment'
		  AND (change_id IS NULL OR change_id <> ALL($4))
		ORDER BY id`, t.ID, ids, lowest, chain)
	if err != nil {
		return fmt.Errorf("records: undo: later history: %w", err)
	}
	lastOf := map[uuid.UUID]int64{}
	for _, n := range chunk {
		lastOf[n.key.record] = n.lastID
	}
	for rows.Next() {
		var id int64
		var record uuid.UUID
		var action string
		var raw []byte
		if err := rows.Scan(&id, &record, &action, &raw); err != nil {
			rows.Close()
			return fmt.Errorf("records: undo: later history: %w", err)
		}
		if id <= lastOf[record] {
			continue
		}
		e := historyEntry{record: record, action: action}
		if err := json.Unmarshal(raw, &e.changes); err != nil {
			rows.Close()
			return fmt.Errorf("records: undo: later history entry %d: %w", id, err)
		}
		later[record] = append(later[record], e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("records: undo: later history: %w", err)
	}

	// The records that exist now, and for those a change writes back, the
	// values they have.
	missing, err := s.missingRecords(ctx, tx, t, ids)
	if err != nil {
		return err
	}
	gone := map[uuid.UUID]bool{}
	for _, id := range missing {
		gone[id] = true
	}
	var writers []*recNet
	for _, n := range chunk {
		switch {
		case !n.existedBefore() && !n.existsAfter():
			// Created and deleted again in the same change: nothing to undo.
		case !n.existedBefore():
			switch {
			case deleteErr != nil:
				conflict(n, "Your role does not allow deleting records, which undoing a create does.", "")
			case gone[n.key.record]:
				conflict(n, "The record no longer exists.", "")
			case len(later[n.key.record]) > 0:
				conflict(n, "The record was changed again after this change.", laterField(t, later[n.key.record]))
			default:
				plan.trash[t.ID] = append(plan.trash[t.ID], n)
			}
		case !n.existsAfter():
			switch {
			case !gone[n.key.record]:
				conflict(n, "The record exists again.", "")
			case len(later[n.key.record]) > 0:
				conflict(n, "The record was changed again after this change.", laterField(t, later[n.key.record]))
			default:
				plan.restore[t.ID] = append(plan.restore[t.ID], n)
			}
		default:
			if len(n.fields) == 0 {
				continue
			}
			if gone[n.key.record] {
				conflict(n, "The record no longer exists.", "")
				continue
			}
			if name := touchedLater(t, n, later[n.key.record]); name != "" {
				conflict(n, "The field was changed again after this change.", name)
				continue
			}
			writers = append(writers, n)
		}
	}
	if len(writers) > 0 {
		if err := s.planWrites(ctx, tx, plan, t, writers, conflict); err != nil {
			return err
		}
	}
	// A record to restore must still have its trash entry.
	if restoring := plan.restore[t.ID]; len(restoring) > 0 {
		have, err := trashedRecords(ctx, tx, t.ID, recordIDs(restoring))
		if err != nil {
			return err
		}
		kept := restoring[:0]
		for _, n := range restoring {
			if have[n.key.record] {
				kept = append(kept, n)
				continue
			}
			conflict(n, "The record is no longer in the trash.", "")
		}
		plan.restore[t.ID] = kept
	}
	return nil
}

func recordIDs(nets []*recNet) []uuid.UUID {
	out := make([]uuid.UUID, len(nets))
	for i, n := range nets {
		out[i] = n.key.record
	}
	return out
}

// trashedRecords tells which of the records are in the trash, as records of
// the table.
func trashedRecords(ctx context.Context, tx pgx.Tx, tableID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
	rows, err := tx.Query(ctx, `
		SELECT object_id FROM deskdb.trash WHERE kind = 'record' AND parent_id = $1 AND object_id = ANY($2)`, tableID, ids)
	if err != nil {
		return nil, fmt.Errorf("records: undo: read the trash: %w", err)
	}
	present, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("records: undo: read the trash: %w", err)
	}
	out := make(map[uuid.UUID]bool, len(present))
	for _, id := range present {
		out[id] = true
	}
	return out, nil
}

// hiddenFieldName is what a conflict says instead of the name of a field the
// requester may not see: the name of a hidden field is hidden too.
const hiddenFieldName = "a field you may not see"

// conflictFieldName names a field for the conflict list, as t (the table as
// the requester sees it) allows.
func conflictFieldName(t tables.Table, id uuid.UUID) (string, bool) {
	f, ok := t.Unrestricted().Field(id)
	if !ok {
		return "", false
	}
	if !t.Access.FieldVisible(id) {
		return hiddenFieldName, true
	}
	return f.Name, true
}

// laterField names a field a later entry changed, for the conflict list.
func laterField(t tables.Table, entries []historyEntry) string {
	for _, e := range entries {
		for _, c := range e.changes {
			if name, ok := conflictFieldName(t, c.Field); ok {
				return name
			}
		}
	}
	return ""
}

// touchedLater returns the name of a field of the net that a later entry
// changed, or "".
func touchedLater(t tables.Table, n *recNet, entries []historyEntry) string {
	for _, e := range entries {
		for _, c := range e.changes {
			if _, ok := n.fields[c.Field]; !ok {
				continue
			}
			if name, ok := conflictFieldName(t, c.Field); ok {
				return name
			}
			return c.Field.String()
		}
	}
	return ""
}

// planWrites checks the records whose fields an undo writes back: the field
// still has the value the change wrote, the caller may write it, the value is
// still valid.
func (s *Service) planWrites(ctx context.Context, tx pgx.Tx, plan *undoPlan, t tables.Table, nets []*recNet, conflict func(*recNet, string, string)) error {
	all := t.Unrestricted()
	set := map[uuid.UUID]bool{}
	var fields []tables.Field
	for _, n := range nets {
		for id := range n.fields {
			if f, ok := all.Field(id); ok && !set[id] {
				set[id] = true
				fields = append(fields, f)
			}
		}
	}
	current, err := s.readStored(ctx, tx, all, recordIDs(nets), fields, true)
	if err != nil {
		return err
	}
	for _, n := range nets {
		bad := false
		values := make(map[string]any, len(n.fields))
		for _, id := range n.order {
			fn := n.fields[id]
			f, ok := all.Field(id)
			switch {
			case !ok:
				conflict(n, "The field was deleted since.", id.String())
			case f.Type != fn.change.Type:
				conflict(n, "The type of the field changed since.", f.Name)
			case f.Type == fieldtypes.Attachment:
				conflict(n, "Changes to files cannot be undone.", f.Name)
			case !t.Access.FieldVisible(f.ID):
				// Not named: a hidden field's name is hidden too.
				conflict(n, "You may not see or change this field.", hiddenFieldName)
			case !t.Access.FieldWritable(f.ID):
				conflict(n, "You may not change this field.", f.Name)
			case !sameJSON(emptyAsNil(current[n.key.record][id]), emptyAsNil(fn.new)):
				conflict(n, "The field has another value now.", f.Name)
			default:
				if len(fn.old) == 0 {
					values[id.String()] = nil
				} else {
					values[id.String()] = json.RawMessage(fn.old)
				}
				continue
			}
			bad = true
			break
		}
		if bad {
			continue
		}
		// The old values must be valid today: an option may be gone, a
		// required field must not be emptied.
		if _, _, _, err := s.prepare(t, values); err != nil {
			var reason string
			var invalid *kernel.InvalidError
			var forbidden *kernel.ForbiddenError
			switch {
			case errors.As(err, &invalid):
				reason = invalid.Reason
			case errors.As(err, &forbidden):
				reason = forbidden.Reason
			default:
				return err
			}
			conflict(n, reason, "")
			continue
		}
		plan.write[t.ID] = append(plan.write[t.ID], n)
	}
	return nil
}

// patchOf builds the update that writes the old values back.
func patchOf(n *recNet) api.RecordPatch {
	values := make(map[string]any, len(n.fields))
	for _, id := range n.order {
		fn := n.fields[id]
		if len(fn.old) == 0 {
			values[id.String()] = nil
		} else {
			values[id.String()] = json.RawMessage(fn.old)
		}
	}
	return api.RecordPatch{ID: n.key.record, Values: values}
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
	ids := recordIDs(nets)
	rows, err := tx.Query(ctx, `
		SELECT workspace_id, object_id, parent_id, label, snapshot, deleted_by, deleted_at
		FROM deskdb.trash WHERE kind = 'record' AND parent_id = $1 AND object_id = ANY($2)
		ORDER BY object_id FOR UPDATE`, t.ID, ids)
	if err != nil {
		return fmt.Errorf("records: undo: read the trash: %w", err)
	}
	var snaps []trash.Snapshot
	for rows.Next() {
		snap := trash.Snapshot{}
		snap.Kind = trash.KindRecord
		if err := rows.Scan(&snap.WorkspaceID, &snap.ObjectID, &snap.ParentID, &snap.Label, &snap.Data, &snap.DeletedBy, &snap.DeletedAt); err != nil {
			rows.Close()
			return fmt.Errorf("records: undo: read the trash: %w", err)
		}
		snaps = append(snaps, snap)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("records: undo: read the trash: %w", err)
	}
	if len(snaps) != len(ids) {
		return kernel.Conflict("A record is no longer in the trash.")
	}
	for _, snap := range snaps {
		if err := s.restore(ctx, tx, snap); err != nil {
			return err
		}
		if err := trash.Remove(ctx, tx, snap.Kind, snap.ObjectID); err != nil {
			return err
		}
		actorID := actor.UserID
		if err := audit.Add(ctx, tx, audit.Entry{
			WorkspaceID: &snap.WorkspaceID, ActorID: &actorID, Action: audit.TrashRestore,
			ObjectType: snap.Kind, ObjectID: snap.ObjectID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
		}); err != nil {
			return err
		}
	}
	return nil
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
