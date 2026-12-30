package outbox

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Handler receives events. It is called one batch at a time, in order, and
// must return quickly: anything slow belongs on a queue of its own.
type Handler func(ctx context.Context, events []Stored)

// DurableHandler is a handler that must not lose events. When it returns an
// error the relay keeps the batch, waits, and delivers it again.
type DurableHandler func(ctx context.Context, events []Stored) error

type subscription struct {
	id      uint64
	handler Handler
	durable DurableHandler
}

// Relay delivers recorded events to its handlers.
//
// PostgreSQL notifies it of each new event. It then reads the oldest events,
// hands them to the handlers, and removes them. It also looks by itself every
// few seconds, so an event without a notification is only late. Because an event is only
// removed after delivery, a crash costs at most a repeat, never a loss.
// Handlers therefore treat a repeat as harmless. A durable handler may also
// fail: the batch then stays and is delivered again after a pause.
type Relay struct {
	pool *pgxpool.Pool

	mu       sync.RWMutex
	subs     []subscription
	nextID   uint64
	observer func(events []Stored, deliveredAt time.Time)

	flushMu sync.Mutex
	retry   atomic.Bool
	failed  atomic.Int64
}

// retryDelays are the waits before a failed batch is tried again.
const (
	retryMin = 500 * time.Millisecond
	retryMax = 30 * time.Second
)

// pollEvery is how often the relay looks for events nobody told it about.
const pollEvery = 5 * time.Second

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

// SubscribeDurable registers a handler that can fail. The relay does not
// remove a batch from the outbox until every durable handler accepted it, and
// delivers it again after a pause. Handlers must treat a repeat as harmless.
func (r *Relay) SubscribeDurable(h DurableHandler) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	id := r.nextID
	r.subs = append(r.subs, subscription{id: id, durable: h})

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

func (r *Relay) handlers() []subscription {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]subscription(nil), r.subs...)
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

	pollCtx, stop := context.WithCancel(ctx)
	defer stop()
	go r.poll(pollCtx)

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

// poll flushes on a timer until ctx ends. A batch that waits for its retry is
// left to that.
func (r *Relay) poll(ctx context.Context) {
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if !r.retry.Load() {
				r.Flush(ctx)
			}
		}
	}
}

// Flush delivers everything recorded so far. When a durable handler fails, or
// the events cannot be read or removed, the events stay in the outbox and a
// retry is scheduled with a growing pause.
func (r *Relay) Flush(ctx context.Context) {
	r.flushMu.Lock()
	err := r.flush(ctx)
	r.flushMu.Unlock()
	if err == nil {
		r.failed.Store(0)
		return
	}
	if ctx.Err() != nil || !r.retry.CompareAndSwap(false, true) {
		return
	}
	delay := retryMin << min(r.failed.Add(1)-1, 10)
	if delay > retryMax {
		delay = retryMax
	}
	time.AfterFunc(delay, func() {
		r.retry.Store(false)
		if ctx.Err() == nil {
			r.Flush(ctx)
		}
	})
}

func (r *Relay) flush(ctx context.Context) error {
	for {
		events, err := r.take(ctx)
		if err != nil {
			if ctx.Err() == nil {
				slog.Default().Warn("outbox: could not read events", "err", err)
			}
			return err
		}
		if len(events) == 0 {
			return nil
		}

		var failure error
		for _, sub := range r.handlers() {
			if sub.durable != nil {
				if err := sub.durable(ctx, events); err != nil && failure == nil {
					failure = err
				}
				continue
			}
			sub.handler(ctx, events)
		}
		if failure != nil {
			if ctx.Err() == nil {
				slog.Default().Warn("outbox: a subscriber could not take the events; they stay and are tried again", "err", failure)
			}
			return failure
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
		if _, err := r.pool.Exec(ctx, `DELETE FROM deskdb.outbox WHERE id = ANY($1)`, ids); err != nil {
			if ctx.Err() == nil {
				slog.Default().Warn("outbox: could not remove delivered events", "err", err)
			}
			return err
		}
		if len(events) < batchSize {
			return nil
		}
	}
}

// take returns the oldest events without removing them.
func (r *Relay) take(ctx context.Context) ([]Stored, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, workspace_id, topic, key, event, payload, created_at
		FROM deskdb.outbox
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
