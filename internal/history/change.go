package history

import (
	"context"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/kernel"
)

// Kinds of change, as deskdb.changes names them.
const (
	KindCreate  = "create"
	KindUpdate  = "update"
	KindDelete  = "delete"
	KindRestore = "restore"
	KindImport  = "import"
	KindUndo    = "undo"
)

// Change is the change set a request writes: every history entry the request
// makes carries its id (M6-A02). The HTTP handlers of the writing endpoints
// make one with NewChange and put its id in the DeskDB-Change header; a
// service write that finds none in its context makes its own, so no write is
// ever without one.
//
// Warnings are things a REST client should hear about without the request
// failing, such as a safety snapshot that could not be taken.
type Change struct {
	ID uuid.UUID
	// Kind is what the change is: create, update, delete, restore, import or
	// undo. The first write may name it; an empty kind is taken from the
	// action of the first entry written.
	Kind string
	// TableID is the table the request named. Empty until a write names it.
	TableID uuid.UUID
	// UndoOf is the change an undo reverses.
	UndoOf uuid.UUID
	// State is the state the summary row is first written in; empty is done.
	State string

	mu       sync.Mutex
	written  bool
	warnings []string
}

type changeKey struct{}

// NewChange starts a change of the given kind, to be written by the requests
// made with the returned context. tableID may be empty.
func NewChange(ctx context.Context, kind string, tableID uuid.UUID) (context.Context, *Change) {
	c := &Change{ID: kernel.NewID(), Kind: kind, TableID: tableID}
	return context.WithValue(ctx, changeKey{}, c), c
}

// WithChange puts the change with the given id in the context. The kind is
// taken from the first write.
func WithChange(ctx context.Context, id uuid.UUID) context.Context {
	return context.WithValue(ctx, changeKey{}, &Change{ID: id})
}

// ChangeFrom returns the id of the change ctx belongs to.
func ChangeFrom(ctx context.Context) (uuid.UUID, bool) {
	if c := CurrentChange(ctx); c != nil {
		return c.ID, true
	}
	return uuid.Nil, false
}

// CurrentChange returns the change ctx belongs to, or nil.
func CurrentChange(ctx context.Context) *Change {
	c, _ := ctx.Value(changeKey{}).(*Change)
	return c
}

// EnsureChange returns ctx with a change in it: the one it has, or a new one
// of the given kind.
func EnsureChange(ctx context.Context, kind string, tableID uuid.UUID) (context.Context, *Change) {
	if c := CurrentChange(ctx); c != nil {
		c.mu.Lock()
		if c.Kind == "" {
			c.Kind = kind
		}
		if c.TableID == uuid.Nil {
			c.TableID = tableID
		}
		c.mu.Unlock()
		return ctx, c
	}
	return NewChange(ctx, kind, tableID)
}

// MarkWritten notes that history entries were written under this change.
func (c *Change) MarkWritten() {
	c.mu.Lock()
	c.written = true
	c.mu.Unlock()
}

// Written reports whether the change wrote any history entry. A request that
// restores a table writes none, and has no change to name.
func (c *Change) Written() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.written
}

// Warn adds a warning for the client.
func (c *Change) Warn(msg string) {
	c.mu.Lock()
	c.warnings = append(c.warnings, msg)
	c.mu.Unlock()
}

// Warning returns the warnings as one header value, or "".
func (c *Change) Warning() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.warnings, "; ")
}

// Header returns the value of the DeskDB-Change header, or "" for a change
// that wrote nothing.
func (c *Change) Header() string {
	if c == nil || !c.Written() {
		return ""
	}
	return c.ID.String()
}

// Header names of the write answers.
const (
	HeaderChange  = "DeskDB-Change"
	HeaderWarning = "DeskDB-Warning"
)

// DryRun collects what a dry run would have written. The write runs in its
// transaction and is rolled back; the history entries it computed are what the
// answer is built from.
type DryRun struct {
	mu    sync.Mutex
	items []any
}

type dryRunKey struct{}

// WithDryRun marks the writes made with ctx as a dry run: the records package
// rolls the transaction back at the end and every side effect that does not
// live in the transaction (a file, an in-process callback, a snapshot) is
// skipped.
func WithDryRun(ctx context.Context) (context.Context, *DryRun) {
	d := &DryRun{}
	return context.WithValue(ctx, dryRunKey{}, d), d
}

// DryRunFrom returns the collector of a dry run, or nil.
func DryRunFrom(ctx context.Context) *DryRun {
	d, _ := ctx.Value(dryRunKey{}).(*DryRun)
	return d
}

// IsDryRun reports whether ctx is a dry run.
func IsDryRun(ctx context.Context) bool { return DryRunFrom(ctx) != nil }

// Add records one entry the write computed.
func (d *DryRun) Add(item any) {
	d.mu.Lock()
	d.items = append(d.items, item)
	d.mu.Unlock()
}

// Items returns what was collected, in the order it was written.
func (d *DryRun) Items() []any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]any(nil), d.items...)
}

// Fill names the kind and the table of the change from its first write, when
// the request did not name them, and returns both.
func (c *Change) Fill(kind string, table uuid.UUID) (string, uuid.UUID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Kind == "" {
		c.Kind = kind
	}
	if c.TableID == uuid.Nil {
		c.TableID = table
	}
	c.written = true
	return c.Kind, c.TableID
}

// StartState is the state a change is written in: done, or running for an undo
// that runs as a job.
func (c *Change) StartState() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.State == "" {
		return "done"
	}
	return c.State
}

// SafetyError is why a safety snapshot could not be taken, and what to do
// about it. The write that wanted it is refused through MCP and goes on with a
// warning over REST.
type SafetyError struct {
	Cause string
	Fix   string
}

func (e *SafetyError) Error() string { return e.Cause }

// ResumeChange puts a change with a known id, kind and origin in the context:
// an undo that runs as a job writes under the id it answered the request with.
func ResumeChange(ctx context.Context, id uuid.UUID, kind string, tableID, undoOf uuid.UUID) (context.Context, *Change) {
	c := &Change{ID: id, Kind: kind, TableID: tableID, UndoOf: undoOf}
	return context.WithValue(ctx, changeKey{}, c), c
}
