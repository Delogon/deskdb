package webhooks

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/outbound"
	"github.com/Delogon/deskdb/internal/tlsseen"
)

type deliverArgs struct {
	DeliveryID uuid.UUID `json:"deliveryId"`
	// Manual is a redelivery someone asked for: one attempt, no retries, and
	// its outcome does not count towards disabling the webhook.
	Manual bool `json:"manual,omitempty"`
}

// userAgent names the server to receivers.
const userAgent = "deskdb-webhooks/1"

// delivery is a delivery row.
type delivery struct {
	ID        uuid.UUID
	WebhookID uuid.UUID
	Event     string
	OrderKey  uuid.UUID
	Body      string
	Status    string
	Attempts  int
}

// outcome is what one attempt brought.
type outcome struct {
	started    time.Time
	duration   time.Duration
	statusCode *int
	err        string
	response   string
	tlsGroup   string // M5-S15: the key exchange group of the connection
	// final means a retry cannot help, such as an address the guard refuses.
	final bool
}

func (o outcome) success() bool {
	return o.statusCode != nil && *o.statusCode >= 200 && *o.statusCode < 300
}

// deliver sends one delivery. A failure is retried by the queue, with
// backoff, until the attempts run out; then the delivery has failed for good.
func (s *Service) deliver(ctx context.Context, job jobs.Job[deliverArgs]) error {
	d, w, err := s.loadDelivery(ctx, job.Args.DeliveryID)
	if errors.Is(err, pgx.ErrNoRows) {
		return jobs.Skip("the delivery no longer exists")
	}
	if err != nil {
		return err
	}
	if d.Status != "pending" {
		return jobs.Skip("the delivery is " + d.Status)
	}
	if !w.Enabled {
		return s.finish(ctx, d, "cancelled", job.Args.Manual)
	}

	o := s.send(ctx, w, d)
	last := job.Args.Manual || o.final || job.Attempt >= job.MaxAttempts
	if err := s.recordAttempt(ctx, d, o, job.Args.Manual); err != nil {
		return err
	}
	switch {
	case o.success():
		return s.finish(ctx, d, "delivered", job.Args.Manual)
	case last:
		return s.finish(ctx, d, "failed", job.Args.Manual)
	}
	return fmt.Errorf("webhooks: delivery %s: %s", d.ID, o.summary())
}

func (o outcome) summary() string {
	if o.statusCode != nil {
		return "the receiver answered " + strconv.Itoa(*o.statusCode)
	}
	return o.err
}

func (s *Service) loadDelivery(ctx context.Context, id uuid.UUID) (delivery, stored, error) {
	var d delivery
	err := s.pool.QueryRow(ctx, `
		SELECT id, webhook_id, event, order_key, body, status, attempts
		FROM deskdb.webhook_deliveries WHERE id = $1`, id).
		Scan(&d.ID, &d.WebhookID, &d.Event, &d.OrderKey, &d.Body, &d.Status, &d.Attempts)
	if err != nil {
		return delivery{}, stored{}, err
	}
	w, err := loadWebhook(ctx, s.pool, d.WebhookID, false)
	if err != nil {
		return delivery{}, stored{}, err
	}
	return d, w, nil
}

// send makes one attempt. It signs the body afresh, with the time of this
// attempt, and goes through the outbound guard.
func (s *Service) send(ctx context.Context, w stored, d delivery) outcome {
	o := outcome{started: s.now()}
	secret, err := s.openSecret(w)
	if err != nil {
		o.err = "The signing secret cannot be read: " + err.Error()
		return o
	}
	body := []byte(d.Body)
	ts := o.started.Unix()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(body))
	if err != nil {
		o.err, o.final = "The URL is not valid.", true
		return o
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set(HeaderDelivery, d.ID.String())
	req.Header.Set(HeaderIdempotency, d.ID.String())
	req.Header.Set(HeaderEvent, d.Event)
	req.Header.Set(HeaderWebhook, w.ID.String())
	req.Header.Set(HeaderTimestamp, strconv.FormatInt(ts, 10))
	signature := Sign(secret, ts, body)
	// For a while after a rotation, the old secret signs too.
	if len(w.PreviousSecret) > 0 && w.PreviousUntil != nil && w.PreviousUntil.After(o.started) {
		if plain, err := s.secrets.Open(w.PreviousSecret, secretContext(w.ID)); err == nil {
			signature += "," + Sign(string(plain), ts, body)
		}
	}
	req.Header.Set(HeaderSignature, signature)

	traced, seen := tlsseen.Trace(ctx)
	resp, err := s.outbound.Do(req.WithContext(traced))
	o.tlsGroup = seen.Group()
	o.duration = time.Since(o.started)
	if err != nil {
		reason, text := outbound.Describe(err)
		switch reason {
		case outbound.ReasonBlocked, outbound.ReasonSelf:
			o.err, o.final = "The URL points to a private or reserved address, which this server may not call.", true
		case outbound.ReasonTimeout:
			o.err = "The receiver did not answer in time."
		default:
			// The text never holds the URL, which can carry a token.
			o.err = trimText(text)
		}
		return o
	}
	defer func() { _ = resp.Body.Close() }()
	code := resp.StatusCode
	o.statusCode = &code
	head, _ := io.ReadAll(io.LimitReader(resp.Body, responseLimit))
	o.response = validUTF8(head)
	// Drain a little more so the connection can be reused, but not much.
	_, _ = io.CopyN(io.Discard, resp.Body, 64<<10)
	o.duration = time.Since(o.started)
	return o
}

// trimError keeps an error short for the log.
func trimError(err error) string { return trimText(err.Error()) }

// trimText keeps a text short for the log.
func trimText(msg string) string {
	return validUTF8([]byte(kernel.ClipBytes(msg, 300)))
}

// validUTF8 makes text safe to store, replacing invalid bytes and NULs.
func validUTF8(b []byte) string {
	s := strings.ToValidUTF8(string(b), "�")
	s = strings.ReplaceAll(s, "\x00", "")
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

func (s *Service) recordAttempt(ctx context.Context, d delivery, o outcome, manual bool) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var attempt int
		if err := tx.QueryRow(ctx, `
			UPDATE deskdb.webhook_deliveries SET attempts = attempts + 1 WHERE id = $1
			RETURNING attempts`, d.ID).Scan(&attempt); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO deskdb.webhook_delivery_attempts
				(delivery_id, attempt, manual, started_at, duration_ms, status_code, success, error, response, tls_group)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10, ''))`,
			d.ID, attempt, manual, o.started, int(o.duration.Milliseconds()), o.statusCode, o.success(), o.err, o.response, o.tlsGroup)
		return err
	})
}

// finish closes a delivery, counts the webhook's failures, and starts the
// next delivery about the same thing.
func (s *Service) finish(ctx context.Context, d delivery, status string, manual bool) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		w, err := loadWebhook(ctx, tx, d.WebhookID, true)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			UPDATE deskdb.webhook_deliveries SET status = $2, finished_at = now()
			WHERE id = $1 AND status = 'pending'`, d.ID, status)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil // Cancelled or finished meanwhile.
		}
		if !manual {
			switch status {
			case "delivered":
				if _, err := tx.Exec(ctx, `UPDATE deskdb.webhooks SET consecutive_failures = 0 WHERE id = $1 AND consecutive_failures <> 0`, w.ID); err != nil {
					return err
				}
			case "failed":
				var failures int
				if err := tx.QueryRow(ctx, `
					UPDATE deskdb.webhooks SET consecutive_failures = consecutive_failures + 1 WHERE id = $1
					RETURNING consecutive_failures`, w.ID).Scan(&failures); err != nil {
					return err
				}
				if failures >= DisableAfter && w.Enabled {
					return s.disable(ctx, tx, w, fmt.Sprintf("%d deliveries in a row failed.", failures))
				}
			}
		}
		return s.startNext(ctx, tx, d.WebhookID, d.OrderKey)
	})
}

// startNext starts the oldest delivery waiting behind the one that finished.
// The webhook row is locked by the caller.
func (s *Service) startNext(ctx context.Context, tx pgx.Tx, webhookID, orderKey uuid.UUID) error {
	var open bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.webhook_deliveries
			WHERE webhook_id = $1 AND order_key = $2 AND status = 'pending')`, webhookID, orderKey).Scan(&open); err != nil {
		return err
	}
	if open {
		return nil
	}
	var next uuid.UUID
	err := tx.QueryRow(ctx, `
		UPDATE deskdb.webhook_deliveries SET status = 'pending'
		WHERE id = (SELECT id FROM deskdb.webhook_deliveries
			WHERE webhook_id = $1 AND order_key = $2 AND status = 'waiting'
			ORDER BY seq, created_at, id LIMIT 1)
		RETURNING id`, webhookID, orderKey).Scan(&next)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.start(ctx, tx, next, false)
}

type sweepArgs struct{}

// sweep fails deliveries whose job was lost, such as one whose worker died on
// its last attempt, so the deliveries behind them can go; and it removes
// finished deliveries from the log once they are old.
func (s *Service) sweep(ctx context.Context, _ jobs.Job[sweepArgs]) error {
	rows, err := s.pool.Query(ctx, `
		SELECT d.id, d.webhook_id, d.event, d.order_key, d.body, d.status, d.attempts
		FROM deskdb.webhook_deliveries d
		WHERE d.status = 'pending' AND d.created_at < now() - interval '10 minutes'
			AND NOT EXISTS (SELECT 1 FROM deskdb.jobs j
				WHERE j.id = d.job_id AND j.state IN ('queued', 'running', 'failed'))
		LIMIT 500`)
	if err != nil {
		return err
	}
	lost, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (delivery, error) {
		var d delivery
		err := row.Scan(&d.ID, &d.WebhookID, &d.Event, &d.OrderKey, &d.Body, &d.Status, &d.Attempts)
		return d, err
	})
	if err != nil {
		return err
	}
	for _, d := range lost {
		if err := s.finish(ctx, d, "failed", false); err != nil {
			return err
		}
	}
	// Events set aside as unprocessable are kept as long as deliveries.
	if _, err := s.pool.Exec(ctx, `DELETE FROM deskdb.webhook_events WHERE failed_at < $1`, s.now().Add(-keepDeliveries)); err != nil {
		return err
	}
	// Old deliveries go in batches, so a large log never holds one long
	// statement. Their attempts go with them.
	cutoff := s.now().Add(-keepDeliveries)
	for {
		tag, err := s.pool.Exec(ctx, `
			DELETE FROM deskdb.webhook_deliveries
			WHERE id IN (
				SELECT id FROM deskdb.webhook_deliveries
				WHERE status IN ('delivered', 'failed', 'cancelled') AND finished_at < $1
				LIMIT $2)`, cutoff, sweepBatch)
		if err != nil {
			return err
		}
		if tag.RowsAffected() < sweepBatch {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
}

// sweepBatch bounds how many old deliveries one statement of the sweep removes.
const sweepBatch = 2000

// disabledMessage is the email that tells an owner a webhook was turned off.
func (s *Service) disabledMessage(email, name, baseName, lang string, w stored, reason string) mail.Message {
	return mail.Message{
		To:       email,
		Template: "webhook_disabled",
		Lang:     lang,
		Data: map[string]any{
			"Name": name, "Webhook": w.Name, "Base": baseName, "Reason": reason,
			"Path": "/bases/" + w.BaseID.String(),
		},
	}
}
