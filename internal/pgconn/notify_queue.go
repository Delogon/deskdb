package pgconn

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/alerts"
	"github.com/Delogon/deskdb/internal/db"
)

// PostgreSQL has one queue for NOTIFY for the whole server, and no right that
// closes it: every role may LISTEN and NOTIFY. The queue keeps what a
// listening session has not read, and a session reads only between
// transactions. So one login that listens and keeps a transaction open while
// another one notifies fills it, and in a full queue every transaction that
// notifies fails at its commit. DeskDB's writes do (migration 0003). The
// maintenance process, which may end the sessions of the logins, looks at the
// queue every few seconds and makes room long before that.

// KeyNotifyQueue is the alert of the queue.
const KeyNotifyQueue = "pgconn.notify_queue"

func init() {
	alerts.Define(alerts.Def{
		Key: KeyNotifyQueue, Path: "/admin/scorecard",
		EN: alerts.Text{
			Title: "PostgreSQL's notification queue was filling up",
			Body: "The queue of NOTIFY was {before} full and is {after} full now. When it is full, DeskDB cannot save changes. " +
				"DeskDB ended sessions of these database logins: {logins}. If the queue stays full, another program on the server holds it (docs/POSTGRES.md).",
		},
		DE: alerts.Text{
			Title: "Die Benachrichtigungs-Warteschlange von PostgreSQL lief voll",
			Body: "Die Warteschlange von NOTIFY war zu {before} voll und ist jetzt zu {after} voll. Ist sie ganz voll, kann DeskDB keine Änderungen speichern. " +
				"DeskDB hat Sitzungen dieser Datenbank-Zugänge beendet: {logins}. Bleibt die Warteschlange voll, hält ein anderes Programm auf dem Server sie auf (docs/POSTGRES.md).",
		},
	})
}

const (
	queueEvery     = 15 * time.Second
	queueThreshold = 0.10
	// queueMinAge spares short transactions: one that is younger cannot hold
	// much of the queue.
	queueMinAge = 15 * time.Second
	// queueCalm is how long the queue has to be fine before the alert goes.
	queueCalm = time.Hour
)

// QueueWatch keeps the logins from filling the queue. One goroutine uses it.
type QueueWatch struct {
	m *Manager
	// Threshold is the part of the queue, from 0 to 1, from which on sessions
	// are ended. MinAge is how old a transaction has to be for that. Tests
	// change them.
	Threshold float64
	MinAge    time.Duration

	lastHigh time.Time
	cleared  bool
}

// NewQueueWatch returns the watch of the maintenance process.
func (s *Service) NewQueueWatch() *QueueWatch {
	// An alert of an earlier run is cleared after a calm time too.
	return &QueueWatch{m: s.Manager, Threshold: queueThreshold, MinAge: queueMinAge, lastHigh: time.Now()}
}

// Run checks the queue until ctx ends. It is no job: those are rows, and a
// row every few seconds is much for a check that nearly never finds anything.
func (w *QueueWatch) Run(ctx context.Context) {
	tick := time.NewTicker(queueEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			cctx, cancel := context.WithTimeout(ctx, time.Minute)
			if err := w.Check(cctx); err != nil && ctx.Err() == nil {
				w.m.log.Warn("pgconn: the notification queue could not be checked", "err", err)
			}
			cancel()
		}
	}
}

// Check reads how full the queue is. Above the threshold it ends the sessions
// of logins that notify right now, then those in an old transaction until
// there is room, and raises the alert.
func (w *QueueWatch) Check(ctx context.Context) error {
	m := w.m
	before, err := queueUsage(ctx, m.pool)
	if err != nil {
		return err
	}
	if before < w.Threshold {
		if m.alerts == nil || w.cleared || time.Since(w.lastHigh) < queueCalm {
			return nil
		}
		if err := m.alerts.Clear(ctx, KeyNotifyQueue); err != nil {
			return err
		}
		w.cleared = true
		return nil
	}
	w.lastHigh, w.cleared = time.Now(), false

	var errs []error
	var ended []string
	end := func(l Login, where string, args ...any) {
		n, err := m.endLoginSessions(ctx, l, where, args...)
		if err != nil {
			errs = append(errs, err)
		}
		if n > 0 {
			name := l.Role
			if l.Database != "" {
				name = l.Database + " (" + l.Role + ")"
			}
			ended = append(ended, name)
			m.log.Warn("pgconn: ended sessions that fill the notification queue", "role", l.Role, "sessions", n, "usage", before)
		}
	}

	pids, err := w.notifying(ctx)
	if err != nil {
		errs = append(errs, err)
	}
	if len(pids) > 0 {
		logins, err := m.loginsWith(ctx, ` AND a.pid = ANY($1)`, pids)
		if err != nil {
			errs = append(errs, err)
		}
		for _, l := range logins {
			end(l, ` AND a.pid = ANY($2)`, pids)
		}
	}
	logins, err := m.loginsWith(ctx, inTransaction)
	if err != nil {
		errs = append(errs, err)
	}
	for _, l := range logins {
		// Nobody can see who listens. The one that holds the queue is in a
		// transaction, so the logins with one lose it, one after the other, until it moves.
		if now, err := queueUsage(ctx, m.pool); err != nil || now < w.Threshold {
			break
		}
		end(l, inTransaction+` AND a.xact_start < clock_timestamp() - $2 * interval '1 second'`, w.MinAge.Seconds())
	}
	after, err := queueUsage(ctx, m.pool)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	if m.alerts != nil {
		slices.Sort(ended)
		names, sev := strings.Join(slices.Compact(ended), ", "), alerts.SeverityWarning
		if names == "" {
			names = "-"
		}
		if after >= w.Threshold {
			sev = alerts.SeverityCritical
		}
		// Last: the alert is a write that notifies too.
		errs = append(errs, m.alerts.Raise(ctx, KeyNotifyQueue, sev, map[string]any{
			"before": percent(before), "after": percent(after), "logins": safeText(names),
		}))
	}
	return errors.Join(errs...)
}

func percent(part float64) string { return fmt.Sprintf("%.0f %%", part*100) }

func queueUsage(ctx context.Context, q db.Querier) (float64, error) {
	var part float64
	if err := q.QueryRow(ctx, `SELECT pg_notification_queue_usage()`).Scan(&part); err != nil {
		return 0, fmt.Errorf("pgconn: read the notification queue: %w", err)
	}
	return part, nil
}

// notifying returns the sessions of logins that are committing a NOTIFY. Such
// a commit holds or waits for the lock of "database 0" that keeps the queue
// in order; every role may see that, unlike the statement. The lock is held
// shortly, so this looks a few times.
func (w *QueueWatch) notifying(ctx context.Context) ([]int32, error) {
	var pids []int32
	for range 20 {
		now, err := collect[int32](ctx, w.m.pool, `
			SELECT a.pid FROM pg_locks k JOIN pg_stat_activity a ON a.pid = k.pid
			WHERE k.locktype = 'object' AND k.database = 0 AND k.classid = 'pg_database'::regclass AND k.objid = 0
			  AND a.usename ~ $1`, managedPattern)
		if err != nil {
			return pids, err
		}
		pids = append(pids, now...)
		select {
		case <-ctx.Done():
			return pids, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	slices.Sort(pids)
	return slices.Compact(pids), nil
}

// loginsWith returns this DeskDB's logins that have a session (a) for which
// where holds, in any database.
func (m *Manager) loginsWith(ctx context.Context, where string, args ...any) ([]Login, error) {
	ids, err := collect[uuid.UUID](ctx, m.pool, `
		SELECT l.id FROM deskdb.pg_logins l
		WHERE EXISTS (SELECT 1 FROM pg_stat_activity a WHERE a.usename = l.role_name`+where+`) ORDER BY l.id`, args...)
	if err != nil {
		return nil, err
	}
	var out []Login
	for _, id := range ids {
		l, err := readLogin(ctx, m.pool, id, "")
		if err != nil || l.validate() != nil {
			continue // dropped meanwhile, or a row that names some other role
		}
		out = append(out, l)
	}
	return out, nil
}

// endLoginSessions ends the sessions of a login, in any database, for which
// where holds, and waits a moment until they are gone. $1 is the role.
func (m *Manager) endLoginSessions(ctx context.Context, l Login, where string, args ...any) (int, error) {
	var pids []int32
	terminate := func(q db.Querier) error {
		var err error
		pids, err = collect[int32](ctx, q, `
			SELECT x.pid FROM (SELECT a.pid, pg_terminate_backend(a.pid) AS ok FROM pg_stat_activity a WHERE a.usename = $1`+where+`) x
			WHERE x.ok`, append([]any{l.Role}, args...)...)
		return err
	}
	act := func(conn *pgx.Conn) error {
		// A job that acts for the login right now gave this role its rights.
		// Granting them again would take them from that job at the end.
		var may bool
		if err := conn.QueryRow(ctx, `SELECT pg_has_role(current_user, $1, 'USAGE')`, l.Role).Scan(&may); err != nil {
			return err
		}
		if may {
			return terminate(conn)
		}
		return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			return m.asMember(ctx, tx, l.Role, func() error { return terminate(tx) })
		})
	}
	// With the login's lock when it is free. A long job, or a read login
	// itself, may hold it, and the queue cannot wait for that.
	got, err := m.withLogin(ctx, l.ID, false, act)
	if err == nil && !got {
		err = m.withConn(ctx, act)
	}
	if err != nil {
		return 0, fmt.Errorf("pgconn: end the sessions of %s: %w", l.Role, err)
	}
	for range 40 {
		var left bool
		if err := m.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = ANY($1) AND usename = $2)`, pids, l.Role).Scan(&left); err != nil {
			return len(pids), err
		}
		if !left {
			break
		}
		select {
		case <-ctx.Done():
			return len(pids), ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return len(pids), nil
}
