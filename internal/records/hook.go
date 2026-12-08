package records

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/history"
)

// The actions a Write can name. They are the actions of the record history.
const (
	WriteCreate  = historyCreate
	WriteUpdate  = historyUpdate
	WriteDelete  = historyDelete
	WriteRestore = historyRestore
	WriteLink    = historyLink
	WriteUnlink  = historyUnlink
)

// Writes describes record writes to one table, as their history entries
// record them: every create, update, delete, restore, link and unlink, from
// every source.
type Writes struct {
	WorkspaceID uuid.UUID
	TableID     uuid.UUID
	Source      history.Source
	// ActorID is who made the writes; zero for an anonymous form submission.
	ActorID uuid.UUID
	// FormID is the form view a submission came through, if any.
	FormID  *uuid.UUID
	Records []Write
}

// Write is one write to one record.
type Write struct {
	RecordID uuid.UUID
	Action   string
	// Changes are the values the write changed: on a create every value the
	// record was created with, on a delete every value it had.
	Changes []Change
}

// Change is one field's value before and after a write, in canonical JSON;
// an empty value is nil.
type Change struct {
	FieldID  uuid.UUID
	Old, New json.RawMessage
}

// WriteHook is told about record writes inside the transaction that makes
// them, after their history is stored. An error rolls the write back.
type WriteHook func(ctx context.Context, tx pgx.Tx, w Writes) error

// WriteWatch tells whether anything listens for writes to a table. The hook is
// only called, and its Writes only built, when it says yes: most tables have
// no automation, and an import must not pay for building one entry per row
// for nobody.
type WriteWatch func(ctx context.Context, tx pgx.Tx, tableID uuid.UUID) (bool, error)

// SetWriteWatch installs the watch that decides whether the hook is called.
// Without one, the hook is called for every write.
func (s *Service) SetWriteWatch(watch WriteWatch) { s.watch = watch }

// SetWriteHook installs the hook. Automations use it to start runs in the
// same transaction as the change that triggers them. Hook and watch are
// setters because automations are built on records.
func (s *Service) SetWriteHook(hook WriteHook) { s.hook = hook }

type formKey struct{}

// withForm marks the writes made with ctx as a submission of the form.
func withForm(ctx context.Context, formID uuid.UUID) context.Context {
	return context.WithValue(ctx, formKey{}, formID)
}

func formFrom(ctx context.Context) *uuid.UUID {
	if id, ok := ctx.Value(formKey{}).(uuid.UUID); ok {
		return &id
	}
	return nil
}

// notify hands entries to the write hook, if one is installed.
func (s *Service) notify(ctx context.Context, tx pgx.Tx, actorID uuid.UUID, source history.Source, workspaceID, tableID uuid.UUID, entries []historyEntry) error {
	if s.hook == nil || len(entries) == 0 || writeHookOff(ctx) {
		return nil
	}
	if s.watch != nil {
		watched, err := s.watch(ctx, tx, tableID)
		if err != nil {
			return err
		}
		if !watched {
			return nil
		}
	}
	w := Writes{
		WorkspaceID: workspaceID, TableID: tableID, Source: source, ActorID: actorID,
		FormID: formFrom(ctx), Records: make([]Write, len(entries)),
	}
	for i, e := range entries {
		changes := make([]Change, len(e.changes))
		for j, c := range e.changes {
			changes[j] = Change{FieldID: c.Field, Old: c.Old, New: c.New}
		}
		w.Records[i] = Write{RecordID: e.record, Action: e.action, Changes: changes}
	}
	return s.hook(ctx, tx, w)
}
