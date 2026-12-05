package alerts

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbound"
	"github.com/Delogon/deskdb/internal/secrets"
)

// The names of the sealed channel secrets, as stored in alert_secrets.
const (
	secretWebhook   = "webhook_secret"
	secretNtfy      = "ntfy_url"
	secretHeartbeat = "heartbeat_url"
)

// webhookSecretPrefix marks a signing secret, as DeskDB webhooks' do.
const webhookSecretPrefix = "whsec_"

func sealContext(name string) string { return "deskdb.alert_secrets/" + name }

type queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// state is the channel configuration as stored.
type state struct {
	emailEnabled bool
	webhookURL   string
	language     string
	has          map[string]bool // which sealed secrets exist
}

func (s *Store) state(ctx context.Context, q queryer) (state, error) {
	st := state{emailEnabled: true, language: "en", has: map[string]bool{}}
	err := q.QueryRow(ctx, `SELECT email_enabled, webhook_url, language FROM deskdb.alert_channels`).
		Scan(&st.emailEnabled, &st.webhookURL, &st.language)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return state{}, fmt.Errorf("alerts: read the channels: %w", err)
	}
	rows, err := q.Query(ctx, `SELECT name FROM deskdb.alert_secrets`)
	if err != nil {
		return state{}, fmt.Errorf("alerts: read the channel secrets: %w", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return state{}, fmt.Errorf("alerts: read the channel secrets: %w", err)
	}
	for _, n := range names {
		st.has[n] = true
	}
	return st, nil
}

// secret opens a stored channel secret; "" means there is none.
func (s *Store) secret(ctx context.Context, q queryer, name string) (string, error) {
	var sealed []byte
	err := q.QueryRow(ctx, `SELECT value FROM deskdb.alert_secrets WHERE name = $1`, name).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("alerts: read %s: %w", name, err)
	}
	plain, err := s.keyring.Open(sealed, sealContext(name))
	if err != nil {
		return "", fmt.Errorf("alerts: open %s: %w", name, err)
	}
	return string(plain), nil
}

// ChannelSettings is what the admin panel shows of the channels. No secret
// and no full URL ever leaves the server: the push and heartbeat URLs carry a
// topic or token, so only their host is shown.
type ChannelSettings struct {
	EmailEnabled     bool   `json:"emailEnabled" doc:"E-mail every active instance admin. On by default."`
	WebhookURL       string `json:"webhookUrl" doc:"The URL that receives signed JSON, or empty."`
	WebhookSecretSet bool   `json:"webhookSecretSet"`
	NtfySet          bool   `json:"ntfySet"`
	NtfyHost         string `json:"ntfyHost,omitempty" doc:"Where the push URL points, without the topic."`
	HeartbeatSet     bool   `json:"heartbeatSet"`
	HeartbeatHost    string `json:"heartbeatHost,omitempty"`
	Language         string `json:"language" enum:"en,de" doc:"The language of what the webhook and the push URL receive."`
	// CanStoreSecrets is false when the server has no secret key, so the
	// webhook secret and the URLs cannot be kept encrypted.
	CanStoreSecrets bool `json:"canStoreSecrets"`
	// CanCall is false when the server has no outbound client.
	CanCall bool `json:"canCall"`
}

// Channels returns the channel settings.
func (s *Store) Channels(ctx context.Context) (ChannelSettings, error) {
	st, err := s.state(ctx, s.pool)
	if err != nil {
		return ChannelSettings{}, err
	}
	out := ChannelSettings{
		EmailEnabled: st.emailEnabled, WebhookURL: st.webhookURL, WebhookSecretSet: st.has[secretWebhook],
		NtfySet: st.has[secretNtfy], HeartbeatSet: st.has[secretHeartbeat], Language: st.language,
		CanStoreSecrets: s.keyring.Version() != 0, CanCall: s.out != nil,
	}
	for name, host := range map[string]*string{secretNtfy: &out.NtfyHost, secretHeartbeat: &out.HeartbeatHost} {
		if !st.has[name] {
			continue
		}
		if raw, err := s.secret(ctx, s.pool, name); err == nil {
			*host = hostOf(raw)
		}
	}
	return out, nil
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// ChannelUpdate is a change to the channels. A nil pointer leaves the value
// as it is; an empty string removes it.
type ChannelUpdate struct {
	EmailEnabled bool    `json:"emailEnabled"`
	WebhookURL   string  `json:"webhookUrl" maxLength:"2000" doc:"Empty turns the webhook off."`
	NtfyURL      *string `json:"ntfyUrl,omitempty" maxLength:"2000" doc:"The ntfy topic URL, such as https://ntfy.sh/my-topic. Absent keeps the stored one; empty removes it."`
	HeartbeatURL *string `json:"heartbeatUrl,omitempty" maxLength:"2000" doc:"Pinged with GET after each successful backup and scorecard run. Absent keeps the stored one; empty removes it."`
	Language     string  `json:"language" enum:"en,de"`
	// RotateWebhookSecret makes a new signing secret. One is made anyway when
	// the webhook is turned on and has none.
	RotateWebhookSecret bool `json:"rotateWebhookSecret,omitempty"`
}

// ChannelResult is the new settings and, once, a newly made signing secret.
type ChannelResult struct {
	Settings ChannelSettings
	// WebhookSecret is the new signing secret. It is shown this once.
	WebhookSecret string
}

// validURL checks a channel URL: http or https, a host, a port the outbound
// client reaches, and an address it would let through.
func (s *Store) validURL(ctx context.Context, what, raw string, userinfo bool) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return kernel.Invalid("The " + what + " URL must start with http:// or https:// and name a host.")
	}
	if u.User != nil && !userinfo {
		return kernel.Invalid("The " + what + " URL cannot hold a user name or password.")
	}
	if p := u.Port(); p != "" && !outbound.PortAllowed(p) {
		return kernel.Invalid("The " + what + " URL uses a port this server does not call (80, 443 and 1024 up).")
	}
	if s.out != nil {
		if err := s.out.CheckHost(ctx, u.Hostname()); errors.Is(err, outbound.ErrBlocked) {
			return kernel.Invalid("The " + what + " URL points to a private or reserved address, which this server may not call.")
		}
	}
	return nil
}

// UpdateChannels changes the channel settings.
func (s *Store) UpdateChannels(ctx context.Context, userID uuid.UUID, in ChannelUpdate) (ChannelResult, error) {
	webhook := strings.TrimSpace(in.WebhookURL)
	if in.Language != "en" && in.Language != "de" {
		return ChannelResult{}, kernel.Invalid("The language must be en or de.")
	}
	if webhook != "" {
		if err := s.validURL(ctx, "webhook", webhook, false); err != nil {
			return ChannelResult{}, err
		}
	}
	urls := map[string]*string{secretNtfy: in.NtfyURL, secretHeartbeat: in.HeartbeatURL}
	label := map[string]string{secretNtfy: "push", secretHeartbeat: "heartbeat"}
	for name, v := range urls {
		if v == nil {
			continue
		}
		*v = strings.TrimSpace(*v)
		if *v != "" {
			if err := s.validURL(ctx, label[name], *v, true); err != nil {
				return ChannelResult{}, err
			}
		}
	}
	if s.keyring.Version() == 0 {
		// Without a key nothing sealed can be kept: only e-mail, language and
		// removing things work.
		needsKey := webhook != "" || (in.NtfyURL != nil && *in.NtfyURL != "") || (in.HeartbeatURL != nil && *in.HeartbeatURL != "")
		if needsKey {
			return ChannelResult{}, kernel.Conflict("A webhook, push or heartbeat URL can only be stored with a secret key on the server: set DESKDB_SECRET_KEY.")
		}
	}

	var result ChannelResult
	var changed []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		changed = changed[:0]
		before, err := s.state(ctx, tx)
		if err != nil {
			return err
		}
		if before.emailEnabled != in.EmailEnabled {
			changed = append(changed, "email")
		}
		if before.language != in.Language {
			changed = append(changed, "language")
		}
		if before.webhookURL != webhook {
			changed = append(changed, "webhook")
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.alert_channels (singleton, email_enabled, webhook_url, language, updated_by)
			VALUES (true, $1, $2, $3, $4)
			ON CONFLICT (singleton) DO UPDATE
			SET email_enabled = $1, webhook_url = $2, language = $3, updated_by = $4, updated_at = now()`,
			in.EmailEnabled, webhook, in.Language, userID); err != nil {
			return fmt.Errorf("alerts: store the channels: %w", err)
		}

		switch {
		case webhook == "":
			if before.has[secretWebhook] {
				if err := s.dropSecret(ctx, tx, secretWebhook); err != nil {
					return err
				}
			}
		case !before.has[secretWebhook] || in.RotateWebhookSecret:
			secret := newWebhookSecret()
			if err := s.putSecret(ctx, tx, secretWebhook, secret, userID); err != nil {
				return err
			}
			result.WebhookSecret = secret
			changed = append(changed, "webhookSecret")
		}
		for _, name := range []string{secretNtfy, secretHeartbeat} {
			v := urls[name]
			if v == nil {
				continue
			}
			label := map[string]string{secretNtfy: "ntfy", secretHeartbeat: "heartbeat"}[name]
			if *v == "" {
				if before.has[name] {
					if err := s.dropSecret(ctx, tx, name); err != nil {
						return err
					}
					changed = append(changed, label)
				}
				continue
			}
			if err := s.putSecret(ctx, tx, name, *v, userID); err != nil {
				return err
			}
			changed = append(changed, label)
		}
		id := userID
		slices.Sort(changed)
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &id, Action: audit.AdminAlertChannelsUpdate, ObjectType: "setting", ObjectID: "alerts.channels",
			Details: map[string]any{"changed": slices.Clone(changed)},
		})
	})
	if err != nil {
		return ChannelResult{}, err
	}
	if result.Settings, err = s.Channels(ctx); err != nil {
		return ChannelResult{}, err
	}
	return result, nil
}

func (s *Store) putSecret(ctx context.Context, tx pgx.Tx, name, value string, userID uuid.UUID) error {
	sealed, err := s.keyring.Seal([]byte(value), sealContext(name))
	if err != nil {
		if errors.Is(err, secrets.ErrNoKey) {
			return kernel.Conflict("This can only be stored with a secret key on the server: set DESKDB_SECRET_KEY.")
		}
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO deskdb.alert_secrets (name, value, updated_by) VALUES ($1, $2, $3)
		ON CONFLICT (name) DO UPDATE SET value = $2, updated_by = $3, updated_at = now()`, name, sealed, userID)
	if err != nil {
		return fmt.Errorf("alerts: store %s: %w", name, err)
	}
	return nil
}

func (s *Store) dropSecret(ctx context.Context, tx pgx.Tx, name string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM deskdb.alert_secrets WHERE name = $1`, name); err != nil {
		return fmt.Errorf("alerts: remove %s: %w", name, err)
	}
	return nil
}

// newWebhookSecret returns a signing secret like those of DeskDB webhooks.
func newWebhookSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read never fails.
	return webhookSecretPrefix + base64.RawURLEncoding.EncodeToString(b)
}
