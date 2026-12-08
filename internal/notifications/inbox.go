package notifications

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
	kpage "github.com/Delogon/deskdb/internal/kernel/page"
)

// Bounds of one page of the inbox.
const (
	defaultPage = 30
	maxPage     = 100
)

// stored is a notification as read from the table.
type stored struct {
	id            uuid.UUID
	kind          string
	workspaceID   uuid.UUID
	workspaceName string
	actorID       *uuid.UUID
	actorName     *string
	target        Target
	title         string
	excerpt       string
	readAt        *time.Time
	createdAt     time.Time
	// titleFields and excerptFields are the fields the texts quote, and
	// tableName the neutral title (see narrowTexts).
	titleFields   []uuid.UUID
	excerptFields []uuid.UUID
	tableName     *string
}

const selectStored = `
	SELECT n.id, n.kind, n.workspace_id, w.name, n.actor_id, u.name,
		n.base_id, n.table_id, n.record_id, n.comment_id, n.automation_id,
		n.title, n.excerpt, n.read_at, n.created_at, n.title_fields, n.excerpt_fields, tb.name
	FROM deskdb.notifications n
	JOIN deskdb.workspaces w ON w.id = n.workspace_id
	LEFT JOIN deskdb.users u ON u.id = n.actor_id
	LEFT JOIN deskdb.tables tb ON tb.id = n.table_id`

func scanStored(row pgx.CollectableRow) (stored, error) {
	var n stored
	var base, table, record, comment, automation *uuid.UUID
	err := row.Scan(&n.id, &n.kind, &n.workspaceID, &n.workspaceName, &n.actorID, &n.actorName,
		&base, &table, &record, &comment, &automation,
		&n.title, &n.excerpt, &n.readAt, &n.createdAt, &n.titleFields, &n.excerptFields, &n.tableName)
	n.target = Target{
		WorkspaceID: n.workspaceID, BaseID: orNil(base), TableID: orNil(table),
		RecordID: orNil(record), CommentID: orNil(comment), AutomationID: orNil(automation),
	}
	return n, err
}

// List returns a page of the user's inbox, newest first, continuing after the
// entry the cursor names. Entries about something the user can no longer see
// are listed without their content.
func (s *Service) List(ctx context.Context, userID uuid.UUID, limit int, cursor string, unreadOnly bool) (api.NotificationsPage, error) {
	page := api.NotificationsPage{Items: []api.Notification{}}
	if limit < 0 || limit > maxPage {
		return page, kernel.Invalid(fmt.Sprintf("Ask for between 1 and %d notifications at once.", maxPage))
	}
	limit = kpage.Limit(limit, defaultPage, maxPage)
	var after *uuid.UUID
	if cursor != "" {
		id, err := kpage.Decode[uuid.UUID](cursor)
		if err != nil {
			return page, err
		}
		after = &id
	}
	rows, err := s.pool.Query(ctx, selectStored+`
		WHERE n.user_id = $1 AND ($2::uuid IS NULL OR n.id < $2) AND (NOT $3 OR n.read_at IS NULL)
		ORDER BY n.id DESC
		LIMIT $4`, userID, after, unreadOnly, limit+1)
	if err != nil {
		return page, fmt.Errorf("notifications: list: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanStored)
	if err != nil {
		return page, fmt.Errorf("notifications: list: %w", err)
	}
	if len(items) > limit {
		items = items[:limit]
		page.NextCursor = kpage.Encode(items[limit-1].id)
	}
	targets := make([]Target, len(items))
	for i, n := range items {
		targets[i] = n.target
	}
	visible, err := s.visibility.Visible(ctx, s.pool, userID, targets)
	if err != nil {
		return page, fmt.Errorf("notifications: check access: %w", err)
	}
	if err := s.narrowTexts(ctx, s.pool, userID, items, visible); err != nil {
		return page, err
	}
	for i, n := range items {
		page.Items = append(page.Items, present(n, visible[i]))
	}
	page.UnreadCount, err = unreadCount(ctx, s.pool, userID)
	if err != nil {
		return page, err
	}
	// Tell a one-factor session why entries are empty, and how many.
	if twoFactor, marked := authz.TwoFactorFrom(ctx); marked && !twoFactor {
		err = s.pool.QueryRow(ctx, `
			SELECT count(*) FROM deskdb.notifications n
			JOIN deskdb.workspaces w ON w.id = n.workspace_id
			JOIN deskdb.memberships m ON m.workspace_id = w.id AND m.user_id = n.user_id
			WHERE n.user_id = $1 AND w.require_two_factor`, userID).Scan(&page.TwoFactorHidden)
		if err != nil {
			return page, fmt.Errorf("notifications: count hidden: %w", err)
		}
	}
	return page, nil
}

// present turns a stored entry into what the API shows. An entry the user can
// no longer see keeps only its kind, time and read state.
func present(n stored, visible bool) api.Notification {
	out := api.Notification{
		ID: n.id, Kind: n.kind, Read: n.readAt != nil, CreatedAt: n.createdAt.UTC(),
		Available: visible, Group: "notification:" + n.id.String(),
	}
	if !visible {
		return out
	}
	out.Title, out.Excerpt = n.title, n.excerpt
	out.Group = groupOf(n.target)
	out.Link = linkTo(n.target)
	out.Workspace = &api.NotificationWorkspace{ID: n.workspaceID, Name: n.workspaceName}
	if n.actorID != nil && n.actorName != nil {
		out.Actor = &api.NotificationActor{ID: *n.actorID, Name: *n.actorName}
	}
	t := n.target
	target := api.NotificationTarget{
		BaseID: nullID(t.BaseID), TableID: nullID(t.TableID), RecordID: nullID(t.RecordID),
		CommentID: nullID(t.CommentID), AutomationID: nullID(t.AutomationID),
	}
	if target != (api.NotificationTarget{}) {
		out.Target = &target
	}
	return out
}

// groupOf names the object an entry is about, for showing entries together.
func groupOf(t Target) string {
	switch {
	case t.RecordID != uuid.Nil:
		return "record:" + t.RecordID.String()
	case t.AutomationID != uuid.Nil:
		return "automation:" + t.AutomationID.String()
	case t.TableID != uuid.Nil:
		return "table:" + t.TableID.String()
	case t.BaseID != uuid.Nil:
		return "base:" + t.BaseID.String()
	}
	return "workspace:" + t.WorkspaceID.String()
}

// linkTo is the path in the web app that opens what an entry is about. The
// inbox and the e-mail use the same one.
func linkTo(t Target) string {
	switch {
	case t.TableID != uuid.Nil && t.BaseID != uuid.Nil:
		p := "/bases/" + t.BaseID.String() + "/tables/" + t.TableID.String()
		if t.RecordID != uuid.Nil {
			p += "?record=" + t.RecordID.String()
			if t.CommentID != uuid.Nil {
				p += "&comment=" + t.CommentID.String()
			}
		}
		return p
	case t.BaseID != uuid.Nil:
		p := "/bases/" + t.BaseID.String()
		if t.AutomationID != uuid.Nil {
			p += "?automation=" + t.AutomationID.String()
		}
		return p
	}
	return "/?workspace=" + t.WorkspaceID.String()
}

func unreadCount(ctx context.Context, q db.Querier, userID uuid.UUID) (int, error) {
	var n int
	err := q.QueryRow(ctx, `
		SELECT count(*) FROM deskdb.notifications WHERE user_id = $1 AND read_at IS NULL`, userID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("notifications: count unread: %w", err)
	}
	return n, nil
}

// UnreadCount returns how many of the user's entries are unread.
func (s *Service) UnreadCount(ctx context.Context, userID uuid.UUID) (int, error) {
	return unreadCount(ctx, s.pool, userID)
}

// MarkRead marks one of the user's entries read or unread. Another user's
// entry is not found.
func (s *Service) MarkRead(ctx context.Context, userID, id uuid.UUID, read bool) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE deskdb.notifications
			SET read_at = CASE WHEN $3 THEN COALESCE(read_at, now()) END
			WHERE id = $1 AND user_id = $2`, id, userID, read)
		if err != nil {
			return fmt.Errorf("notifications: mark read: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return kernel.NotFound("notification")
		}
		return announce(ctx, tx, userID, "read")
	})
}

// MarkAllRead marks every unread entry of the user read and returns how many
// there were.
func (s *Service) MarkAllRead(ctx context.Context, userID uuid.UUID) (int, error) {
	var n int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE deskdb.notifications SET read_at = now()
			WHERE user_id = $1 AND read_at IS NULL`, userID)
		if err != nil {
			return fmt.Errorf("notifications: mark all read: %w", err)
		}
		n = tag.RowsAffected()
		if n == 0 {
			return nil
		}
		return announce(ctx, tx, userID, "read")
	})
	return int(n), err
}

// Preferences returns the user's channel for every kind.
func (s *Service) Preferences(ctx context.Context, userID uuid.UUID) (api.NotificationPreferences, error) {
	out := api.NotificationPreferences{Preferences: make([]api.NotificationPreferenceState, 0, len(Kinds))}
	rows, err := s.pool.Query(ctx, `
		SELECT kind, channel FROM deskdb.notification_preferences WHERE user_id = $1`, userID)
	if err != nil {
		return out, fmt.Errorf("notifications: read preferences: %w", err)
	}
	chosen := map[string]string{}
	for rows.Next() {
		var kind, channel string
		if err := rows.Scan(&kind, &channel); err != nil {
			rows.Close()
			return out, err
		}
		chosen[kind] = channel
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	for _, k := range Kinds {
		channel, ok := chosen[string(k)]
		if !ok {
			channel = string(k.Default())
		}
		out.Preferences = append(out.Preferences, api.NotificationPreferenceState{
			NotificationPreference: api.NotificationPreference{Kind: string(k), Channel: channel},
			Default:                string(k.Default()),
		})
	}
	return out, nil
}

// SetPreferences changes the user's channel for the kinds it names.
func (s *Service) SetPreferences(ctx context.Context, userID uuid.UUID, prefs []api.NotificationPreference) (api.NotificationPreferences, error) {
	for _, p := range prefs {
		if !Kind(p.Kind).Valid() {
			return api.NotificationPreferences{}, kernel.Invalid(fmt.Sprintf("There is no kind of notification called %q.", p.Kind))
		}
		if !Channel(p.Channel).Valid() {
			return api.NotificationPreferences{}, kernel.Invalid(fmt.Sprintf("The channel %q is not one of inApp, email and off.", p.Channel))
		}
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, p := range prefs {
			if err := setChannel(ctx, tx, userID, Kind(p.Kind), Channel(p.Channel)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return api.NotificationPreferences{}, err
	}
	return s.Preferences(ctx, userID)
}

func setChannel(ctx context.Context, tx pgx.Tx, userID uuid.UUID, kind Kind, channel Channel) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO deskdb.notification_preferences (user_id, kind, channel)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id, kind) DO UPDATE SET channel = EXCLUDED.channel, updated_at = now()`,
		userID, string(kind), string(channel))
	if err != nil {
		return fmt.Errorf("notifications: save preference: %w", err)
	}
	return nil
}

// Unsubscribe follows the unsubscribe link of a digest: the kinds the digest
// was about, or every kind with all, stop sending e-mail and stay in the
// inbox. A kind that is off stays off. Following a link twice is fine; an
// unknown or expired link is not found.
func (s *Service) Unsubscribe(ctx context.Context, token string, all bool) ([]string, error) {
	digest := kernel.TokenDigest(token)
	var changed []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var userID uuid.UUID
		var kinds []string
		err := tx.QueryRow(ctx, `
			SELECT user_id, kinds FROM deskdb.notification_unsubscribes
			WHERE token_hash = $1 AND expires_at > now()`, digest[:]).Scan(&userID, &kinds)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.NotFound("unsubscribe link")
		}
		if err != nil {
			return fmt.Errorf("notifications: read unsubscribe link: %w", err)
		}
		if all {
			kinds = kinds[:0]
			for _, k := range Kinds {
				kinds = append(kinds, string(k))
			}
		}
		changed = []string{}
		for _, name := range kinds {
			k := Kind(name)
			if !k.Valid() {
				continue
			}
			channel, err := channelFor(ctx, tx, userID, k)
			if err != nil {
				return err
			}
			if channel == ChannelOff {
				continue
			}
			if err := setChannel(ctx, tx, userID, k, ChannelInApp); err != nil {
				return err
			}
			changed = append(changed, name)
		}
		// Whatever was waiting for the next digest is not sent either.
		_, err = tx.Exec(ctx, `
			UPDATE deskdb.notifications SET email_state = 'dropped'
			WHERE user_id = $1 AND email_state = 'pending' AND kind = ANY($2)`, userID, changed)
		return err
	})
	return changed, err
}

func orNil(id *uuid.UUID) uuid.UUID {
	if id == nil {
		return uuid.Nil
	}
	return *id
}
