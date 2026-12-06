package api

import (
	"time"

	"github.com/google/uuid"
)

// Notification is one entry in the signed-in user's inbox.
type Notification struct {
	ID   uuid.UUID `json:"id"`
	Kind string    `json:"kind" enum:"mention,comment,invitation,automationFailed,automationNotify,aiPersonalOff" doc:"What happened: someone mentioned you in a comment (mention), commented on a record you follow (comment), added you to a workspace (invitation), an automation you own failed (automationFailed), an automation sent you a message (automationNotify), or personal data for the AI provider was switched off in a workspace you own (aiPersonalOff)."`
	// Read is whether the user has marked it read.
	Read      bool      `json:"read"`
	CreatedAt time.Time `json:"createdAt"`
	// Available is false when the user can no longer see what the entry is
	// about. Such an entry has no title, excerpt, actor, workspace, target or
	// link, so it reveals nothing.
	Available bool `json:"available"`
	// Group is the same for entries about the same object, so a client can
	// show them together.
	Group string `json:"group"`
	// Title names what the entry is about, such as a record or an automation.
	Title string `json:"title"`
	// Excerpt is a short text the sender chose: the comment, an error, a message.
	Excerpt   string                 `json:"excerpt"`
	Actor     *NotificationActor     `json:"actor,omitempty"`
	Workspace *NotificationWorkspace `json:"workspace,omitempty"`
	Target    *NotificationTarget    `json:"target,omitempty"`
	// Link is the path in the web app that opens what the entry is about.
	Link string `json:"link,omitempty"`
}

// NotificationActor is who caused a notification.
type NotificationActor struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// NotificationWorkspace is the workspace a notification is about.
type NotificationWorkspace struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// NotificationTarget names the object a notification is about. Only the ids
// that apply are present.
type NotificationTarget struct {
	BaseID       *uuid.UUID `json:"baseId,omitempty"`
	TableID      *uuid.UUID `json:"tableId,omitempty"`
	RecordID     *uuid.UUID `json:"recordId,omitempty"`
	CommentID    *uuid.UUID `json:"commentId,omitempty"`
	AutomationID *uuid.UUID `json:"automationId,omitempty"`
}

// NotificationsPage is a page of the inbox, newest first.
type NotificationsPage struct {
	Items []Notification `json:"items"`
	// NextCursor continues with older entries. It is absent on the last page.
	NextCursor string `json:"nextCursor,omitempty"`
	// UnreadCount is how many entries of the whole inbox are unread.
	UnreadCount int `json:"unreadCount"`
	// TwoFactorHidden is how many entries of the inbox are shown without
	// content because they belong to workspaces that require two-factor
	// authentication and this session was signed in without it. Absent when
	// there are none.
	TwoFactorHidden int `json:"twoFactorHidden,omitempty"`
}

// NotificationUnread is the number of unread inbox entries.
type NotificationUnread struct {
	UnreadCount int `json:"unreadCount"`
}

// NotificationReadUpdate marks one entry read or unread.
type NotificationReadUpdate struct {
	Read bool `json:"read"`
}

// NotificationsReadAll is the answer to marking everything read.
type NotificationsReadAll struct {
	// Updated is how many entries were unread.
	Updated int `json:"updated"`
}

// NotificationPreference is how the user wants to hear about one kind.
type NotificationPreference struct {
	Kind    string `json:"kind" enum:"mention,comment,invitation,automationFailed,automationNotify,aiPersonalOff"`
	Channel string `json:"channel" enum:"inApp,email,off" doc:"inApp: in the inbox only. email: in the inbox and by e-mail, batched into a digest. off: not at all."`
}

// NotificationPreferenceState is a preference with the default it overrides.
type NotificationPreferenceState struct {
	NotificationPreference
	Default string `json:"default" enum:"inApp,email,off" doc:"The channel used when the user has not chosen one."`
}

// NotificationPreferences lists the user's preference for every kind.
type NotificationPreferences struct {
	Preferences []NotificationPreferenceState `json:"preferences"`
}

// NotificationPreferencesUpdate changes some preferences. Kinds it does not
// name keep theirs.
type NotificationPreferencesUpdate struct {
	Preferences []NotificationPreference `json:"preferences" minItems:"1" maxItems:"20"`
}

// NotificationUnsubscribe is what the unsubscribe link of a digest sends.
type NotificationUnsubscribe struct {
	Token string `json:"token" minLength:"1" maxLength:"100" doc:"The token from the link in the e-mail."`
	// All turns off e-mail for every kind instead of only the kinds the
	// e-mail was about.
	All bool `json:"all,omitempty"`
}

// NotificationUnsubscribed names the kinds that no longer send e-mail.
type NotificationUnsubscribed struct {
	Kinds []string `json:"kinds"`
}
