// Package webhooks sends the changes of a base to other servers.
//
// The path of a change:
//
//  1. The change commits with its outbox event. The relay hands the event to
//     Collect, which copies it to deskdb.webhook_events when its workspace has
//     an enabled webhook, and enqueues a fanout job.
//  2. The fanout job works through those events one at a time, in the order
//     they happened, and adds a delivery per webhook and per record. It reads
//     the records then, and leaves out what the webhook's owner may not see
//     (payloadFields).
//  3. A delivery job signs the body and sends it through the outbound guard,
//     and retries with backoff. Deliveries about the same record (or table,
//     or base) wait for each other, so a receiver sees them in order.
//
// docs/WEBHOOKS.md is the receiver's side of this.
package webhooks

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/bases"
	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/outbound"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/tables"
)

// The events a webhook can send.
const (
	EventRecordCreated = "record.created"
	EventRecordUpdated = "record.updated"
	EventRecordDeleted = "record.deleted"
	EventTableChanged  = "table.changed"
	EventFieldChanged  = "field.changed"
	EventViewChanged   = "view.changed"
)

// Events lists every event, in the order the web app shows them.
var Events = []string{
	EventRecordCreated, EventRecordUpdated, EventRecordDeleted,
	EventTableChanged, EventFieldChanged, EventViewChanged,
}

// Limits.
const (
	// maxWebhooksPerBase keeps a base from fanning one change out without end.
	maxWebhooksPerBase = 20
	// DisableAfter is how many deliveries in a row may fail for good before
	// the webhook is turned off.
	DisableAfter = 5
	// responseLimit bounds the part of a response the log keeps.
	responseLimit = 2048
	// keepDeliveries is how long the log keeps finished deliveries.
	keepDeliveries = 30 * 24 * time.Hour
)

// Options configures a Service.
type Options struct {
	Pool     *pgxpool.Pool
	Authz    *authz.Service
	Bases    *bases.Service
	Tables   *tables.Service
	Records  *records.Service
	Jobs     *jobs.Queue
	Mail     *mail.Service
	Outbound *outbound.Client
	// Secrets seals the signing secrets. Without it webhooks cannot be made.
	Secrets *secrets.Keyring
	Log     *slog.Logger
	// Retry overrides the delivery retry schedule, for tests.
	Retry jobs.KindOptions
}

// Service manages webhooks and delivers their events.
type Service struct {
	pool     *pgxpool.Pool
	authz    *authz.Service
	bases    *bases.Service
	tables   *tables.Service
	records  *records.Service
	mail     *mail.Service
	outbound *outbound.Client
	secrets  *secrets.Keyring
	log      *slog.Logger

	fanoutKind  jobs.Kind[fanoutArgs]
	deliverKind jobs.Kind[deliverArgs]
	now         func() time.Time
}

// New creates the service and registers its jobs on the queue.
func New(opts Options) (*Service, error) {
	s := &Service{
		pool: opts.Pool, authz: opts.Authz, bases: opts.Bases, tables: opts.Tables,
		records: opts.Records, mail: opts.Mail, outbound: opts.Outbound, secrets: opts.Secrets,
		log: opts.Log, now: time.Now,
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	s.fanoutKind = jobs.Register(opts.Jobs, "webhooks.fanout", jobs.KindOptions{MaxAttempts: 20, Backoff: 5 * time.Second, MaxBackoff: 5 * time.Minute}, s.fanout)
	retry := opts.Retry
	if retry.MaxAttempts == 0 {
		// About four hours: 30 s doubling to 2 h, ten attempts.
		retry = jobs.KindOptions{MaxAttempts: 10, Backoff: 30 * time.Second, MaxBackoff: 2 * time.Hour}
	}
	if retry.Timeout == 0 {
		retry.Timeout = 2 * time.Minute
	}
	s.deliverKind = jobs.Register(opts.Jobs, "webhooks.deliver", retry, s.deliver)
	sweep := jobs.Register(opts.Jobs, "webhooks.sweep", jobs.KindOptions{MaxAttempts: 3, ReadOnly: jobs.ReadOnlyKeep}, s.sweep)
	if err := sweep.Every("webhooks-sweep", "@every 15m", sweepArgs{}); err != nil {
		return nil, err
	}
	return s, nil
}

// stored is a webhook row.
type stored struct {
	api.Webhook
	WorkspaceID uuid.UUID
	Secret      []byte
	// PreviousSecret is the secret before the last rotation, still used to
	// sign until PreviousUntil so receivers have time to switch.
	PreviousSecret []byte
	PreviousUntil  *time.Time
}

const webhookColumns = `id, workspace_id, base_id, table_id, name, url, events, enabled,
	COALESCE(payload_template, ''), secret, secret_hint, created_by, consecutive_failures,
	disabled_reason, disabled_at, created_at, updated_at,
	previous_secret, previous_secret_until, include_personal_data`

func scanWebhook(row pgx.Row) (stored, error) {
	var w stored
	err := row.Scan(&w.ID, &w.WorkspaceID, &w.BaseID, &w.TableID, &w.Name, &w.URL, &w.Events, &w.Enabled,
		&w.PayloadTemplate, &w.Secret, &w.SecretHint, &w.CreatedBy, &w.ConsecutiveFailures,
		&w.DisabledReason, &w.DisabledAt, &w.CreatedAt, &w.UpdatedAt, &w.PreviousSecret, &w.PreviousUntil, &w.IncludePersonalData)
	if errors.Is(err, pgx.ErrNoRows) {
		return stored{}, kernel.NotFound("webhook")
	}
	if err != nil {
		return stored{}, fmt.Errorf("webhooks: read: %w", err)
	}
	if w.Events == nil {
		w.Events = []string{}
	}
	return w, nil
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func loadWebhook(ctx context.Context, q querier, id uuid.UUID, lock bool) (stored, error) {
	sql := `SELECT ` + webhookColumns + ` FROM deskdb.webhooks WHERE id = $1`
	if lock {
		sql += ` FOR UPDATE`
	}
	return scanWebhook(q.QueryRow(ctx, sql, id))
}

// authorized loads a webhook for an actor who may manage it. A webhook of a
// workspace the actor is not in is not found.
func (s *Service) authorized(ctx context.Context, q querier, actor auth.Actor, id uuid.UUID, lock bool) (stored, error) {
	w, err := loadWebhook(ctx, q, id, lock)
	if err != nil {
		return stored{}, err
	}
	if err := s.authz.CheckIn(ctx, actor.UserID, w.WorkspaceID, w.BaseID, authz.ActionWebhooksManage); err != nil {
		if kernel.AsNotFound(err) {
			return stored{}, kernel.NotFound("webhook")
		}
		return stored{}, err
	}
	return w, nil
}

// List returns the webhooks of a base.
func (s *Service) List(ctx context.Context, actor auth.Actor, baseID uuid.UUID) ([]api.Webhook, error) {
	base, err := s.bases.Load(ctx, baseID)
	if err != nil {
		return nil, err
	}
	if err := s.authz.CheckIn(ctx, actor.UserID, base.WorkspaceID, base.ID, authz.ActionWebhooksManage); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+webhookColumns+` FROM deskdb.webhooks WHERE base_id = $1 ORDER BY created_at, id`, baseID)
	if err != nil {
		return nil, fmt.Errorf("webhooks: list: %w", err)
	}
	defer rows.Close()
	out := []api.Webhook{}
	for rows.Next() {
		w, err := scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w.Webhook)
	}
	return out, rows.Err()
}

// Get returns one webhook.
func (s *Service) Get(ctx context.Context, actor auth.Actor, id uuid.UUID) (api.Webhook, error) {
	w, err := s.authorized(ctx, s.pool, actor, id, false)
	return w.Webhook, err
}

// settings are a webhook's editable settings, checked together.
type settings struct {
	name     string
	url      string
	events   []string
	tableID  *uuid.UUID
	template string
	// includePersonal lets payloads carry personal fields (M6-A19).
	includePersonal bool
	// keepURL skips checking an unchanged URL, so a webhook whose host is
	// unreachable today can still be turned off or edited.
	keepURL bool
}

// check validates settings for a webhook of base owned by owner.
func (s *Service) check(ctx context.Context, base api.Base, owner uuid.UUID, in *settings) error {
	in.name = strings.TrimSpace(in.name)
	if in.name == "" {
		return kernel.Invalid("Give the webhook a name.")
	}
	if !in.keepURL {
		if err := s.checkURL(ctx, in.url); err != nil {
			return err
		}
	}
	if len(in.events) == 0 {
		return kernel.Invalid("Choose at least one event.")
	}
	seen := map[string]bool{}
	for _, e := range in.events {
		if !slices.Contains(Events, e) {
			return kernel.Invalid(fmt.Sprintf("%q is not an event a webhook can send.", e))
		}
		seen[e] = true
	}
	in.events = in.events[:0]
	for _, e := range Events {
		if seen[e] {
			in.events = append(in.events, e)
		}
	}

	// Personal data (M6-A19): a webhook that carries it, or whose template
	// reads it, is for people who may see it.
	if in.includePersonal {
		m, err := s.authz.MembershipIn(ctx, owner, base.WorkspaceID, base.ID)
		if err != nil {
			return err
		}
		if !authz.SeesPersonal(ctx, m) {
			return kernel.Forbidden("You may not see personal data, so you cannot let this webhook send it.")
		}
	}
	fields := map[uuid.UUID]bool{}
	var hiddenPersonal []uuid.UUID
	if in.tableID != nil {
		t, err := s.tables.Load(ctx, *in.tableID)
		if kernel.AsNotFound(err) || (err == nil && t.BaseID != base.ID) {
			return kernel.Invalid("The table is not part of this base.")
		}
		if err != nil {
			return err
		}
		visible, err := s.payloadFields(ctx, &owner, t, in.includePersonal)
		if err != nil {
			return err
		}
		for _, f := range visible {
			fields[f.ID] = true
		}
		for _, f := range t.Fields {
			if !fields[f.ID] {
				hiddenPersonal = append(hiddenPersonal, f.ID)
			}
		}
	}
	if err := validateTemplate(in.template, fields, in.tableID != nil); err != nil {
		// Say it plainly when the template asks for personal data the
		// webhook may not carry, instead of calling the field unknown.
		for _, id := range hiddenPersonal {
			if strings.Contains(in.template, id.String()) && s.isPersonalField(ctx, id) {
				return kernel.Forbidden("The payload template reads personal data. Turn on \"include personal data\", which needs the permission to see it.")
			}
		}
		return err
	}
	return nil
}

// isPersonalField reports whether the field is marked as personal data.
func (s *Service) isPersonalField(ctx context.Context, id uuid.UUID) bool {
	var personal bool
	_ = s.pool.QueryRow(ctx, `SELECT personal_data FROM deskdb.fields WHERE id = $1`, id).Scan(&personal)
	return personal
}

// checkURL accepts an http or https URL whose host the outbound guard may
// reach now. Deliveries check again, because a name can change its address.
func (s *Service) checkURL(ctx context.Context, raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Opaque != "" {
		return kernel.Invalid("Enter a URL that starts with https:// or http://.")
	}
	if u.User != nil {
		return kernel.Invalid("The URL must not contain a user name or password.")
	}
	if u.Fragment != "" {
		return kernel.Invalid("The URL must not contain a fragment (#).")
	}
	if err := s.outbound.CheckHost(ctx, u.Hostname()); err != nil {
		if errors.Is(err, outbound.ErrBlocked) {
			return kernel.Invalid("This server may not send requests to " + u.Hostname() + ": it is a private or reserved address.")
		}
		return kernel.Invalid("The host " + u.Hostname() + " could not be found.")
	}
	return nil
}

// Create makes a webhook and returns it with its signing secret, which is not
// shown again.
func (s *Service) Create(ctx context.Context, actor auth.Actor, baseID uuid.UUID, in api.WebhookCreate) (api.WebhookSecret, error) {
	base, err := s.bases.Load(ctx, baseID)
	if err != nil {
		return api.WebhookSecret{}, err
	}
	if err := s.authz.CheckIn(ctx, actor.UserID, base.WorkspaceID, base.ID, authz.ActionWebhooksManage); err != nil {
		return api.WebhookSecret{}, err
	}
	set := settings{name: in.Name, url: strings.TrimSpace(in.URL), events: slices.Clone(in.Events), tableID: in.TableID, template: in.PayloadTemplate, includePersonal: in.IncludePersonalData}
	if err := s.check(ctx, base, actor.UserID, &set); err != nil {
		return api.WebhookSecret{}, err
	}
	if s.secrets == nil {
		return api.WebhookSecret{}, kernel.Conflict("Webhooks need a secret key on the server to keep their signing secrets: set DESKDB_SECRET_KEY.")
	}
	enabled := in.Enabled == nil || *in.Enabled
	id, err := uuid.NewV7()
	if err != nil {
		return api.WebhookSecret{}, err
	}
	secret, err := NewSigningSecret()
	if err != nil {
		return api.WebhookSecret{}, err
	}
	sealed, err := s.secrets.Seal([]byte(secret), secretContext(id))
	if err != nil {
		return api.WebhookSecret{}, err
	}

	var out stored
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Lock the base's webhooks so two creations cannot pass the limit.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 49))`, baseID.String()); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM deskdb.webhooks WHERE base_id = $1`, baseID).Scan(&n); err != nil {
			return err
		}
		if n >= maxWebhooksPerBase {
			return kernel.Conflict(fmt.Sprintf("A base can have at most %d webhooks.", maxWebhooksPerBase))
		}
		out, err = scanWebhook(tx.QueryRow(ctx, `
			INSERT INTO deskdb.webhooks
				(id, workspace_id, base_id, table_id, name, url, events, enabled, payload_template, secret, secret_hint, created_by,
				 include_personal_data)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULLIF($9, ''), $10, $11, $12, $13)
			RETURNING `+webhookColumns,
			id, base.WorkspaceID, baseID, set.tableID, set.name, set.url, set.events, enabled, set.template,
			sealed, hint(secret), actor.UserID, set.includePersonal))
		if err != nil {
			return err
		}
		if err := s.audit(ctx, tx, actor, out, audit.WebhookCreate, map[string]any{
			"name": out.Name, "host": hostOf(out.URL), "events": out.Events, "enabled": out.Enabled,
		}); err != nil {
			return err
		}
		if !set.includePersonal {
			return nil
		}
		return s.audit(ctx, tx, actor, out, audit.PersonalPayloadSet, map[string]any{"include": true})
	})
	if err != nil {
		return api.WebhookSecret{}, err
	}
	return api.WebhookSecret{Webhook: out.Webhook, Secret: secret}, nil
}

// Update changes a webhook's settings.
func (s *Service) Update(ctx context.Context, actor auth.Actor, id uuid.UUID, in api.WebhookUpdate) (api.Webhook, error) {
	var out stored
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		w, err := s.authorized(ctx, tx, actor, id, true)
		if err != nil {
			return err
		}
		set := settings{name: w.Name, url: w.URL, events: slices.Clone(w.Events), tableID: w.TableID, template: w.PayloadTemplate,
			includePersonal: w.IncludePersonalData}
		changed := map[string]any{}
		if in.Name != nil {
			set.name = *in.Name
			changed["name"] = strings.TrimSpace(*in.Name)
		}
		urlChanged := false
		if in.URL != nil {
			set.url = strings.TrimSpace(*in.URL)
			urlChanged = set.url != w.URL
			changed["host"] = hostOf(set.url)
		}
		if in.Events != nil {
			set.events = slices.Clone(*in.Events)
			changed["events"] = set.events
		}
		if in.ClearTable {
			set.tableID = nil
			changed["tableId"] = nil
		} else if in.TableID != nil {
			set.tableID = in.TableID
			changed["tableId"] = in.TableID
		}
		if in.PayloadTemplate != nil {
			set.template = *in.PayloadTemplate
			changed["payloadTemplate"] = true
		}
		if in.IncludePersonalData != nil {
			set.includePersonal = *in.IncludePersonalData
		}
		set.keepURL = !urlChanged
		base, err := s.bases.Load(ctx, w.BaseID)
		if err != nil {
			return err
		}
		// The template and the table are checked against what the actor may
		// see, and the actor becomes the owner whose access the payloads
		// follow, so nobody can widen a webhook beyond their own access.
		if err := s.check(ctx, base, actor.UserID, &set); err != nil {
			return err
		}
		if !urlChanged {
			delete(changed, "host")
		}
		enabled := w.Enabled
		if in.Enabled != nil {
			enabled = *in.Enabled
			changed["enabled"] = enabled
		}
		out, err = scanWebhook(tx.QueryRow(ctx, `
			UPDATE deskdb.webhooks SET
				name = $2, url = $3, events = $4, table_id = $5, payload_template = NULLIF($6, ''),
				enabled = $7, created_by = $8, updated_at = now(), include_personal_data = $9,
				consecutive_failures = CASE WHEN $7 AND NOT enabled THEN 0 ELSE consecutive_failures END,
				disabled_reason = CASE WHEN $7 THEN '' ELSE disabled_reason END,
				disabled_at = CASE WHEN $7 THEN NULL WHEN enabled THEN now() ELSE disabled_at END
			WHERE id = $1
			RETURNING `+webhookColumns,
			id, set.name, set.url, set.events, set.tableID, set.template, enabled, actor.UserID, set.includePersonal))
		if err != nil {
			return err
		}
		if w.Enabled && !enabled {
			if err := cancelOpen(ctx, tx, id); err != nil {
				return err
			}
		}
		if err := s.audit(ctx, tx, actor, out, audit.WebhookUpdate, changed); err != nil {
			return err
		}
		if set.includePersonal == w.IncludePersonalData {
			return nil
		}
		return s.audit(ctx, tx, actor, out, audit.PersonalPayloadSet, map[string]any{"include": set.includePersonal})
	})
	return out.Webhook, err
}

// Delete removes a webhook and its delivery log.
func (s *Service) Delete(ctx context.Context, actor auth.Actor, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		w, err := s.authorized(ctx, tx, actor, id, true)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.webhooks WHERE id = $1`, id); err != nil {
			return fmt.Errorf("webhooks: delete: %w", err)
		}
		return s.audit(ctx, tx, actor, w, audit.WebhookDelete, map[string]any{"name": w.Name, "host": hostOf(w.URL)})
	})
}

// secretGrace is how long deliveries are also signed with the secret a
// rotation replaced, so a receiver can switch without failing in between.
const secretGrace = 24 * time.Hour

// RotateSecret replaces a webhook's signing secret at once and returns the
// new one, which is not shown again. For secretGrace, deliveries are signed
// with the old secret as well (two signatures in the header).
func (s *Service) RotateSecret(ctx context.Context, actor auth.Actor, id uuid.UUID) (api.WebhookSecret, error) {
	if s.secrets == nil {
		return api.WebhookSecret{}, kernel.Conflict("Webhooks need a secret key on the server to keep their signing secrets: set DESKDB_SECRET_KEY.")
	}
	secret, err := NewSigningSecret()
	if err != nil {
		return api.WebhookSecret{}, err
	}
	var out stored
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		w, err := s.authorized(ctx, tx, actor, id, true)
		if err != nil {
			return err
		}
		sealed, err := s.secrets.Seal([]byte(secret), secretContext(id))
		if err != nil {
			return err
		}
		out, err = scanWebhook(tx.QueryRow(ctx, `
			UPDATE deskdb.webhooks SET previous_secret = secret,
				previous_secret_until = now() + $4 * interval '1 second',
				secret = $2, secret_hint = $3, updated_at = now()
			WHERE id = $1 RETURNING `+webhookColumns, id, sealed, hint(secret), int64(secretGrace/time.Second)))
		if err != nil {
			return err
		}
		return s.audit(ctx, tx, actor, w, audit.WebhookSecretRotate, nil)
	})
	if err != nil {
		return api.WebhookSecret{}, err
	}
	return api.WebhookSecret{Webhook: out.Webhook, Secret: secret}, nil
}

func secretContext(id uuid.UUID) string { return "webhook:" + id.String() + ":secret" }

// openSecret unseals a webhook's signing secret.
func (s *Service) openSecret(w stored) (string, error) {
	plain, err := s.secrets.Open(w.Secret, secretContext(w.ID))
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// audit records a change to a webhook made by actor; a zero actor is the
// server itself.
func (s *Service) audit(ctx context.Context, tx pgx.Tx, actor auth.Actor, w stored, action audit.Action, details map[string]any) error {
	var actorID *uuid.UUID
	if actor.UserID != uuid.Nil {
		actorID = &actor.UserID
	}
	if details == nil {
		details = map[string]any{}
	}
	details["baseId"] = w.BaseID
	return audit.Record(ctx, tx, audit.Entry{
		WorkspaceID: &w.WorkspaceID, ActorID: actorID, Action: action,
		ObjectType: "webhook", ObjectID: w.ID.String(),
		IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx), Details: details,
	})
}

// hostOf names the host of a URL for the audit log, which keeps no paths or
// queries because they may hold tokens.
func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}
