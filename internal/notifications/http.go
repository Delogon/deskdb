package notifications

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
)

// Register mounts the inbox, the preferences and the unsubscribe endpoint.
//
// The inbox belongs to the signed-in user and acts in no workspace, so it
// checks no workspace action: each entry is checked against Visibility
// instead. It needs a session, because an API token is limited to some
// workspaces and the inbox spans them all.
func (s *Service) Register(srv *httpx.Server) {
	p := httpx.APIPrefix

	httpx.Register(srv,
		httpx.SessionOperation(http.MethodGet, p+"/notifications", "listNotifications",
			"List your notifications, newest first"),
		auth.SessionOnly(s.list))
	httpx.Register(srv,
		httpx.SessionOperation(http.MethodGet, p+"/notifications/unread-count", "countUnreadNotifications",
			"Count your unread notifications"),
		auth.SessionOnly(s.unread))

	mark := httpx.SessionOperation(http.MethodPatch, p+"/notifications/{notificationId}", "markNotification",
		"Mark one of your notifications read or unread")
	mark.DefaultStatus = http.StatusNoContent
	httpx.Register(srv, mark, auth.SessionOnly(s.mark))

	httpx.Register(srv,
		httpx.SessionOperation(http.MethodPost, p+"/notifications/read-all", "markAllNotificationsRead",
			"Mark all your notifications read"),
		auth.SessionOnly(s.markAll))

	httpx.Register(srv,
		httpx.SessionOperation(http.MethodGet, p+"/notifications/preferences", "getNotificationPreferences",
			"Get how you hear about each kind of notification"),
		auth.SessionOnly(s.preferences))
	httpx.Register(srv,
		httpx.SessionOperation(http.MethodPut, p+"/notifications/preferences", "updateNotificationPreferences",
			"Change how you hear about some kinds of notification"),
		auth.SessionOnly(s.setPreferences))

	// The link in a digest works without signing in: it is the token that
	// identifies the recipient.
	httpx.Register(srv,
		httpx.Operation(http.MethodPost, p+"/notifications/unsubscribe", "unsubscribeFromNotificationEmail",
			"Stop notification e-mail through the link in a digest"),
		s.unsubscribe)
}

type listInput struct {
	Limit  int    `query:"limit" minimum:"0" maximum:"100" doc:"How many entries to return, 30 by default."`
	Cursor string `query:"cursor" doc:"The nextCursor of the previous page."`
	Unread bool   `query:"unread" doc:"Only unread entries."`
}

type listOutput struct {
	Body api.NotificationsPage
}

func (s *Service) list(ctx context.Context, in *listInput, actor auth.Actor) (*listOutput, error) {
	page, err := s.List(ctx, actor.UserID, in.Limit, in.Cursor, in.Unread)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &listOutput{Body: page}, nil
}

type unreadOutput struct {
	Body api.NotificationUnread
}

func (s *Service) unread(ctx context.Context, _ *auth.Empty, actor auth.Actor) (*unreadOutput, error) {
	n, err := s.UnreadCount(ctx, actor.UserID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &unreadOutput{Body: api.NotificationUnread{UnreadCount: n}}, nil
}

type markInput struct {
	NotificationID uuid.UUID `path:"notificationId"`
	Body           api.NotificationReadUpdate
}

func (s *Service) mark(ctx context.Context, in *markInput, actor auth.Actor) (*httpx.NoContent, error) {
	if err := s.MarkRead(ctx, actor.UserID, in.NotificationID, in.Body.Read); err != nil {
		return nil, httpx.Err(err)
	}
	return &httpx.NoContent{}, nil
}

type markAllOutput struct {
	Body api.NotificationsReadAll
}

func (s *Service) markAll(ctx context.Context, _ *auth.Empty, actor auth.Actor) (*markAllOutput, error) {
	n, err := s.MarkAllRead(ctx, actor.UserID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &markAllOutput{Body: api.NotificationsReadAll{Updated: n}}, nil
}

type preferencesOutput struct {
	Body api.NotificationPreferences
}

func (s *Service) preferences(ctx context.Context, _ *auth.Empty, actor auth.Actor) (*preferencesOutput, error) {
	prefs, err := s.Preferences(ctx, actor.UserID)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &preferencesOutput{Body: prefs}, nil
}

type setPreferencesInput struct {
	Body api.NotificationPreferencesUpdate
}

func (s *Service) setPreferences(ctx context.Context, in *setPreferencesInput, actor auth.Actor) (*preferencesOutput, error) {
	prefs, err := s.SetPreferences(ctx, actor.UserID, in.Body.Preferences)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &preferencesOutput{Body: prefs}, nil
}

type unsubscribeInput struct {
	Body api.NotificationUnsubscribe
}

type unsubscribeOutput struct {
	Body api.NotificationUnsubscribed
}

func (s *Service) unsubscribe(ctx context.Context, in *unsubscribeInput) (*unsubscribeOutput, error) {
	kinds, err := s.Unsubscribe(ctx, in.Body.Token, in.Body.All)
	if err != nil {
		return nil, httpx.Err(err)
	}
	return &unsubscribeOutput{Body: api.NotificationUnsubscribed{Kinds: kinds}}, nil
}
