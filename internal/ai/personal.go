package ai

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/notifications"
	"github.com/Delogon/deskdb/internal/outbox"
)

// newRedactor returns the redactor of one call. Values a feature declared
// with KeepValues (flagged fields, in a workspace that allows personal data
// for the provider) are left alone.
func (c *Client) newRedactor() *Redactor {
	r := NewRedactor()
	if c.personalAllowed {
		r.Keep(c.keep...)
	}
	return r
}

// KeepValues names values of personal fields that the call sends and that
// redaction must not touch. It has an effect only when the workspace allows
// personal data for the AI provider; everything else in the call is redacted
// as before. It returns a copy.
func (c *Client) KeepValues(values ...string) *Client {
	d := *c
	d.keep = append(append([]string(nil), c.keep...), values...)
	return &d
}

// PersonalOf returns those of fieldIDs that are personal data, so that a
// feature can tell which of the values it draws are flagged.
func (c *Client) PersonalOf(ctx context.Context, fieldIDs []uuid.UUID) ([]uuid.UUID, error) {
	return c.svc.personalFields().Personal(ctx, fieldIDs)
}

// PersonalAllowed reports whether the workspace lets personal data go to the
// provider (for people who may see it).
func (c *Client) PersonalAllowed() bool { return c.personalAllowed }

// OwnerNotifier tells a user about something in the inbox. notifications.Service
// implements it.
type OwnerNotifier interface {
	Notify(ctx context.Context, tx pgx.Tx, n notifications.Notification) (uuid.UUID, error)
}

// SetNotifier sets who tells the owners of a workspace that personal data for
// the provider went off. Nil: nobody is told (the audit entry is still made).
func (s *Service) SetNotifier(n OwnerNotifier) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notifier = n
}

func (s *Service) ownerNotifier() OwnerNotifier {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notifier
}

// providerChanged reports whether an endpoint change moves requests to
// another provider: another scheme, host or port, or none at all. A new model
// or key for the same endpoint is the same provider.
func providerChanged(before, after string) bool {
	return hostPortOf(before) != hostPortOf(after)
}

// switchOffPersonal ends "Personal data may be sent to the AI provider" in
// every workspace that has it on. The owner's reason (a local model, a legal
// basis) was for the provider they knew, so a new one starts from off. Each
// workspace gets an audit entry, and its owners a notification.
func (s *Service) switchOffPersonal(ctx context.Context, actor auth.Actor, newEndpoint string) error {
	host := hostOf(newEndpoint)
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			UPDATE deskdb.workspaces SET ai_personal_data = false, updated_at = now()
			WHERE ai_personal_data RETURNING id, name`)
		if err != nil {
			return fmt.Errorf("ai: switch off personal data: %w", err)
		}
		type ws struct {
			id   uuid.UUID
			name string
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ws, error) {
			var w ws
			return w, r.Scan(&w.id, &w.name)
		})
		if err != nil {
			return fmt.Errorf("ai: switch off personal data: %w", err)
		}
		notifier := s.ownerNotifier()
		for _, w := range list {
			id := w.id
			if err := audit.Record(ctx, tx, audit.Entry{
				WorkspaceID: &id, ActorID: &actor.UserID, Action: audit.WorkspaceAIPersonalUpdate,
				ObjectType: "workspace", ObjectID: id.String(), IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
				Details: map[string]any{"enabled": false, "host": host, "reason": "provider_changed"},
			}); err != nil {
				return err
			}
			if err := outbox.Add(ctx, tx, outbox.Event{
				WorkspaceID: id, Topic: outbox.TopicWorkspace, Key: id, Name: outbox.EventWorkspaceChanged,
			}); err != nil {
				return err
			}
			if notifier == nil {
				continue
			}
			orows, err := tx.Query(ctx, `
				SELECT user_id FROM deskdb.memberships WHERE workspace_id = $1 AND role = 'owner'`, id)
			if err != nil {
				return fmt.Errorf("ai: list owners: %w", err)
			}
			owners, err := pgx.CollectRows(orows, pgx.RowTo[uuid.UUID])
			if err != nil {
				return fmt.Errorf("ai: list owners: %w", err)
			}
			for _, owner := range owners {
				if _, err := notifier.Notify(ctx, tx, notifications.Notification{
					Recipient: owner, Kind: notifications.KindAIPersonalOff, Actor: actor.UserID,
					Target:  notifications.Target{WorkspaceID: id},
					Title:   w.name,
					Excerpt: "The AI provider of this instance changed (" + host + "). Personal data is no longer sent to it. An owner can allow it again in the workspace's AI settings.",
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// checkPersonalSwitch validates a request to change "Personal data may be
// sent to the AI provider". It returns the new state, or nil when the request
// leaves it alone. Switching on needs a provider, and the owner's
// confirmation of its host, so that the choice is made for a provider they
// were shown.
func (s *Service) checkPersonalSwitch(ctx context.Context, in WorkspaceAIUpdate) (*bool, error) {
	if in.PersonalData == nil {
		return nil, nil
	}
	if !*in.PersonalData {
		return in.PersonalData, nil
	}
	c, err := s.config(ctx)
	if err != nil {
		return nil, err
	}
	host := hostOf(c.Endpoint)
	if host == "" || c.Model == "" {
		return nil, kernel.Conflict("There is no AI provider yet: an admin sets one up first.")
	}
	if !strings.EqualFold(strings.TrimSpace(in.PersonalDataHost), host) {
		return nil, kernel.Invalid("Confirm the provider's host (" + host + ") to allow personal data to be sent to it.")
	}
	return in.PersonalData, nil
}

// setPersonal stores the switch and records it.
func (s *Service) setPersonal(ctx context.Context, tx pgx.Tx, actor auth.Actor, id uuid.UUID, on bool, host string) error {
	if _, err := tx.Exec(ctx, `UPDATE deskdb.workspaces SET ai_personal_data = $2 WHERE id = $1`, id, on); err != nil {
		return fmt.Errorf("ai: update personal data: %w", err)
	}
	details := map[string]any{"enabled": on}
	if c, err := s.config(ctx); err == nil && c.Endpoint != "" {
		details["host"] = hostOf(c.Endpoint)
		if local, err := s.hostPrivate(ctx, hostOf(c.Endpoint)); err == nil {
			details["local"] = local
		}
	} else if host != "" {
		details["host"] = strings.ToLower(host)
	}
	return audit.Record(ctx, tx, audit.Entry{
		WorkspaceID: &id, ActorID: &actor.UserID, Action: audit.WorkspaceAIPersonalUpdate,
		ObjectType: "workspace", ObjectID: id.String(), IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
		Details: details,
	})
}
