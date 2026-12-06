package webhooks

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/kernel"
)

// deliveryPage is how many deliveries one page of the log holds.
const deliveryPage = 50

const deliveryColumns = `d.id, d.event, d.status, d.attempts, d.created_at, d.finished_at,
	(SELECT a.status_code FROM deskdb.webhook_delivery_attempts a WHERE a.delivery_id = d.id ORDER BY a.id DESC LIMIT 1)`

func scanDelivery(row pgx.Row) (api.WebhookDelivery, error) {
	var d api.WebhookDelivery
	err := row.Scan(&d.ID, &d.Event, &d.Status, &d.Attempts, &d.CreatedAt, &d.FinishedAt, &d.LastStatusCode)
	return d, err
}

// Deliveries returns a page of a webhook's delivery log, newest first. before
// is the Next of the previous page, or empty for the first.
func (s *Service) Deliveries(ctx context.Context, actor auth.Actor, webhookID uuid.UUID, before string) (api.WebhookDeliveryPage, error) {
	if _, err := s.authorized(ctx, s.pool, actor, webhookID, false); err != nil {
		return api.WebhookDeliveryPage{}, err
	}
	cursorTime, cursorID, err := parseCursor(before)
	if err != nil {
		return api.WebhookDeliveryPage{}, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+deliveryColumns+`
		FROM deskdb.webhook_deliveries d
		WHERE d.webhook_id = $1 AND ($2::timestamptz IS NULL OR (d.created_at, d.id) < ($2, $3))
		ORDER BY d.created_at DESC, d.id DESC LIMIT $4`, webhookID, cursorTime, cursorID, deliveryPage+1)
	if err != nil {
		return api.WebhookDeliveryPage{}, fmt.Errorf("webhooks: list deliveries: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (api.WebhookDelivery, error) { return scanDelivery(row) })
	if err != nil {
		return api.WebhookDeliveryPage{}, fmt.Errorf("webhooks: list deliveries: %w", err)
	}
	page := api.WebhookDeliveryPage{Items: items}
	if len(items) > deliveryPage {
		page.Items = items[:deliveryPage]
		last := page.Items[deliveryPage-1]
		page.Next = makeCursor(last.CreatedAt, last.ID)
	}
	if page.Items == nil {
		page.Items = []api.WebhookDelivery{}
	}
	return page, nil
}

func makeCursor(t time.Time, id uuid.UUID) string {
	return base64.RawURLEncoding.EncodeToString([]byte(t.UTC().Format(time.RFC3339Nano) + "|" + id.String()))
}

func parseCursor(s string) (*time.Time, uuid.UUID, error) {
	if s == "" {
		return nil, uuid.Nil, nil
	}
	bad := kernel.Invalid("The page cursor is not valid.")
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, uuid.Nil, bad
	}
	ts, idText, ok := strings.Cut(string(raw), "|")
	if !ok {
		return nil, uuid.Nil, bad
	}
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return nil, uuid.Nil, bad
	}
	id, err := uuid.Parse(idText)
	if err != nil {
		return nil, uuid.Nil, bad
	}
	return &t, id, nil
}

// Delivery returns one delivery with its body and attempts.
func (s *Service) Delivery(ctx context.Context, actor auth.Actor, webhookID, deliveryID uuid.UUID) (api.WebhookDeliveryDetail, error) {
	if _, err := s.authorized(ctx, s.pool, actor, webhookID, false); err != nil {
		return api.WebhookDeliveryDetail{}, err
	}
	var out api.WebhookDeliveryDetail
	row := s.pool.QueryRow(ctx, `SELECT `+deliveryColumns+`, d.body
		FROM deskdb.webhook_deliveries d WHERE d.id = $1 AND d.webhook_id = $2`, deliveryID, webhookID)
	err := row.Scan(&out.ID, &out.Event, &out.Status, &out.Attempts, &out.CreatedAt, &out.FinishedAt, &out.LastStatusCode, &out.Body)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, kernel.NotFound("delivery")
	}
	if err != nil {
		return out, fmt.Errorf("webhooks: read delivery: %w", err)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT attempt, manual, started_at, duration_ms, status_code, success, error, response, COALESCE(tls_group, '')
		FROM deskdb.webhook_delivery_attempts WHERE delivery_id = $1 ORDER BY id`, deliveryID)
	if err != nil {
		return out, fmt.Errorf("webhooks: read attempts: %w", err)
	}
	out.AttemptsList, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (api.WebhookDeliveryAttempt, error) {
		var a api.WebhookDeliveryAttempt
		err := row.Scan(&a.Attempt, &a.Manual, &a.StartedAt, &a.DurationMs, &a.StatusCode, &a.Success, &a.Error, &a.Response, &a.TLSGroup)
		return a, err
	})
	if err != nil {
		return out, fmt.Errorf("webhooks: read attempts: %w", err)
	}
	if out.AttemptsList == nil {
		out.AttemptsList = []api.WebhookDeliveryAttempt{}
	}
	return out, nil
}

// Redeliver sends a finished delivery once more, with the same body and
// idempotency id. It does not wait for other deliveries about the same thing.
func (s *Service) Redeliver(ctx context.Context, actor auth.Actor, webhookID, deliveryID uuid.UUID) (api.WebhookDelivery, error) {
	var out api.WebhookDelivery
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		w, err := s.authorized(ctx, tx, actor, webhookID, true)
		if err != nil {
			return err
		}
		if !w.Enabled {
			return kernel.Conflict("Turn the webhook on before redelivering.")
		}
		var status string
		err = tx.QueryRow(ctx, `SELECT status FROM deskdb.webhook_deliveries WHERE id = $1 AND webhook_id = $2 FOR UPDATE`,
			deliveryID, webhookID).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.NotFound("delivery")
		}
		if err != nil {
			return err
		}
		if status == "waiting" || status == "pending" {
			return kernel.Conflict("This delivery has not finished yet.")
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.webhook_deliveries SET status = 'pending', finished_at = NULL WHERE id = $1`, deliveryID); err != nil {
			return err
		}
		if err := s.start(ctx, tx, deliveryID, true); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, actor, w, audit.WebhookRedeliver, map[string]any{"deliveryId": deliveryID}); err != nil {
			return err
		}
		out, err = scanDelivery(tx.QueryRow(ctx, `SELECT `+deliveryColumns+` FROM deskdb.webhook_deliveries d WHERE d.id = $1`, deliveryID))
		return err
	})
	return out, err
}
