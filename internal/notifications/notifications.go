// Package notifications tells people about things that concern them: a
// mention in a comment, a reply, an invitation, a failed automation. Other
// modules call Notify inside the transaction of the change; this package keeps
// the inbox, pushes it to the recipient's open browser tabs, e-mails digests
// through the job queue and honours each user's preferences.
//
// # Sending a notification
//
//	_, err := app.Notifications.Notify(ctx, tx, notifications.Notification{
//	    Recipient: userID,
//	    Kind:      notifications.KindMention,
//	    Actor:     actor.UserID,
//	    Target: notifications.Target{
//	        WorkspaceID: ws, TableID: table, RecordID: record, CommentID: comment,
//	    },
//	    Title:   recordName,  // what it is about, as the recipient sees it
//	    Excerpt: commentText, // optional; cut to 500 characters
//	})
//
// Notify does nothing, and reports so, when the recipient is the actor, has
// turned the kind off, or cannot see the target (see Visibility). Everything
// else is decided later: an entry the recipient lost access to is shown
// without content, and the digest leaves out what was read in the meantime.
//
// docs/NOTIFICATIONS.md describes the behaviour and the API.
package notifications

import (
	"context"
	"errors"
	"fmt"
	"github.com/Delogon/deskdb/internal/kernel"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/outbox"
)

// Kind is what a notification is about. Every kind has a default channel and
// can be set per user.
type Kind string

// The kinds. Adding one means adding it here, to kindDefaults, to the enum of
// api.Notification and api.NotificationPreference, to the mail templates'
// headline and to the web app's labels.
const (
	// KindMention: someone mentioned the recipient in a comment (#55).
	KindMention Kind = "mention"
	// KindComment: someone commented on a record the recipient follows (#55).
	KindComment Kind = "comment"
	// KindInvitation: someone added the recipient to a workspace.
	KindInvitation Kind = "invitation"
	// KindAutomationFailed: an automation the recipient owns failed (#54).
	KindAutomationFailed Kind = "automationFailed"
	// KindAutomationNotify: an automation's "notify a user" action (#50).
	KindAutomationNotify Kind = "automationNotify"
	// KindAIPersonalOff: personal data for the AI provider was switched off
	// in a workspace the recipient owns, because the provider changed.
	KindAIPersonalOff Kind = "aiPersonalOff"
)

// Channel is how a user hears about a kind.
type Channel string

const (
	// ChannelInApp: in the inbox only.
	ChannelInApp Channel = "inApp"
	// ChannelEmail: in the inbox and by e-mail.
	ChannelEmail Channel = "email"
	// ChannelOff: not at all.
	ChannelOff Channel = "off"
)

// Kinds lists every kind, in the order the preferences show them.
var Kinds = []Kind{KindMention, KindComment, KindInvitation, KindAutomationFailed, KindAutomationNotify, KindAIPersonalOff}

// kindDefaults is the channel of a kind the user has not set.
var kindDefaults = map[Kind]Channel{
	KindMention:          ChannelEmail,
	KindComment:          ChannelInApp,
	KindInvitation:       ChannelEmail,
	KindAutomationFailed: ChannelEmail,
	KindAutomationNotify: ChannelEmail,
	KindAIPersonalOff:    ChannelEmail,
}

// Valid reports whether k is one of the kinds.
func (k Kind) Valid() bool {
	_, ok := kindDefaults[k]
	return ok
}

// Default returns the channel used for k when the user has not chosen one.
func (k Kind) Default() Channel { return kindDefaults[k] }

// Valid reports whether c is one of the channels.
func (c Channel) Valid() bool {
	return c == ChannelInApp || c == ChannelEmail || c == ChannelOff
}

// Target names what a notification is about. WorkspaceID is required; the
// others are set as far as they apply. A TableID is enough to place a record:
// Notify fills in its base.
type Target struct {
	WorkspaceID  uuid.UUID
	BaseID       uuid.UUID
	TableID      uuid.UUID
	RecordID     uuid.UUID
	CommentID    uuid.UUID
	AutomationID uuid.UUID
}

// Notification is what a module asks to tell one user.
type Notification struct {
	Recipient uuid.UUID
	Kind      Kind
	// Actor is the user who caused it, or uuid.Nil for an automation. A user
	// is never notified about their own action.
	Actor  uuid.UUID
	Target Target
	// Title names what it is about, such as the record's primary value or the
	// automation's name. Required; cut to 200 characters.
	Title string
	// Excerpt is an optional short text, such as the comment or the error.
	// Cut to 500 characters.
	Excerpt string
	// TitleFields and ExcerptFields are the fields whose values the title
	// and the excerpt quote, such as the record's primary field. Each time
	// the entry is read, a reader who may no longer see one of them gets the
	// neutral form instead: the table's name as title, no excerpt (see
	// FieldVisibility).
	TitleFields   []uuid.UUID
	ExcerptFields []uuid.UUID
}

// Lengths of what a notification shows.
const (
	maxTitle   = 200
	maxExcerpt = 500
)

// Options adjusts the Service. Zero values select the defaults.
type Options struct {
	// DigestDelay is how long the first e-mail-worthy notification waits for
	// others to join it in one digest. Default 2 minutes.
	DigestDelay time.Duration
	// Retention is how long inbox entries are kept. Default 180 days.
	Retention time.Duration
}

// Service is the notification centre.
type Service struct {
	pool       *pgxpool.Pool
	mail       *mail.Service
	log        *slog.Logger
	opts       Options
	visibility Visibility

	digestDelay atomic.Int64
	digest      jobs.Kind[digestArgs]
	cleanup     jobs.Kind[cleanupArgs]
}

// New creates the service and registers its jobs on the queue. Call it before
// the queue starts.
func New(pool *pgxpool.Pool, q *jobs.Queue, mailer *mail.Service, log *slog.Logger, opts Options) (*Service, error) {
	if opts.DigestDelay <= 0 {
		opts.DigestDelay = 2 * time.Minute
	}
	if opts.Retention <= 0 {
		opts.Retention = 180 * 24 * time.Hour
	}
	s := &Service{pool: pool, mail: mailer, log: log, opts: opts}
	s.visibility = workspaceVisibility{}
	s.digestDelay.Store(int64(opts.DigestDelay))
	s.digest = jobs.Register(q, kindDigestJob, jobs.KindOptions{MaxAttempts: 10}, s.sendDigest)
	s.cleanup = jobs.Register(q, kindCleanupJob, jobs.KindOptions{MaxAttempts: 3, ReadOnly: jobs.ReadOnlyKeep}, s.runCleanup)
	if err := s.cleanup.Every("notifications-retention", "@daily", cleanupArgs{}); err != nil {
		return nil, err
	}
	return s, nil
}

// SetVisibility replaces the check of what a recipient may still see. Granular
// permissions (#47) install a narrower one here; see Visibility.
func (s *Service) SetVisibility(v Visibility) { s.visibility = v }

// SetDigestDelay changes how long a digest waits for more notifications.
// Tests use it to avoid waiting.
func (s *Service) SetDigestDelay(d time.Duration) { s.digestDelay.Store(int64(d)) }

// Notify adds a notification to the recipient's inbox, tells their open
// browser tabs and, when the recipient wants e-mail for the kind, puts it in
// their next digest. Call it inside the transaction of the change it is
// about, so it exists exactly when the change commits.
//
// It returns the new notification's id, or uuid.Nil without an error when
// nothing was sent: the recipient is the actor, has turned the kind off, or
// cannot see the target. A malformed notification is an error.
func (s *Service) Notify(ctx context.Context, tx pgx.Tx, n Notification) (uuid.UUID, error) {
	if !n.Kind.Valid() {
		return uuid.Nil, fmt.Errorf("notifications: unknown kind %q", n.Kind)
	}
	if n.Recipient == uuid.Nil {
		return uuid.Nil, errors.New("notifications: no recipient")
	}
	if n.Target.WorkspaceID == uuid.Nil {
		return uuid.Nil, errors.New("notifications: the target names no workspace")
	}
	title := clip(n.Title, maxTitle)
	if title == "" {
		return uuid.Nil, errors.New("notifications: no title")
	}
	excerpt := clip(n.Excerpt, maxExcerpt)
	if n.Recipient == n.Actor {
		return uuid.Nil, nil
	}
	if err := placeTarget(ctx, tx, &n.Target); err != nil {
		return uuid.Nil, err
	}

	channel, err := channelFor(ctx, tx, n.Recipient, n.Kind)
	if err != nil {
		return uuid.Nil, err
	}
	if channel == ChannelOff {
		return uuid.Nil, nil
	}
	visible, err := s.visibility.Visible(ctx, tx, n.Recipient, []Target{n.Target})
	if err != nil {
		return uuid.Nil, fmt.Errorf("notifications: check access: %w", err)
	}
	if !visible[0] {
		return uuid.Nil, nil
	}

	emailState := "none"
	if channel == ChannelEmail {
		emailState = "pending"
	}
	var actor *uuid.UUID
	if n.Actor != uuid.Nil {
		actor = &n.Actor
	}
	var id uuid.UUID
	err = tx.QueryRow(ctx, `
		INSERT INTO deskdb.notifications
			(user_id, kind, workspace_id, actor_id, base_id, table_id, record_id, comment_id,
			 automation_id, title, excerpt, email_state, title_fields, excerpt_fields)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		RETURNING id`,
		n.Recipient, string(n.Kind), n.Target.WorkspaceID, actor,
		nullID(n.Target.BaseID), nullID(n.Target.TableID), nullID(n.Target.RecordID),
		nullID(n.Target.CommentID), nullID(n.Target.AutomationID),
		title, excerpt, emailState, idList(n.TitleFields), idList(excerptFields(n, excerpt))).Scan(&id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("notifications: add: %w", err)
	}
	if channel == ChannelEmail {
		if err := s.scheduleDigest(ctx, tx, n.Recipient); err != nil {
			return uuid.Nil, err
		}
	}
	if err := announce(ctx, tx, n.Recipient, "created"); err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

// placeTarget fills in the base and checks that the table belongs to the
// workspace, so a caller's mistake cannot show one workspace's object as
// another's.
func placeTarget(ctx context.Context, tx pgx.Tx, t *Target) error {
	if t.TableID == uuid.Nil {
		if t.RecordID != uuid.Nil || t.CommentID != uuid.Nil {
			return errors.New("notifications: a record or comment target needs its table")
		}
		if t.BaseID != uuid.Nil {
			var ws uuid.UUID
			err := tx.QueryRow(ctx, `SELECT workspace_id FROM deskdb.bases WHERE id = $1`, t.BaseID).Scan(&ws)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && ws != t.WorkspaceID) {
				return fmt.Errorf("notifications: base %s is not in workspace %s", t.BaseID, t.WorkspaceID)
			}
			if err != nil {
				return fmt.Errorf("notifications: find the base: %w", err)
			}
		}
		return nil
	}
	var baseID, ws uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT b.id, b.workspace_id FROM deskdb.tables t JOIN deskdb.bases b ON b.id = t.base_id
		WHERE t.id = $1`, t.TableID).Scan(&baseID, &ws)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (ws != t.WorkspaceID || (t.BaseID != uuid.Nil && t.BaseID != baseID))) {
		return fmt.Errorf("notifications: table %s is not in workspace %s", t.TableID, t.WorkspaceID)
	}
	if err != nil {
		return fmt.Errorf("notifications: find the table: %w", err)
	}
	t.BaseID = baseID
	return nil
}

// channelFor returns the recipient's channel for the kind.
func channelFor(ctx context.Context, tx pgx.Tx, userID uuid.UUID, kind Kind) (Channel, error) {
	var c Channel
	err := tx.QueryRow(ctx, `
		SELECT channel FROM deskdb.notification_preferences WHERE user_id = $1 AND kind = $2`,
		userID, string(kind)).Scan(&c)
	if errors.Is(err, pgx.ErrNoRows) {
		return kind.Default(), nil
	}
	if err != nil {
		return "", fmt.Errorf("notifications: read preference: %w", err)
	}
	return c, nil
}

// announce tells the recipient's open tabs that their inbox changed. The
// event carries no content: the client fetches the inbox, which checks access.
func announce(ctx context.Context, tx pgx.Tx, userID uuid.UUID, reason string) error {
	return outbox.Add(ctx, tx, outbox.Event{
		Topic: outbox.TopicUser, Key: userID, Name: outbox.EventNotificationsChanged,
		Payload: map[string]any{"reason": reason},
	})
}

// clip trims s and cuts it to at most n characters.
func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(kernel.ClipRunes(s, n-1, false)) + "…"
}

func nullID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

// idList is ids for a uuid[] column that is never null.
func idList(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}
	return ids
}

// excerptFields are the fields an entry's excerpt quotes; an empty excerpt
// quotes none.
func excerptFields(n Notification, excerpt string) []uuid.UUID {
	if excerpt == "" {
		return nil
	}
	return n.ExcerptFields
}
