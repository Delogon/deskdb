package webhooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbox"
	"github.com/Delogon/deskdb/internal/tables"
)

// relayed reports whether webhooks can turn an outbox event into anything.
func relayed(name string) bool {
	switch name {
	case outbox.EventRecordsChanged, outbox.EventSchemaChanged, outbox.EventViewsChanged, outbox.EventBaseChanged,
		outbox.EventRecordsIngested: // M7-D07: a batch of readings, one bulk record.created delivery
		return true
	}
	return false
}

// Collect is the relay's subscriber. It keeps the events of workspaces that
// have an enabled webhook and enqueues a fanout job for them. It does no more
// than two short statements, as the relay asks of its handlers. When a
// statement fails it returns the error, and the relay keeps the events and
// offers them again, so a short database problem loses nothing. Repeats are
// harmless: webhook_events ignores an id it already has.
func (s *Service) Collect(ctx context.Context, events []outbox.Stored) error {
	var keep []outbox.Stored
	workspaces := map[uuid.UUID]bool{}
	for _, ev := range events {
		if relayed(ev.Name) {
			keep = append(keep, ev)
			workspaces[ev.WorkspaceID] = true
		}
	}
	if len(keep) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, 0, len(workspaces))
	for id := range workspaces {
		ids = append(ids, id)
	}
	// Most changes happen where no webhook listens: one statement, outside a
	// transaction, settles that, so the relay is held up as little as possible.
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT workspace_id FROM deskdb.webhooks WHERE enabled AND workspace_id = ANY($1)`, ids)
	var active []uuid.UUID
	if err == nil {
		active, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	}
	if err != nil {
		return fmt.Errorf("webhooks: look for webhooks: %w", err)
	}
	if len(active) == 0 {
		return nil
	}
	wanted := map[uuid.UUID]bool{}
	for _, id := range active {
		wanted[id] = true
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}
		for _, ev := range keep {
			if !wanted[ev.WorkspaceID] {
				continue
			}
			batch.Queue(`
				INSERT INTO deskdb.webhook_events (id, workspace_id, topic, key, event, payload, created_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (id) DO NOTHING`,
				ev.ID, ev.WorkspaceID, ev.Topic, ev.Key, ev.Name, []byte(ev.Payload), ev.CreatedAt)
		}
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return err
		}
		return s.wakeFanout(ctx, tx)
	})
	if err != nil {
		return fmt.Errorf("webhooks: collect change events: %w", err)
	}
	return nil
}

// wakeFanout enqueues a fanout job unless one is already waiting to start.
// A job that is running may have read its events already, and one that waits
// for a later time (to retry a stuck event) will not start now, so neither
// counts.
func (s *Service) wakeFanout(ctx context.Context, tx pgx.Tx) error {
	var waiting bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.jobs WHERE kind = $1 AND state = 'queued' AND run_at <= now())`,
		s.fanoutKind.Name()).Scan(&waiting); err != nil {
		return err
	}
	if waiting {
		return nil
	}
	_, err := s.fanoutKind.Enqueue(ctx, tx, fanoutArgs{})
	return err
}

// Events the fanout cannot process are retried with a growing pause and then
// parked, so one bad event never stops the webhooks of every workspace.
const (
	maxEventAttempts = 5
	eventRetryStep   = 30 * time.Second
)

type fanoutArgs struct{}

// fanoutBatch bounds the events one transaction of the fanout handles.
const fanoutBatch = 100

// fanout turns collected events into deliveries, oldest first. One fanout
// runs at a time, so deliveries are made in the order the changes happened.
func (s *Service) fanout(ctx context.Context, _ jobs.Job[fanoutArgs]) error {
	for {
		n, err := s.fanoutOnce(ctx)
		if err != nil {
			return err
		}
		if n < fanoutBatch {
			break
		}
	}
	// Events that failed wait for their retry: come back then.
	var next *time.Time
	if err := s.pool.QueryRow(ctx, `
		SELECT min(retry_at) FROM deskdb.webhook_events WHERE failed_at IS NULL AND retry_at IS NOT NULL`).Scan(&next); err != nil {
		return err
	}
	if next != nil {
		_, err := s.fanoutKind.Enqueue(ctx, s.pool, fanoutArgs{}, jobs.RunAt(*next))
		return err
	}
	return nil
}

// collected is an event waiting in deskdb.webhook_events.
type collected struct {
	outbox.Stored
}

func (s *Service) fanoutOnce(ctx context.Context) (int, error) {
	n := 0
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// One fanout at a time: a second waits here and then finds what the
		// first left.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('deskdb.webhooks.fanout', 49))`); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT id, workspace_id, topic, key, event, payload, created_at
			FROM deskdb.webhook_events
			WHERE failed_at IS NULL AND (retry_at IS NULL OR retry_at <= now())
			ORDER BY id LIMIT $1`, fanoutBatch)
		if err != nil {
			return err
		}
		var events []collected
		for rows.Next() {
			var ev collected
			if err := rows.Scan(&ev.ID, &ev.WorkspaceID, &ev.Topic, &ev.Key, &ev.Name, &ev.Payload, &ev.CreatedAt); err != nil {
				rows.Close()
				return err
			}
			events = append(events, ev)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		n = len(events)
		ids := make([]int64, 0, len(events))
		for _, ev := range events {
			// Each event runs in a savepoint: when it fails, what it did is
			// undone and the others go on.
			sp, err := tx.Begin(ctx)
			if err != nil {
				return err
			}
			if err := s.fanoutEvent(ctx, sp, ev); err != nil {
				if rbErr := sp.Rollback(ctx); rbErr != nil || ctx.Err() != nil {
					return fmt.Errorf("webhooks: fan out event %d: %w", ev.ID, err)
				}
				if err := s.eventFailed(ctx, tx, ev, err); err != nil {
					return err
				}
				continue
			}
			if err := sp.Commit(ctx); err != nil {
				return err
			}
			ids = append(ids, ev.ID)
		}
		_, err = tx.Exec(ctx, `DELETE FROM deskdb.webhook_events WHERE id = ANY($1)`, ids)
		return err
	})
	return n, err
}

// eventFailed notes that an event could not be fanned out: it is retried later,
// and parked after maxEventAttempts with its last error.
func (s *Service) eventFailed(ctx context.Context, tx pgx.Tx, ev collected, cause error) error {
	msg := trimError(cause)
	var attempts int
	var parked bool
	if err := tx.QueryRow(ctx, `
		UPDATE deskdb.webhook_events SET attempts = attempts + 1, last_error = $2,
			retry_at = now() + $3 * (attempts + 1) * interval '1 second',
			failed_at = CASE WHEN attempts + 1 >= $4 THEN now() END
		WHERE id = $1 RETURNING attempts, failed_at IS NOT NULL`,
		ev.ID, msg, int64(eventRetryStep/time.Second), maxEventAttempts).Scan(&attempts, &parked); err != nil {
		return fmt.Errorf("webhooks: note failed event %d: %w", ev.ID, err)
	}
	if parked {
		s.log.Error("webhooks: an event could not be turned into deliveries and was set aside",
			"event", ev.ID, "name", ev.Name, "workspace", ev.WorkspaceID, "attempts", attempts, "err", msg)
	} else {
		s.log.Warn("webhooks: an event could not be turned into deliveries; trying again later",
			"event", ev.ID, "name", ev.Name, "workspace", ev.WorkspaceID, "attempts", attempts, "err", msg)
	}
	return nil
}

// change is one thing a delivery is about.
type change struct {
	event    string
	orderKey uuid.UUID
	// record is set for a record event that names one record; deleted
	// records carry only their id.
	recordID *uuid.UUID
	record   *api.Record
	// bulk marks a record event about too many records to list.
	bulk bool
}

// target is what a webhook must match to receive an event.
type target struct {
	workspaceID uuid.UUID
	baseID      uuid.UUID
	table       *tables.Table // nil for base events
	// tableScoped events follow a webhook's table filter.
	tableScoped bool
}

func (s *Service) fanoutEvent(ctx context.Context, tx pgx.Tx, ev collected) error {
	var tgt target
	var changes []change
	tgt.workspaceID = ev.WorkspaceID
	switch ev.Name {
	case outbox.EventBaseChanged:
		tgt.baseID = ev.Key
		changes = []change{{event: EventTableChanged, orderKey: ev.Key}}
	case outbox.EventSchemaChanged, outbox.EventViewsChanged, outbox.EventRecordsChanged, outbox.EventRecordsIngested:
		t, err := s.tables.Load(ctx, ev.Key)
		if kernel.AsNotFound(err) {
			return nil // The table is gone; there is nobody to tell.
		}
		if err != nil {
			return err
		}
		tgt.baseID, tgt.table, tgt.tableScoped = t.BaseID, &t, true
		switch ev.Name {
		case outbox.EventSchemaChanged:
			changes = []change{{event: EventFieldChanged, orderKey: t.ID}}
		case outbox.EventViewsChanged:
			changes = []change{{event: EventViewChanged, orderKey: t.ID}}
		default:
			if changes, err = s.recordChanges(ctx, ev, &t); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	if len(changes) == 0 {
		return nil
	}

	hooks, err := s.matching(ctx, tx, tgt, changes)
	if err != nil {
		return err
	}
	for _, w := range hooks {
		if err := s.deliverTo(ctx, tx, w, ev, tgt, changes); err != nil {
			return err
		}
	}
	return nil
}

// recordChanges reads the records a records.changed event names. They are
// read now, shortly after the change, so a later change may already show.
func (s *Service) recordChanges(ctx context.Context, ev collected, t *tables.Table) ([]change, error) {
	var p outbox.RecordsChanged
	if err := json.Unmarshal(ev.Payload, &p); err != nil {
		return nil, nil
	}
	event := EventRecordUpdated
	switch p.Change {
	case outbox.ChangeCreate:
		event = EventRecordCreated
	case outbox.ChangeDelete:
		event = EventRecordDeleted
	}
	if p.Kind == "delete" {
		event = EventRecordDeleted
	}
	if len(p.IDs) == 0 {
		return []change{{event: event, orderKey: t.ID, bulk: true}}, nil
	}
	byID := map[uuid.UUID]*api.Record{}
	if event != EventRecordDeleted {
		loaded, recs, err := s.records.LoadForSystem(ctx, t.ID, p.IDs)
		if kernel.AsNotFound(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		*t = loaded
		for i := range recs {
			byID[recs[i].ID] = &recs[i]
		}
	}
	out := make([]change, 0, len(p.IDs))
	for _, id := range p.IDs {
		// A record deleted since is sent with its id alone; its delete
		// event follows.
		out = append(out, change{event: event, orderKey: id, recordID: &id, record: byID[id]})
	}
	return out, nil
}

// matching returns the enabled webhooks of the target's base that want any of
// the changes, locked so their deliveries are added in order.
func (s *Service) matching(ctx context.Context, tx pgx.Tx, tgt target, changes []change) ([]stored, error) {
	events := make([]string, 0, 1)
	for _, c := range changes {
		if len(events) == 0 || events[len(events)-1] != c.event {
			events = append(events, c.event)
		}
	}
	var tableID *uuid.UUID
	if tgt.tableScoped {
		tableID = &tgt.table.ID
	}
	rows, err := tx.Query(ctx, `SELECT `+webhookColumns+` FROM deskdb.webhooks
		WHERE base_id = $1 AND enabled AND events && $2
			AND ($3::uuid IS NULL OR table_id IS NULL OR table_id = $3)
		ORDER BY id FOR UPDATE`, tgt.baseID, events, tableID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []stored
	for rows.Next() {
		w, err := scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// deliverTo adds the deliveries of one event to one webhook.
func (s *Service) deliverTo(ctx context.Context, tx pgx.Tx, w stored, ev collected, tgt target, changes []change) error {
	// What the owner may see decides what the payload holds. A base event
	// carries no fields, but its owner must still be able to read.
	t := tables.Table{WorkspaceID: w.WorkspaceID}
	if tgt.table != nil {
		t = *tgt.table
	}
	fields, err := s.payloadFields(ctx, w.CreatedBy, t, w.IncludePersonalData)
	if errors.Is(err, errOwnerGone) {
		return s.disable(ctx, tx, w, "The member who set up this webhook can no longer read the workspace.")
	}
	if errors.Is(err, errOwnerDemoted) {
		return s.disable(ctx, tx, w, "The member who set up this webhook can no longer manage webhooks.")
	}
	if err != nil {
		return err
	}

	var baseTables []map[string]any
	for _, c := range changes {
		if !contains(w.Events, c.event) {
			continue
		}
		if c.event == EventTableChanged && baseTables == nil {
			var err error
			if baseTables, err = s.tablesOf(ctx, tgt.baseID); err != nil {
				return err
			}
			if baseTables, err = s.visibleTables(ctx, w, tgt.baseID, baseTables); err != nil {
				return err
			}
		}
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		body, err := s.body(w, id, ev, tgt, c, fields, baseTables)
		if err != nil {
			return err
		}
		if err := s.addDelivery(ctx, tx, w.ID, id, c.event, c.orderKey, ev.ID, body); err != nil {
			return err
		}
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

// tablesOf lists the live tables of a base for a table.changed payload.
func (s *Service) tablesOf(ctx context.Context, baseID uuid.UUID) ([]map[string]any, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name FROM deskdb.tables
		WHERE base_id = $1 AND deleted_at IS NULL ORDER BY ordinal, created_at, id`, baseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id uuid.UUID
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"id": id, "name": name})
	}
	return out, rows.Err()
}

// body builds a delivery's JSON: the standard body, or the webhook's
// template filled in. Only fields are included.
func (s *Service) body(w stored, id uuid.UUID, ev collected, tgt target, c change, fields []tables.Field, baseTables []map[string]any) ([]byte, error) {
	var tableID *uuid.UUID
	if tgt.table != nil {
		tableID = &tgt.table.ID
	}
	occurred := ev.CreatedAt.UTC().Format(time.RFC3339Nano)
	var record map[string]any
	if c.recordID != nil {
		record = map[string]any{"id": *c.recordID}
		if c.record != nil {
			values, named := map[string]any{}, map[string]any{}
			for _, f := range fields {
				v, ok := c.record.Values[f.ID.String()]
				if !ok {
					continue
				}
				values[f.ID.String()] = v
				named[f.Name] = v
			}
			record["createdAt"] = c.record.CreatedAt
			record["updatedAt"] = c.record.UpdatedAt
			record["values"] = values
			record["fields"] = named
		}
	}

	if w.PayloadTemplate != "" {
		values := map[string]any{
			"id": id, "event": c.event, "webhookId": w.ID, "workspaceId": w.WorkspaceID,
			"baseId": tgt.baseID, "tableId": tableID, "occurredAt": occurred, "bulk": c.bulk,
		}
		if record != nil {
			values["record"] = record
			values["record.id"] = record["id"]
			values["record.createdAt"] = record["createdAt"]
			values["record.updatedAt"] = record["updatedAt"]
			if v, ok := record["values"].(map[string]any); ok {
				for _, f := range fields {
					values["fields."+f.ID.String()] = v[f.ID.String()]
				}
			}
		}
		return renderTemplate(w.PayloadTemplate, values)
	}

	doc := map[string]any{
		"id": id, "event": c.event, "webhookId": w.ID, "workspaceId": w.WorkspaceID,
		"baseId": tgt.baseID, "occurredAt": occurred,
	}
	if tableID != nil {
		doc["tableId"] = *tableID
	}
	switch c.event {
	case EventRecordCreated, EventRecordUpdated, EventRecordDeleted:
		if c.bulk {
			doc["bulk"] = true
		} else {
			doc["record"] = record
		}
	case EventFieldChanged:
		list := make([]map[string]any, 0, len(fields))
		for _, f := range fields {
			list = append(list, map[string]any{"id": f.ID, "name": f.Name, "type": f.Type})
		}
		doc["table"] = map[string]any{"id": tgt.table.ID, "name": tgt.table.Name, "fields": list}
	case EventViewChanged:
		doc["table"] = map[string]any{"id": tgt.table.ID, "name": tgt.table.Name}
	case EventTableChanged:
		doc["tables"] = baseTables
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// addDelivery stores a delivery and starts it, unless an earlier one about
// the same thing is still open: then it waits for that one. The webhook row
// is locked by the caller.
func (s *Service) addDelivery(ctx context.Context, tx pgx.Tx, webhookID, id uuid.UUID, event string, orderKey uuid.UUID, seq int64, body []byte) error {
	var open bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.webhook_deliveries
			WHERE webhook_id = $1 AND order_key = $2 AND status IN ('waiting', 'pending'))`,
		webhookID, orderKey).Scan(&open); err != nil {
		return err
	}
	status := "pending"
	if open {
		status = "waiting"
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO deskdb.webhook_deliveries (id, webhook_id, event, order_key, seq, body, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (webhook_id, seq, order_key) DO NOTHING`,
		id, webhookID, event, orderKey, seq, string(body), status)
	if err != nil {
		return fmt.Errorf("webhooks: add delivery: %w", err)
	}
	if tag.RowsAffected() == 0 || open {
		return nil
	}
	return s.start(ctx, tx, id, false)
}

// start enqueues the job that sends a delivery.
func (s *Service) start(ctx context.Context, tx pgx.Tx, deliveryID uuid.UUID, manual bool) error {
	jobID, err := s.deliverKind.Enqueue(ctx, tx, deliverArgs{DeliveryID: deliveryID, Manual: manual})
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE deskdb.webhook_deliveries SET job_id = $2 WHERE id = $1`, deliveryID, jobID)
	return err
}

// disable turns a webhook off with a reason, cancels what it still had to
// send, and tells its owner.
func (s *Service) disable(ctx context.Context, tx pgx.Tx, w stored, reason string) error {
	if _, err := tx.Exec(ctx, `
		UPDATE deskdb.webhooks SET enabled = false, disabled_reason = $2, disabled_at = now(), updated_at = now()
		WHERE id = $1 AND enabled`, w.ID, reason); err != nil {
		return fmt.Errorf("webhooks: disable: %w", err)
	}
	if err := cancelOpen(ctx, tx, w.ID); err != nil {
		return err
	}
	if err := s.audit(ctx, tx, auth.Actor{}, w, audit.WebhookDisable, map[string]any{"reason": reason}); err != nil {
		return err
	}
	return s.notifyDisabled(ctx, tx, w, reason)
}

// cancelOpen cancels a webhook's deliveries that have not gone out yet.
func cancelOpen(ctx context.Context, tx pgx.Tx, webhookID uuid.UUID) error {
	_, err := tx.Exec(ctx, `
		UPDATE deskdb.webhook_deliveries SET status = 'cancelled', finished_at = now()
		WHERE webhook_id = $1 AND status IN ('waiting', 'pending')`, webhookID)
	return err
}

// notifyDisabled emails the webhook's owner that it was turned off.
func (s *Service) notifyDisabled(ctx context.Context, tx pgx.Tx, w stored, reason string) error {
	if w.CreatedBy == nil || s.mail == nil {
		return nil
	}
	var email, name, baseName, locale string
	err := tx.QueryRow(ctx, `
		SELECT u.email, u.name, b.name, u.locale FROM deskdb.users u, deskdb.bases b
		WHERE u.id = $1 AND b.id = $2 AND u.disabled_at IS NULL`, *w.CreatedBy, w.BaseID).Scan(&email, &name, &baseName, &locale)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = s.mail.Send(ctx, tx, s.disabledMessage(email, name, baseName, locale, w, reason))
	if err != nil {
		// A bad address must not keep the webhook running.
		s.log.Warn("webhooks: could not send the notice that a webhook was disabled", "webhook", w.ID, "err", err)
	}
	return nil
}
