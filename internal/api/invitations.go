package api

import (
	"time"

	"github.com/google/uuid"
)

// Invitation is an open invitation to a workspace, as member management
// lists it. Its token is never shown again after it was made.
type Invitation struct {
	ID uuid.UUID `json:"id"`
	// Kind is "email" for an invitation sent to one address, "link" for a
	// link anyone holding it may use.
	Kind string `json:"kind" enum:"email,link"`
	// Email is the invited address of an email invitation.
	Email string `json:"email,omitempty"`
	Role  string `json:"role" enum:"owner,admin,editor,commenter,viewer"`
	// Status is "pending" while it can be accepted, "expired" after its
	// expiry, and "used" for a link that reached its use limit.
	Status    string    `json:"status" enum:"pending,expired,used"`
	ExpiresAt time.Time `json:"expiresAt"`
	CreatedAt time.Time `json:"createdAt"`
	// InvitedBy is the name of the member who made it.
	InvitedBy string `json:"invitedBy,omitempty"`
	// MaxUses limits how often a link may be used; absent means no limit.
	MaxUses *int `json:"maxUses,omitempty"`
	// Uses counts the people a link admitted.
	Uses int `json:"uses"`
	// LastSentAt is when an email invitation was last sent.
	LastSentAt *time.Time `json:"lastSentAt,omitempty"`
}

// InvitationCreate invites one email address.
type InvitationCreate struct {
	Email string `json:"email" maxLength:"254" doc:"The address to invite."`
	Role  string `json:"role" enum:"owner,admin,editor,commenter,viewer" doc:"The role the person gets. Only an owner may invite an owner."`
	// Language picks the language of the email.
	Language string `json:"language,omitempty" maxLength:"35" doc:"Language of the email, such as en or de. Defaults to English."`
}

// InvitationLinkCreate makes an invitation link.
type InvitationLinkCreate struct {
	Role          string `json:"role" enum:"admin,editor,commenter,viewer" doc:"The role the link gives. A link never makes anyone an owner."`
	ExpiresInDays int    `json:"expiresInDays,omitempty" minimum:"1" maximum:"90" doc:"Days until the link stops working. Defaults to the server's invitation lifetime (DESKDB_INVITATION_TTL)."`
	MaxUses       int    `json:"maxUses,omitempty" minimum:"1" maximum:"10000" doc:"How many people may join through the link. Unlimited when absent."`
}

// InvitationLinkCreated is a new link with its token, shown only once.
type InvitationLinkCreated struct {
	Invitation Invitation `json:"invitation"`
	// Token is the secret part of the link.
	Token string `json:"token"`
	// URL is the link to share.
	URL string `json:"url"`
}

// InvitationToken carries an invitation token in a request body, never in a
// URL, so that it does not end up in logs.
type InvitationToken struct {
	Token string `json:"token" minLength:"20" maxLength:"200" doc:"The invitation token from the email or the link."`
}

// InvitationPreview tells the holder of a token what it invites to.
type InvitationPreview struct {
	WorkspaceName string    `json:"workspaceName"`
	InvitedBy     string    `json:"invitedBy,omitempty"`
	Kind          string    `json:"kind" enum:"email,link"`
	Role          string    `json:"role" enum:"owner,admin,editor,commenter,viewer"`
	Email         string    `json:"email,omitempty"`
	ExpiresAt     time.Time `json:"expiresAt"`
	// Expired is true when the invitation can no longer be accepted because
	// of its age; ask for a new one.
	Expired bool `json:"expired"`
	// AccountExists tells, for an email invitation, whether the invited
	// address already has an account, which then signs in to accept.
	AccountExists bool `json:"accountExists"`
}

// InvitationRegister opens an account through an email invitation.
type InvitationRegister struct {
	Token    string `json:"token" minLength:"20" maxLength:"200" doc:"The token from the invitation email."`
	Name     string `json:"name" minLength:"1" maxLength:"80" doc:"Display name."`
	Password string `json:"password" minLength:"12" maxLength:"256" doc:"Password, at least 12 characters."`
}

// InvitationRequest asks for an invitation by email through a link.
type InvitationRequest struct {
	Token    string `json:"token" minLength:"20" maxLength:"200" doc:"The token from the invitation link."`
	Email    string `json:"email" maxLength:"254" doc:"Where to send the invitation."`
	Language string `json:"language,omitempty" maxLength:"35" doc:"Language of the email, such as en or de."`
}
