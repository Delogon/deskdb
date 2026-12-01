package outbox

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Handler receives events. It is called one batch at a time, in order, and
// must return quickly: anything slow belongs on a queue of its own.
type Handler func(ctx context.Context, events []Stored)

type subscription struct {
	id      uint64
	handler Handler
}

// Relay delivers recorded events to its handlers.
//
// PostgreSQL notifies it of each new event. It then reads the oldest events,
// hands them to the handlers, and removes them. Because an event is only
// removed after delivery, a crash costs at most a repeat, never a loss.
// Handlers therefore treat a repeat as harmless.
type Relay struct {
	pool *pgxpool.Pool

	mu       sync.RWMutex
	subs     []subscription
	nextID   uint64
	observer func(events []Stored, deliveredAt time.Time)
}

// NewRelay creates a relay for the pool.
func NewRelay(pool *pgxpool.Pool) *Relay {
	return &Relay{pool: pool}
}

// SetObserver installs a callback invoked after each batch of events is handed
// to subscribers, allowing metrics to record delivery counts and lag.
func (r *Relay) SetObserver(fn func(events []Stored, deliveredAt time.Time)) {
	r.mu.Lock()
	r.observer = fn
	r.mu.Unlock()
}

// Subscribe registers a handler and returns a function that removes it again.
func (r *Relay) Subscribe(h Handler) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	id := r.nextID
	r.subs = append(r.subs, subscription{id: id, handler: h})

	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		for i, s := range r.subs {
			if s.id == id {
				r.subs = append(r.subs[:i], r.subs[i+1:]...)
				return
			}
		}
	}
}

func (r *Relay) handlers() []Handler {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Handler, len(r.subs))
	for i, s := range r.subs {
		out[i] = s.handler
	}
	return out
}

// Run delivers events until ctx ends. It returns nil on cancellation and an
// error if listening becomes impossible.
func (r *Relay) Run(ctx context.Context) error {
	conn, err := r.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, "LISTEN "+channel); err != nil {
		return err
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_, _ = conn.Exec(shutdownCtx, "UNLISTEN "+channel)
	}()

	// Whatever an earlier run left behind is delivered first.
	r.Flush(ctx)

	for {
		if _, err := conn.Conn().WaitForNotification(ctx); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		r.Flush(ctx)
	}
}

// Flush delivers everything recorded so far.
func (r *Relay) Flush(ctx context.Context) {
	for {
		events, err := r.take(ctx)
		if err != nil {
			if ctx.Err() == nil {
				slog.Default().Warn("outbox: could not read events", "err", err)
			}
			return
		}
		if len(events) == 0 {
			return
		}

		for _, h := range r.handlers() {
			h(ctx, events)
		}

		r.mu.RLock()
		obs := r.observer
		r.mu.RUnlock()
		if obs != nil {
			obs(events, time.Now())
		}

		ids := make([]int64, len(events))
		for i, ev := range events {
			ids[i] = ev.ID
		}
		if _, err := r.pool.Exec(ctx, `DELETE FROM datenbank.outbox WHERE id = ANY($1)`, ids); err != nil {
			if ctx.Err() == nil {
				slog.Default().Warn("outbox: could not remove delivered events", "err", err)
			}
			return
		}
		if len(events) < batchSize {
			return
		}
	}
}

// take returns the oldest events without removing them.
func (r *Relay) take(ctx context.Context) ([]Stored, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, workspace_id, topic, key, event, payload, created_at
		FROM datenbank.outbox
		ORDER BY id
		LIMIT $1`, batchSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []Stored
	for rows.Next() {
		var ev Stored
		if err := rows.Scan(&ev.ID, &ev.WorkspaceID, &ev.Topic, &ev.Key, &ev.Name, &ev.Payload, &ev.CreatedAt); err != nil {
			return nil, err
		}
		events = append(events, ev)
	}
	return events, rows.Err()
}
