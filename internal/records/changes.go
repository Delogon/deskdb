package records

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Change sets (M6-A02): every request that writes records is one change. Its
// history entries carry the change id, and deskdb.changes holds one summary
// row, which the list of changes, the change view and undo read.

// dryEntry is one history entry a dry run computed before it rolled back.
type dryEntry struct {
	table uuid.UUID
	historyEntry
}

// changeKindOf names the kind of a change from the action of its first entry.
func changeKindOf(entries []historyEntry) string {
	switch entries[0].action {
	case historyCreate:
		return history.KindCreate
	case historyDelete:
		return history.KindDelete
	case historyRestore:
		return history.KindRestore
	}
	return history.KindUpdate
}

// noteChange writes the summary row of the change the entries belong to, or
// adds the entries to it, and returns its id. A request that writes in
// several transactions (an import in batches) adds to one row.
func (s *Service) noteChange(ctx context.Context, tx pgx.Tx, actor auth.Actor, source history.Source, workspaceID, tableID uuid.UUID, entries []historyEntry) (uuid.UUID, error) {
	c := history.CurrentChange(ctx)
	if c == nil {
		// Callers make the change first, so that the HTTP answer can name it.
		// A write that reaches here without one still gets an id of its own.
		_, c = history.NewChange(ctx, "", uuid.Nil)
	}
	kind, table := c.Fill(changeKindOf(entries), tableID)
	var actorID, tokenID, undoOf any
	if actor.UserID != uuid.Nil {
		actorID = actor.UserID
	}
	if actor.TokenID != uuid.Nil {
		tokenID = actor.TokenID
	}
	if c.UndoOf != uuid.Nil {
		undoOf = c.UndoOf
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO deskdb.changes
			(id, workspace_id, base_id, table_id, actor_id, token_id, source, kind, record_count, undo_of, state)
		SELECT $1, $2, t.base_id, $4, $5, $6, $7, $8, $9, $10, $11 FROM deskdb.tables t WHERE t.id = $3
		ON CONFLICT (id) DO UPDATE SET record_count = changes.record_count + EXCLUDED.record_count`,
		c.ID, workspaceID, tableID, table, actorID, tokenID, string(source), kind, len(entries), undoOf, c.StartState())
	if err != nil {
		return uuid.Nil, fmt.Errorf("records: note change: %w", err)
	}
	return c.ID, nil
}

// inTx runs fn in a transaction. A dry run rolls the transaction back at the
// end, whatever fn did: the answer is built from what fn collected.
func (s *Service) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	if !history.IsDryRun(ctx) {
		return pgx.BeginFunc(ctx, s.pool, fn)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	return fn(tx)
}

// SafetyHook takes a safety snapshot of a base before a write made with a
// token (M6-A02, internal/snapshots/safety.go). records is how many records the
// write will touch. It returns when the snapshot's read point is fixed, so the
// write that follows cannot be in the archive, or with an error.
type SafetyHook func(ctx context.Context, actor auth.Actor, baseID uuid.UUID, records int) error

// SetSafety installs the hook. Without one, writes are not guarded. It is a
// setter because snapshots are built on the attachments, which are built on
// records.
func (s *Service) SetSafety(h SafetyHook) { s.safety = h }

// Safeguard is safeguard for a write that other modules make (the import of
// internal/transfer): it takes a safety snapshot first when a token's write
// needs one, and refuses or warns as a write of this package does.
func (s *Service) Safeguard(ctx context.Context, actor auth.Actor, tableID uuid.UUID, action authz.Action, n int) error {
	return s.safeguard(ctx, actor, tableID, action, n)
}

// safeguard runs the safety hook for a write made with a token. A dry run
// never takes a snapshot. When the snapshot cannot be taken, a request that
// came through MCP is refused and a REST request goes on with a warning.
func (s *Service) safeguard(ctx context.Context, actor auth.Actor, tableID uuid.UUID, action authz.Action, n int) error {
	if s.safety == nil || !actor.ViaToken() || history.IsDryRun(ctx) || snapshotTaken(ctx) { // snapshotTaken: M7-D08, a bulk job took its snapshot once
		return nil
	}
	// Whoever may not write here gets their refusal, not a snapshot.
	var baseID uuid.UUID
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, action)
		baseID = t.BaseID
		return err
	}); err != nil {
		// The write itself reports the same error.
		return nil
	}
	err := s.safety(ctx, actor, baseID, n)
	if err == nil {
		return nil
	}
	cause, fix := err.Error(), ""
	var se *history.SafetyError
	if errors.As(err, &se) {
		cause, fix = se.Cause, se.Fix
	}
	if auth.ChannelFrom(ctx) == auth.ChannelMCP {
		msg := "Nothing was changed: a safety snapshot of the base could not be taken first (" + cause + ")."
		if fix != "" {
			msg += " " + fix
		}
		return kernel.Conflict(msg)
	}
	if c := history.CurrentChange(ctx); c != nil {
		c.Warn("safety snapshot not taken: " + cause)
	}
	return nil
}
