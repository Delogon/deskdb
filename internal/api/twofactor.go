package api

import (
	"time"

	"github.com/google/uuid"
)

// SessionSecurity says how the current session was signed in.
type SessionSecurity struct {
	// Methods are the ways the person proved who they are: password,
	// sso:<provider>, proxy, setup, totp, recovery_code or passkey.
	Methods []string `json:"methods" nullable:"false"`
	// TwoFactor is true when the session was signed in with two factors, or
	// with a passkey that verified the person.
	TwoFactor bool `json:"twoFactor"`
	// HasSecondFactor is true when the account has an authenticator app or a
	// passkey, so signing in asks for it.
	HasSecondFactor bool `json:"hasSecondFactor"`
	// RecentUntil is until when sensitive actions, such as changing factors
	// or creating API tokens, need no new confirmation.
	RecentUntil time.Time `json:"recentUntil"`
	// EnrolmentRequired is true for an instance admin who has no second
	// factor yet. Until they set one up, every other request is refused with
	// the problem type urn:deskdb:problem:second-factor-enrolment-required.
	EnrolmentRequired bool `json:"enrolmentRequired"`
}

// SignInResult is the answer to a password sign-in. Either the person is
// signed in, or the account asks for a second factor first; the browser then
// holds the pending sign-in in a cookie.
type SignInResult struct {
	Status string `json:"status" enum:"signed_in,second_factor_required"`
	// Session is set when the person is signed in.
	Session *SessionInfo `json:"session,omitempty"`
	// SecondFactor is set when a second factor is needed.
	SecondFactor *SecondFactorChallenge `json:"secondFactor,omitempty"`
}

// SecondFactorChallenge lists the second factors a pending sign-in may use.
type SecondFactorChallenge struct {
	Methods []string `json:"methods" nullable:"false" doc:"totp, recovery_code and passkey, as far as the account has them."`
}

// SecondFactorInput finishes a pending sign-in, or confirms who the
// signed-in person is. Exactly one of its members is set.
type SecondFactorInput struct {
	Code         string `json:"code,omitempty" maxLength:"16" doc:"A six-digit code from the authenticator app."`
	RecoveryCode string `json:"recoveryCode,omitempty" maxLength:"64" doc:"One of the recovery codes."`
	// Passkey is the PublicKeyCredential the browser returned, in its JSON
	// form (PublicKeyCredential.toJSON()).
	Passkey map[string]any `json:"passkey,omitempty"`
}

// ReauthenticateInput confirms who the signed-in person is before a
// sensitive action. Exactly one of its members is set.
type ReauthenticateInput struct {
	Password     string         `json:"password,omitempty" maxLength:"256"`
	Code         string         `json:"code,omitempty" maxLength:"16" doc:"A six-digit code from the authenticator app."`
	RecoveryCode string         `json:"recoveryCode,omitempty" maxLength:"64" doc:"One of the recovery codes."`
	Passkey      map[string]any `json:"passkey,omitempty" doc:"A PublicKeyCredential in its JSON form, for options from /auth/reauthenticate/options."`
}

// PasskeyOptions starts a WebAuthn ceremony in the browser.
type PasskeyOptions struct {
	// PublicKey is the options object of navigator.credentials.create() or
	// get(), in its JSON form (PublicKeyCredential.parseCreationOptionsFromJSON).
	PublicKey map[string]any `json:"publicKey"`
}

// PasskeySignIn finishes a sign-in with a passkey alone.
type PasskeySignIn struct {
	Credential map[string]any `json:"credential" doc:"The PublicKeyCredential the browser returned, in its JSON form."`
}

// Passkey is a passkey of the caller's.
type Passkey struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
}

// PasskeyCreate finishes the registration of a passkey.
type PasskeyCreate struct {
	Name       string         `json:"name" maxLength:"120" doc:"What to call the passkey, such as the device it lives on."`
	Credential map[string]any `json:"credential" doc:"The PublicKeyCredential the browser returned, in its JSON form."`
}

// PasskeyUpdate renames a passkey.
type PasskeyUpdate struct {
	Name string `json:"name" maxLength:"120"`
}

// PasskeyCreated is a new passkey. RecoveryCodes is set when it is the
// account's first second factor: the codes are shown only this once.
type PasskeyCreated struct {
	Passkey       Passkey  `json:"passkey"`
	RecoveryCodes []string `json:"recoveryCodes,omitempty"`
}

// TwoFactorStatus describes the caller's second factors.
type TwoFactorStatus struct {
	// Enabled is true when signing in asks for a second factor.
	Enabled bool `json:"enabled"`
	// TOTP is true when an authenticator app is set up.
	TOTP bool `json:"totp"`
	// TOTPAvailable is false when the server has no secret key to store
	// authenticator app secrets with (DESKDB_SECRET_KEY).
	TOTPAvailable     bool            `json:"totpAvailable"`
	RecoveryCodesLeft int             `json:"recoveryCodesLeft"`
	Passkeys          []Passkey       `json:"passkeys" nullable:"false"`
	Session           SessionSecurity `json:"session"`
}

// TOTPEnrolment is an authenticator app being set up. It counts once a code
// from it is confirmed.
type TOTPEnrolment struct {
	// Secret is the key in base32, for typing into the app by hand.
	Secret string `json:"secret"`
	// URI is the otpauth:// address the QR code holds.
	URI string `json:"uri"`
	// QRCode is the URI drawn as a QR code: a data URL of an SVG image.
	QRCode string `json:"qrCode"`
}

// TOTPConfirm confirms an authenticator app with one of its codes.
type TOTPConfirm struct {
	Code string `json:"code" maxLength:"16"`
}

// RecoveryCodes are new recovery codes, shown only this once.
type RecoveryCodes struct {
	Codes []string `json:"codes" nullable:"false"`
}

// WorkspaceSecurity is what an owner sets about how members sign in.
type WorkspaceSecurity struct {
	RequireTwoFactor bool `json:"requireTwoFactor" doc:"Members must sign in with a second factor to act in the workspace."`
}
