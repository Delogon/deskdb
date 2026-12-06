package notifications

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	netmail "net/mail"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/jobs"
	"github.com/Delogon/deskdb/internal/mail"
)

// Job kinds.
const (
	kindDigestJob  = "notifications.digest"
	kindCleanupJob = "notifications.cleanup"
)

// The digest e-mail.
const (
	digestTemplate = "notifications"
	// maxDigestItems is how many entries one e-mail lists; the rest are
	// counted and wait in the inbox.
	maxDigestItems = 20
	// unsubscribeFor is how long the unsubscribe link of a digest works.
	unsubscribeFor = 365 * 24 * time.Hour
)

type digestArgs struct {
	UserID uuid.UUID `json:"userId"`
}

type cleanupArgs struct{}

// scheduleDigest makes sure a digest for the user is on its way. The first
// pending notification creates it, due after the digest delay; those that
// follow before it is sent join it.
func (s *Service) scheduleDigest(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	due := time.Now().Add(time.Duration(s.digestDelay.Load()))
	var created bool
	err := tx.QueryRow(ctx, `
		INSERT INTO deskdb.notification_digests (user_id, due_at) VALUES ($1, $2)
		ON CONFLICT (user_id) DO NOTHING
		RETURNING true`, userID, due).Scan(&created)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("notifications: schedule digest: %w", err)
	}
	if _, err := s.digest.Enqueue(ctx, tx, digestArgs{UserID: userID}, jobs.RunAt(due)); err != nil {
		return fmt.Errorf("notifications: schedule digest: %w", err)
	}
	return nil
}

// digestItem is one entry as the mail template shows it.
type digestItem struct {
	Kind      string
	Actor     string
	Workspace string
	Title     string
	Excerpt   string
	Link      string
}

// digestData is what the mail template receives as .Data.
type digestData struct {
	Name        string
	Count       int
	Items       []digestItem
	More        int
	Unsubscribe string
	Preferences string
}

// sendDigest is the digest job. It takes the user's pending notifications and
// sends those that are still unread, still wanted by e-mail and still visible,
// in one message. It runs in one transaction with the mail it enqueues, so
// running twice sends nothing twice: the second run finds nothing pending.
func (s *Service) sendDigest(ctx context.Context, job jobs.Job[digestArgs]) error {
	userID := job.Args.UserID
	var sent int
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Taking the digest's row first makes a notification that arrives
		// from now on start the next digest instead of waiting for this one.
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.notification_digests WHERE user_id = $1`, userID); err != nil {
			return err
		}
		var name, email string
		var disabled bool
		err := tx.QueryRow(ctx, `
			SELECT name, email, disabled_at IS NOT NULL FROM deskdb.users WHERE id = $1`, userID).
			Scan(&name, &email, &disabled)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // the account is gone, and its notifications with it
		}
		if err != nil {
			return err
		}

		rows, err := tx.Query(ctx, selectStored+`
			WHERE n.user_id = $1 AND n.email_state = 'pending'
			ORDER BY n.id
			FOR UPDATE OF n`, userID)
		if err != nil {
			return err
		}
		pending, err := pgx.CollectRows(rows, scanStored)
		if err != nil {
			return err
		}
		if len(pending) == 0 {
			return nil
		}

		keep := make([]bool, len(pending))
		if !disabled {
			targets := make([]Target, len(pending))
			for i, n := range pending {
				targets[i] = n.target
			}
			visible, err := s.visibility.Visible(ctx, tx, userID, targets)
			if err != nil {
				return err
			}
			channels := map[string]Channel{}
			for i, n := range pending {
				c, ok := channels[n.kind]
				if !ok {
					if c, err = channelFor(ctx, tx, userID, Kind(n.kind)); err != nil {
						return err
					}
					channels[n.kind] = c
				}
				keep[i] = visible[i] && n.readAt == nil && c == ChannelEmail
			}
			if err := s.narrowTexts(ctx, tx, userID, pending, keep); err != nil {
				return err
			}
		}

		var sentIDs, droppedIDs []uuid.UUID
		data := digestData{Name: name, Preferences: "/?notifications=preferences"}
		var kinds []string
		for i, n := range pending {
			if !keep[i] {
				droppedIDs = append(droppedIDs, n.id)
				continue
			}
			sentIDs = append(sentIDs, n.id)
			if !slices.Contains(kinds, n.kind) {
				kinds = append(kinds, n.kind)
			}
			data.Count++
			if len(data.Items) == maxDigestItems {
				data.More++
				continue
			}
			item := digestItem{
				Kind: n.kind, Workspace: n.workspaceName, Title: n.title, Excerpt: n.excerpt,
				Link: linkTo(n.target),
			}
			if n.actorName != nil {
				item.Actor = *n.actorName
			}
			data.Items = append(data.Items, item)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.notifications
			SET email_state = CASE WHEN id = ANY($1) THEN 'sent' ELSE 'dropped' END
			WHERE id = ANY($1) OR id = ANY($2)`, sentIDs, droppedIDs); err != nil {
			return err
		}
		if len(sentIDs) == 0 {
			return nil
		}

		token, err := s.unsubscribeToken(ctx, tx, userID, kinds)
		if err != nil {
			return err
		}
		data.Unsubscribe = "/unsubscribe/" + token
		to := (&netmail.Address{Name: name, Address: email}).String()
		if _, err := s.mail.Send(ctx, tx, mail.Message{To: to, Template: digestTemplate, Lang: mail.UserLangByID(ctx, tx, userID), Data: data}); err != nil {
			// A bad address or template will not get better by retrying.
			return jobs.Permanent(err)
		}
		sent = len(sentIDs)
		return nil
	})
	if err != nil {
		return err
	}
	if sent == 0 {
		return jobs.Skip("nothing left to e-mail: everything was read, turned off or is no longer visible")
	}
	return nil
}

// unsubscribeToken creates the token of one digest's unsubscribe link. Only
// its hash is stored.
func (s *Service) unsubscribeToken(ctx context.Context, tx pgx.Tx, userID uuid.UUID, kinds []string) (string, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(secret[:])
	digest := sha256.Sum256([]byte(token))
	_, err := tx.Exec(ctx, `
		INSERT INTO deskdb.notification_unsubscribes (token_hash, user_id, kinds, expires_at)
		VALUES ($1, $2, $3, $4)`, digest[:], userID, kinds, time.Now().Add(unsubscribeFor))
	if err != nil {
		return "", fmt.Errorf("notifications: create unsubscribe link: %w", err)
	}
	return token, nil
}

// runCleanup removes inbox entries older than the retention and expired
// unsubscribe links.
func (s *Service) runCleanup(ctx context.Context, _ jobs.Job[cleanupArgs]) error {
	if _, err := s.pool.Exec(ctx, `
		DELETE FROM deskdb.notifications WHERE created_at < now() - $1 * interval '1 millisecond'`,
		s.opts.Retention.Milliseconds()); err != nil {
		return fmt.Errorf("notifications: remove old entries: %w", err)
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM deskdb.notification_unsubscribes WHERE expires_at < now()`); err != nil {
		return fmt.Errorf("notifications: remove expired unsubscribe links: %w", err)
	}
	return nil
}
