package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/outbound"
	"github.com/Delogon/deskdb/internal/webhooks"
)

// MailTemplate is the e-mail every alert is sent with.
const MailTemplate = "instance_alert"

// userAgent names the server to receivers.
const userAgent = "deskdb-alerts/1"

// EventName is the event a webhook receiver sees in the Deskdb-Event header
// and in the body.
const (
	EventName     = "instance.alert"
	EventTestName = "instance.alert.test"
)

// notify sends the alert to every channel that has not heard of its key
// today. The claim, the mails and the jobs share the caller's transaction, so
// a failure leaves nothing half-claimed.
func (s *Store) notify(ctx context.Context, tx pgx.Tx, a Alert) error {
	st, err := s.state(ctx, tx)
	if err != nil {
		return err
	}
	day := s.day()
	if st.emailEnabled && s.mail != nil {
		ok, err := s.claim(ctx, tx, a, ChannelEmail, day)
		if err != nil {
			return err
		}
		if ok {
			if err := s.mailAdmins(ctx, tx, a); err != nil {
				return err
			}
		}
	}
	return s.notifyPush(ctx, tx, a, st)
}

// notifyPush queues the webhook and push notifications of an alert.
func (s *Store) notifyPush(ctx context.Context, tx pgx.Tx, a Alert, st state) error {
	day := s.day()
	// A channel whose secret cannot be opened or whose client is missing is
	// not claimed, so it is tried again at the next Raise.
	pushes := map[string]bool{
		ChannelWebhook: s.out != nil && st.webhookURL != "" && st.has[secretWebhook],
		ChannelNtfy:    s.out != nil && st.has[secretNtfy],
	}
	for _, channel := range []string{ChannelWebhook, ChannelNtfy} {
		if !pushes[channel] {
			continue
		}
		ok, err := s.claim(ctx, tx, a, channel, day)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if _, err := s.deliver.Enqueue(ctx, tx, deliverArgs{
			Channel: channel, AlertID: a.ID, Key: a.Key, Severity: a.Severity, Args: a.Args,
			FirstSeen: a.FirstSeenAt, Lang: st.language,
		}); err != nil {
			return fmt.Errorf("alerts: queue the %s notification: %w", channel, err)
		}
	}
	return nil
}

// claim records that the channel is notified of the key on the day. It
// returns false when that was already done: at most one notification per
// alert key, channel and day.
func (s *Store) claim(ctx context.Context, tx pgx.Tx, a Alert, channel string, day time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `
		INSERT INTO deskdb.alert_notifications (alert_id, key, channel, day) VALUES ($1, $2, $3, $4)
		ON CONFLICT (key, channel, day) DO NOTHING`, a.ID, a.Key, channel, day)
	if err != nil {
		return false, fmt.Errorf("alerts: claim %s for %s: %w", a.Key, channel, err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM deskdb.alert_notifications WHERE day < $1`, day.AddDate(0, 0, -7)); err != nil {
		return false, fmt.Errorf("alerts: prune the notification log: %w", err)
	}
	return true, nil
}

// mailAdmins queues one message per active instance admin, in the language
// each of them chose.
func (s *Store) mailAdmins(ctx context.Context, tx pgx.Tx, a Alert) error {
	type admin struct{ email, name, locale string }
	rows, err := tx.Query(ctx, `SELECT email, name, locale FROM deskdb.users WHERE is_admin AND disabled_at IS NULL ORDER BY created_at`)
	if err != nil {
		return fmt.Errorf("alerts: list admins: %w", err)
	}
	admins, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (admin, error) {
		var x admin
		return x, r.Scan(&x.email, &x.name, &x.locale)
	})
	if err != nil {
		return fmt.Errorf("alerts: list admins: %w", err)
	}
	for _, x := range admins {
		lang := mail.Lang(x.locale)
		m := Describe(a.Key, lang, a.Args)
		if _, err := s.mail.Send(ctx, tx, mail.Message{
			To: x.email, Template: MailTemplate, Lang: lang,
			Data: map[string]any{
				"Name": x.name, "Title": m.Title, "Lines": m.Lines, "Path": m.Path, "Severity": string(a.Severity),
			},
		}); err != nil {
			return err
		}
	}
	return nil
}

// deliverArgs is a webhook or push notification waiting to be sent.
type deliverArgs struct {
	Channel   string         `json:"channel"`
	AlertID   uuid.UUID      `json:"alertId"`
	Key       string         `json:"key"`
	Severity  Severity       `json:"severity"`
	Args      map[string]any `json:"args,omitempty"`
	FirstSeen time.Time      `json:"firstSeen"`
	Lang      string         `json:"lang"`
	Test      bool           `json:"test,omitempty"`
}

var errOff = errors.New("the channel is off")

func (s *Store) runDeliver(ctx context.Context, job jobs.Job[deliverArgs]) error {
	err := s.send(ctx, job.Args)
	var perm permanent
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errOff):
		return jobs.Skip("not sent: the channel was turned off")
	case errors.Is(err, outbound.ErrBlocked):
		return jobs.Permanent(errors.New("the address is private or reserved, which this server may not call"))
	case errors.As(err, &perm):
		return jobs.Permanent(err)
	}
	return err
}

type permanent struct{ error }

func (p permanent) Unwrap() error { return p.error }

// WebhookPayload is the JSON a webhook receives. docs/OPERATIONS.md documents
// it; the signature is the one of docs/WEBHOOKS.md.
type WebhookPayload struct {
	Event       string         `json:"event"`
	ID          uuid.UUID      `json:"id"`
	Key         string         `json:"key"`
	Severity    Severity       `json:"severity"`
	Title       string         `json:"title"`
	Message     string         `json:"message"`
	Args        map[string]any `json:"args"`
	FirstSeenAt time.Time      `json:"firstSeenAt"`
	URL         string         `json:"url,omitempty"`
	Test        bool           `json:"test,omitempty"`
}

func (s *Store) link(path string) string {
	if path == "" || s.origin == "" {
		return ""
	}
	return strings.TrimSuffix(s.origin, "/") + path
}

// send makes one attempt at a webhook or push notification.
func (s *Store) send(ctx context.Context, a deliverArgs) error {
	if s.out == nil {
		return errOff
	}
	st, err := s.state(ctx, s.pool)
	if err != nil {
		return err
	}
	msg := Describe(a.Key, a.Lang, a.Args)
	switch a.Channel {
	case ChannelWebhook:
		if st.webhookURL == "" || !st.has[secretWebhook] {
			return errOff
		}
		secret, err := s.secret(ctx, s.pool, secretWebhook)
		if err != nil {
			return permanent{err}
		}
		event := EventName
		if a.Test {
			event = EventTestName
		}
		args := a.Args
		if args == nil {
			args = map[string]any{}
		}
		body, err := json.Marshal(WebhookPayload{
			Event: event, ID: a.AlertID, Key: a.Key, Severity: a.Severity, Title: msg.Title, Message: msg.Body,
			Args: args, FirstSeenAt: a.FirstSeen, URL: s.link(msg.Path), Test: a.Test,
		})
		if err != nil {
			return permanent{err}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, st.webhookURL, bytes.NewReader(body))
		if err != nil {
			return permanent{errors.New("the webhook URL is not valid")}
		}
		ts := s.now().Unix()
		delivery := kernel.NewID().String()
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", userAgent)
		req.Header.Set(webhooks.HeaderDelivery, delivery)
		req.Header.Set(webhooks.HeaderIdempotency, delivery)
		req.Header.Set(webhooks.HeaderEvent, event)
		req.Header.Set(webhooks.HeaderTimestamp, strconv.FormatInt(ts, 10))
		req.Header.Set(webhooks.HeaderSignature, webhooks.Sign(secret, ts, body))
		return s.do(req)
	case ChannelNtfy:
		if !st.has[secretNtfy] {
			return errOff
		}
		target, err := s.secret(ctx, s.pool, secretNtfy)
		if err != nil {
			return permanent{err}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(msg.Body))
		if err != nil {
			return permanent{errors.New("the push URL is not valid")}
		}
		req.Header.Set("Content-Type", "text/plain; charset=utf-8")
		req.Header.Set("User-Agent", userAgent)
		req.Header.Set("Title", mime.QEncoding.Encode("utf-8", msg.Title))
		req.Header.Set("Priority", ntfyPriority(a.Severity))
		req.Header.Set("Tags", ntfyTags(a.Severity))
		if l := s.link(msg.Path); l != "" {
			req.Header.Set("Click", l)
		}
		return s.do(req)
	}
	return permanent{fmt.Errorf("unknown channel %q", a.Channel)}
}

func ntfyPriority(sev Severity) string {
	switch sev {
	case SeverityCritical:
		return "5"
	case SeverityWarning:
		return "4"
	}
	return "3"
}

func ntfyTags(sev Severity) string {
	switch sev {
	case SeverityCritical:
		return "rotating_light,deskdb"
	case SeverityWarning:
		return "warning,deskdb"
	}
	return "information_source,deskdb"
}

// do sends a request through the outbound client and turns the answer into an
// error: a 4xx other than 408 and 429 will not get better with a retry.
func (s *Store) do(req *http.Request) error {
	resp, err := s.out.Do(req)
	if err != nil {
		return unreached(err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	err = fmt.Errorf("the receiver answered %d", resp.StatusCode)
	if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusRequestTimeout && resp.StatusCode != http.StatusTooManyRequests {
		return permanent{err}
	}
	return err
}

// unreached is the error of a call that got no answer. It names the failure
// without the URL, which can hold a token. An address the client refuses is
// returned as it is.
func unreached(err error) error {
	reason, _ := outbound.Describe(err)
	switch reason {
	case outbound.ReasonBlocked, outbound.ReasonSelf:
		return err
	case outbound.ReasonTimeout:
		return fmt.Errorf("the receiver could not be reached (timed out)")
	case outbound.ReasonCancelled:
		return fmt.Errorf("the receiver could not be reached (cancelled)")
	}
	return fmt.Errorf("the receiver could not be reached (connection failed)")
}

// Heartbeat pings the heartbeat URL with GET, if one is set. A failure is
// logged and ignored.
func (s *Store) Heartbeat(ctx context.Context) {
	if s == nil || s.out == nil {
		return
	}
	if err := s.ping(ctx); err != nil && !errors.Is(err, errOff) {
		s.log.Warn("alerts: the heartbeat ping failed", "err", err)
	}
}

func (s *Store) ping(ctx context.Context) error {
	if s.out == nil {
		return errOff
	}
	target, err := s.secret(ctx, s.pool, secretHeartbeat)
	if err != nil {
		return err
	}
	if target == "" {
		return errOff
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return errors.New("the heartbeat URL is not valid")
	}
	req.Header.Set("User-Agent", userAgent)
	return s.do(req)
}

// ChannelTestResult is what came of one channel's test.
type ChannelTestResult struct {
	Channel string `json:"channel" enum:"webhook,ntfy,heartbeat"`
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
}

// TestChannels sends a test notification to the webhook and the push URL and
// a ping to the heartbeat URL, at once and without the daily limit, and
// reports each outcome. Channels that are off are left out.
func (s *Store) TestChannels(ctx context.Context, lang string) ([]ChannelTestResult, error) {
	st, err := s.state(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	var out []ChannelTestResult
	add := func(channel string, err error) {
		r := ChannelTestResult{Channel: channel, OK: err == nil}
		if err != nil {
			r.Error = err.Error()
			if errors.Is(err, outbound.ErrBlocked) {
				r.Error = "the address is private or reserved, which this server may not call"
			}
		}
		out = append(out, r)
	}
	test := deliverArgs{AlertID: uuid.New(), Key: KeyTest, Severity: SeverityInfo, FirstSeen: s.now(), Lang: lang, Test: true}
	if st.webhookURL != "" && st.has[secretWebhook] {
		t := test
		t.Channel = ChannelWebhook
		add("webhook", s.send(ctx, t))
	}
	if st.has[secretNtfy] {
		t := test
		t.Channel = ChannelNtfy
		add("ntfy", s.send(ctx, t))
	}
	if st.has[secretHeartbeat] {
		add("heartbeat", s.ping(ctx))
	}
	return out, nil
}

// KeyTest is the key of the test notification.
const KeyTest = "alerts.test"

func init() {
	Define(Def{
		Key: KeyTest, Path: "/admin/alerts",
		EN: Text{Title: "DeskDB test alert", Body: "This is a test. If you can read it, this channel works."},
		DE: Text{Title: "DeskDB-Testalarm", Body: "Das ist ein Test. Wenn Sie das lesen können, funktioniert dieser Kanal."},
	})
}
