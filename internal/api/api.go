// Package api holds the data types that appear on the wire. Modules define
// their endpoints; the types they exchange live here so the web client, which
// is generated from the OpenAPI document, sees each one once.
package api

import "github.com/google/uuid"

// UserInfo is how a user appears in responses. It never carries a password hash.
type UserInfo struct {
	ID      uuid.UUID `json:"id"`
	Email   string    `json:"email"`
	Name    string    `json:"name"`
	IsAdmin bool      `json:"isAdmin"`
	// Locale is the language the person chose, such as "de". It is empty
	// until they choose one. E-mails to them go out in it.
	Locale string `json:"locale"`
}

// WorkspaceInfo is a workspace the signed-in user belongs to.
type WorkspaceInfo struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	Role string    `json:"role" enum:"owner,admin,editor,commenter,viewer"`
	// Capabilities lists the actions the role allows, as named in
	// docs/PERMISSIONS.md, so a client can hide what it may not do.
	Capabilities []string `json:"capabilities" nullable:"false"`
	// RequireTwoFactor is true when an owner requires members to sign in
	// with a second factor. A session without one is refused in the
	// workspace (403) until the member sets one up and signs in with it.
	RequireTwoFactor bool `json:"requireTwoFactor"`
	// TimeZone is the IANA time zone the workspace's days begin and end in:
	// the default of charts and bucketed aggregates that name no zone.
	TimeZone string `json:"timeZone"`
	// PersonalData is true when the signed-in member may see personal data
	// in the workspace (the permission, not the capability of a token). The
	// dialog that makes a token for an agent offers "See personal data" only
	// to someone who has it.
	PersonalData bool `json:"personalData"`
}

// WorkspaceMember is a user who belongs to a workspace.
type WorkspaceMember struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Email string    `json:"email"`
	Role  string    `json:"role" enum:"owner,admin,editor,commenter,viewer"`
	// PersonalData is true when the member may see personal data in the
	// workspace: always for owners and admins, otherwise as the permission
	// was given. A base may say otherwise for one member.
	PersonalData bool `json:"personalData"`
}

// SessionInfo is the answer of the session endpoint.
type SessionInfo struct {
	User       UserInfo        `json:"user"`
	Workspaces []WorkspaceInfo `json:"workspaces"`
	// Security says how this session was signed in.
	Security SessionSecurity `json:"security"`
}

// SetupStatus reports whether the instance still needs its first admin account.
type SetupStatus struct {
	NeedsSetup bool `json:"needsSetup"`
}

// WorkspaceSortLocale is the language a workspace's text is sorted in
// (docs/OPERATIONS.md, "Sorting and collations").
type WorkspaceSortLocale struct {
	Locale string `json:"locale" maxLength:"35" doc:"A language tag such as de, en-GB or und (no language: the standard order)."`
}

// WorkspaceTimeZone is the time zone a workspace's days begin and end in.
type WorkspaceTimeZone struct {
	TimeZone string `json:"timeZone" maxLength:"64" doc:"An IANA time zone name such as Europe/Berlin or UTC."`
}

// WorkspaceSortInfo is a workspace's sort locale and what the server makes of it.
type WorkspaceSortInfo struct {
	Locale string `json:"locale"`
	// Collation is the PostgreSQL collation the text is sorted with.
	Collation string `json:"collation"`
	// ICU is false when the server has no ICU collations, so every locale
	// sorts with the fallback collation.
	ICU bool `json:"icu"`
}
