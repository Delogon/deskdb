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
}

// WorkspaceMember is a user who belongs to a workspace.
type WorkspaceMember struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Email string    `json:"email"`
	Role  string    `json:"role" enum:"owner,admin,editor,commenter,viewer"`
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
