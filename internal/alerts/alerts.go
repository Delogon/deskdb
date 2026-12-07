// Package alerts is how the server tells its administrators that something
// needs them: a failed backup, failing scorecard checks, dead jobs. It works
// on a fresh install, where there is no SMTP server: an alert is a row in
// deskdb.instance_alerts that instance admins see as a banner in the app
// (pushed live over the realtime socket) and in the admin panel, and that the
// optional channels carry out of the building.
//
// # For other modules
//
// A module depends on the small Raiser interface, never on the Store:
//
//	type Raiser interface {
//	    Raise(ctx context.Context, key string, sev Severity, args map[string]any) error
//	    Clear(ctx context.Context, key string) error
//	}
//
// Raise says "this is wrong now". It is idempotent: call it every time the
// check runs and the condition still holds. The alert opens on the first call
// and is updated afterwards (severity and args may change), and each channel
// is notified at most once per alert key and day (UTC). Clear says "this is
// fine again": the open alert moves to the history. Clearing a key that is
// not open does nothing. Both are safe on a nil *Store and cheap enough to
// call from a periodic check.
//
// A key is a stable dotted string, "backup.failed", "scorecard.failing",
// "jobs.dead", written to be read by an operator who pastes it into a search.
// Every key has a message in English and German, registered with Define
// (usually in the module's constructor), and a Path in the app that fixes it.
// A key without a Define still works: it shows as its key with the args.
// args hold the values the message is written from; keep them small and
// never put a secret in them, because they are stored, sent to every channel
// and shown to admins. An arg named "x_de" replaces "x" in German text, for
// what the caller can only translate itself.
//
// Heartbeat pings the optional heartbeat URL; call it after each successful
// backup and scorecard run so that an external monitor notices a dead server.
//
// # Channels
//
// E-mail (on by default, to every active instance admin, through the mail
// queue in the admin's language), a signed webhook and an ntfy-compatible
// push URL. The webhook is signed as DeskDB's webhooks are (webhooks.Sign;
// docs/WEBHOOKS.md) and both go through the guarded outbound client. The
// webhook signing secret and the push and heartbeat URLs are sealed with the
// instance keyring. An alert that is acknowledged stops notifying.
package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/outbound"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/secrets"
)

// Severity says how urgent an alert is.
type Severity string

// The severities, from least to most urgent.
const (
	SeverityInfo     Severity = "info"
	SeverityWarning  Severity = "warning"
	SeverityCritical Severity = "critical"
)

func (s Severity) valid() bool {
	return s == SeverityInfo || s == SeverityWarning || s == SeverityCritical
}

// Raiser is what other modules use. See the package documentation.
type Raiser interface {
	Raise(ctx context.Context, key string, sev Severity, args map[string]any) error
	Clear(ctx context.Context, key string) error
}

// Heartbeater pings the heartbeat URL, when one is set. It logs failures and
// never returns one: a monitor that is down must not fail a backup.
type Heartbeater interface {
	Heartbeat(ctx context.Context)
}

// Sink is what a module that raises alerts and reports success takes.
type Sink interface {
	Raiser
	Heartbeater
}

// Channel names, as stored and as shown to receivers.
const (
	ChannelEmail   = "email"
	ChannelWebhook = "webhook"
	ChannelNtfy    = "ntfy"
)

// KindDeliver is the job kind that sends to the webhook and the push URL.
const KindDeliver = "alerts.deliver"

// Alert is one occurrence of an alert.
type Alert struct {
	ID             uuid.UUID      `json:"id"`
	Key            string         `json:"key"`
	Severity       Severity       `json:"severity" enum:"info,warning,critical"`
	Args           map[string]any `json:"args"`
	FirstSeenAt    time.Time      `json:"firstSeenAt"`
	LastSeenAt     time.Time      `json:"lastSeenAt"`
	AcknowledgedAt *time.Time     `json:"acknowledgedAt,omitempty"`
	AcknowledgedBy *uuid.UUID     `json:"acknowledgedBy,omitempty"`
	ClearedAt      *time.Time     `json:"clearedAt,omitempty"`
}

// Options are what New needs. Everything but Pool and Queue is optional: a
// store without Mail does not mail, one without Outbound has no webhook, push
// or heartbeat.
type Options struct {
	Pool     *pgxpool.Pool
	Queue    *jobs.Queue
	Mail     *mail.Service
	Outbound *outbound.Client
	// Secrets seals the channel secrets. Nil or without a key: they cannot
	// be stored, so those channels stay off.
	Secrets *secrets.Keyring
	Log     *slog.Logger
	// PublicOrigin is the address of the app, for the links in messages.
	PublicOrigin string
	// Now replaces the clock, for tests.
	Now func() time.Time
}

// Store keeps the alerts and notifies the channels.
type Store struct {
	pool    *pgxpool.Pool
	mail    *mail.Service
	out     *outbound.Client
	keyring *secrets.Keyring
	log     *slog.Logger
	origin  string
	now     func() time.Time
	deliver jobs.Kind[deliverArgs]
}

var (
	_ Raiser      = (*Store)(nil)
	_ Heartbeater = (*Store)(nil)
	_ Sink        = (*Store)(nil)
)

// New creates the store and registers its job kind on the queue, so call it
// before the queue starts.
func New(o Options) (*Store, error) {
	if o.Pool == nil || o.Queue == nil {
		return nil, errors.New("alerts: a pool and a queue are required")
	}
	s := &Store{
		pool: o.Pool, mail: o.Mail, out: o.Outbound, keyring: o.Secrets, log: o.Log, origin: o.PublicOrigin, now: o.Now,
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.now == nil {
		s.now = time.Now
	}
	s.deliver = jobs.Register(o.Queue, KindDeliver, jobs.KindOptions{
		MaxAttempts: 5, Timeout: time.Minute, Backoff: 30 * time.Second, Priority: 10, ReadOnly: jobs.ReadOnlyKeep,
	}, s.runDeliver)
	return s, nil
}

// day is the UTC date a notification counts for.
func (s *Store) day() time.Time {
	n := s.now().UTC()
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
}

type change int

const (
	unchanged change = iota
	opened
	updated
)

// Raise opens the alert for key, or updates the open one, and notifies the
// channels that have not heard of this key today.
func (s *Store) Raise(ctx context.Context, key string, sev Severity, args map[string]any) error {
	if s == nil {
		return nil
	}
	if key == "" || len(key) > 100 {
		return kernel.Invalid("alerts: the key must be 1 to 100 characters")
	}
	if !sev.valid() {
		return kernel.Invalid("alerts: unknown severity " + string(sev))
	}
	if args == nil {
		args = map[string]any{}
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("alerts: encode the arguments of %s: %w", key, err)
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		a, how, acked, err := s.upsert(ctx, tx, key, sev, raw)
		if err != nil {
			return err
		}
		if how != unchanged {
			if err := s.announce(ctx, tx); err != nil {
				return err
			}
		}
		if acked {
			return nil
		}
		return s.notify(ctx, tx, a)
	})
}

// upsert opens or updates the open alert of the key.
func (s *Store) upsert(ctx context.Context, tx pgx.Tx, key string, sev Severity, raw []byte) (Alert, change, bool, error) {
	for range 3 {
		a := Alert{Key: key, Severity: sev}
		err := tx.QueryRow(ctx, `
			INSERT INTO deskdb.instance_alerts (key, severity, args, first_seen_at, last_seen_at)
			VALUES ($1, $2, $3, $4, $4)
			ON CONFLICT (key) WHERE cleared_at IS NULL DO NOTHING
			RETURNING id, first_seen_at, last_seen_at`, key, string(sev), raw, s.now()).Scan(&a.ID, &a.FirstSeenAt, &a.LastSeenAt)
		if err == nil {
			a.Args = decodeArgs(raw)
			return a, opened, false, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return Alert{}, 0, false, fmt.Errorf("alerts: open %s: %w", key, err)
		}
		// Already open: update it, noting whether anything the admins see changed.
		var diff, acked bool
		var oldSev string
		var oldArgs []byte
		err = tx.QueryRow(ctx, `
			SELECT id, first_seen_at, (severity <> $2 OR args <> $3::jsonb), acknowledged_at IS NOT NULL, severity, args
			FROM deskdb.instance_alerts WHERE key = $1 AND cleared_at IS NULL FOR UPDATE`,
			key, string(sev), raw).Scan(&a.ID, &a.FirstSeenAt, &diff, &acked, &oldSev, &oldArgs)
		if errors.Is(err, pgx.ErrNoRows) {
			continue // cleared in between: open it again
		}
		if err != nil {
			return Alert{}, 0, false, fmt.Errorf("alerts: read %s: %w", key, err)
		}
		a.LastSeenAt = s.now()
		// An acknowledgement covers what the admin saw. When it gets worse (a
		// higher severity, or a member that was not listed before) it no longer
		// holds: the alert is back in the banner and tells the channels again.
		reopen := acked && (rank(sev) > rank(Severity(oldSev)) || hasNewMember(oldArgs, raw))
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.instance_alerts SET severity = $2, args = $3, last_seen_at = $4,
				acknowledged_at = CASE WHEN $5 THEN NULL ELSE acknowledged_at END,
				acknowledged_by = CASE WHEN $5 THEN NULL ELSE acknowledged_by END
			WHERE id = $1`,
			a.ID, string(sev), raw, a.LastSeenAt, reopen); err != nil {
			return Alert{}, 0, false, fmt.Errorf("alerts: update %s: %w", key, err)
		}
		a.Args = decodeArgs(raw)
		if reopen {
			acked = false
		}
		if diff {
			return a, updated, acked, nil
		}
		return a, unchanged, acked, nil
	}
	return Alert{}, 0, false, fmt.Errorf("alerts: %s kept changing while it was raised", key)
}

// rank orders the severities; an unknown one ranks lowest.
func rank(s Severity) int {
	switch s {
	case SeverityInfo:
		return 1
	case SeverityWarning:
		return 2
	case SeverityCritical:
		return 3
	}
	return 0
}

// MembersArg is the argument in which an alert that stands for a set of things
// (the failing setup checks) lists them, as strings. A member that was not in
// the previous list is news even for an acknowledged alert.
const MembersArg = "members"

func members(raw []byte) map[string]bool {
	var v struct {
		M []string `json:"members"`
	}
	_ = json.Unmarshal(raw, &v)
	set := make(map[string]bool, len(v.M))
	for _, m := range v.M {
		set[m] = true
	}
	return set
}

func hasNewMember(oldRaw, newRaw []byte) bool {
	old := members(oldRaw)
	for m := range members(newRaw) {
		if !old[m] {
			return true
		}
	}
	return false
}

func decodeArgs(raw []byte) map[string]any {
	m := map[string]any{}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	_ = d.Decode(&m)
	return m
}

// Clear moves the open alert of the key, if there is one, to the history.
func (s *Store) Clear(ctx context.Context, key string) error {
	if s == nil {
		return nil
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE deskdb.instance_alerts SET cleared_at = $2 WHERE key = $1 AND cleared_at IS NULL`, key, s.now())
		if err != nil {
			return fmt.Errorf("alerts: clear %s: %w", key, err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		// The history is kept for a year; the notification log for a week.
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.instance_alerts WHERE cleared_at < $1`, s.now().AddDate(-1, 0, 0)); err != nil {
			return fmt.Errorf("alerts: prune the history: %w", err)
		}
		return s.announce(ctx, tx)
	})
}

// Acknowledge marks an open alert as seen by an admin: it leaves the banner
// and stops notifying, and stays open until its cause is gone.
func (s *Store) Acknowledge(ctx context.Context, id, userID uuid.UUID) (Alert, error) {
	var a Alert
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE deskdb.instance_alerts SET acknowledged_at = $3, acknowledged_by = $2
			WHERE id = $1 AND cleared_at IS NULL AND acknowledged_at IS NULL`, id, userID, s.now())
		if err != nil {
			return fmt.Errorf("alerts: acknowledge: %w", err)
		}
		if tag.RowsAffected() == 0 {
			var open, acked bool
			err := tx.QueryRow(ctx, `
				SELECT cleared_at IS NULL, acknowledged_at IS NOT NULL FROM deskdb.instance_alerts WHERE id = $1`, id).Scan(&open, &acked)
			if errors.Is(err, pgx.ErrNoRows) {
				return kernel.NotFound("alert")
			}
			if err != nil {
				return err
			}
			if !open {
				return kernel.Conflict("This alert has already cleared itself.")
			}
			// Acknowledged already: acknowledging twice is not a mistake.
		}
		a, err = scanOne(ctx, tx, id)
		if err != nil {
			return err
		}
		return s.announce(ctx, tx)
	})
	return a, err
}

const alertColumns = `id, key, severity, args, first_seen_at, last_seen_at, acknowledged_at, acknowledged_by, cleared_at`

type scanner interface{ Scan(dest ...any) error }

func scanAlert(r scanner) (Alert, error) {
	var a Alert
	var sev string
	var raw []byte
	if err := r.Scan(&a.ID, &a.Key, &sev, &raw, &a.FirstSeenAt, &a.LastSeenAt, &a.AcknowledgedAt, &a.AcknowledgedBy, &a.ClearedAt); err != nil {
		return Alert{}, err
	}
	a.Severity = Severity(sev)
	a.Args = decodeArgs(raw)
	return a, nil
}

func scanOne(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, id uuid.UUID) (Alert, error) {
	a, err := scanAlert(q.QueryRow(ctx, `SELECT `+alertColumns+` FROM deskdb.instance_alerts WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Alert{}, kernel.NotFound("alert")
	}
	return a, err
}

// Overview is what the admin panel and the banner show.
type Overview struct {
	// Open alerts, the most urgent and then the newest first.
	Open []Alert
	// History is the cleared alerts, newest first, at most historyLimit.
	History []Alert
}

// List returns the open alerts and the latest historyLimit cleared ones.
func (s *Store) List(ctx context.Context, historyLimit int) (Overview, error) {
	o := Overview{Open: []Alert{}, History: []Alert{}}
	read := func(sql string, args ...any) ([]Alert, error) {
		rows, err := s.pool.Query(ctx, sql, args...)
		if err != nil {
			return nil, fmt.Errorf("alerts: list: %w", err)
		}
		defer rows.Close()
		out := []Alert{}
		for rows.Next() {
			a, err := scanAlert(rows)
			if err != nil {
				return nil, fmt.Errorf("alerts: list: %w", err)
			}
			out = append(out, a)
		}
		return out, rows.Err()
	}
	var err error
	if o.Open, err = read(`
		SELECT ` + alertColumns + ` FROM deskdb.instance_alerts WHERE cleared_at IS NULL
		ORDER BY CASE severity WHEN 'critical' THEN 0 WHEN 'warning' THEN 1 ELSE 2 END, first_seen_at DESC, id DESC`); err != nil {
		return Overview{}, err
	}
	if o.History, err = read(`
		SELECT `+alertColumns+` FROM deskdb.instance_alerts WHERE cleared_at IS NOT NULL
		ORDER BY cleared_at DESC, id DESC LIMIT $1`, historyLimit); err != nil {
		return Overview{}, err
	}
	return o, nil
}

// announce tells every active admin's open tabs that the alerts changed. The
// event carries no content: the client fetches the list, which checks access.
func (s *Store) announce(ctx context.Context, tx pgx.Tx) error {
	rows, err := tx.Query(ctx, `SELECT id FROM deskdb.users WHERE is_admin AND disabled_at IS NULL`)
	if err != nil {
		return fmt.Errorf("alerts: list admins: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return fmt.Errorf("alerts: list admins: %w", err)
	}
	for _, id := range ids {
		if err := outbox.Add(ctx, tx, outbox.Event{Topic: outbox.TopicUser, Key: id, Name: outbox.EventAlertsChanged}); err != nil {
			return err
		}
	}
	return nil
}
