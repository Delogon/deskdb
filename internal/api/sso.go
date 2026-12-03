package api

import (
	"time"

	"github.com/google/uuid"
)

// SignInProvider is an identity provider the sign-in page offers.
type SignInProvider struct {
	// ID names the provider in the sign-in URL.
	ID   string `json:"id" enum:"oidc,google,microsoft,github"`
	Name string `json:"name" doc:"What the sign-in button says."`
	// StartURL begins sign-in at the provider. A browser navigates to it.
	StartURL string `json:"startUrl"`
}

// SignInOptions lists how a person may sign in.
type SignInOptions struct {
	Providers []SignInProvider `json:"providers"`
	// Proxy is true when this request came through the trusted sign-in proxy
	// and carries a signed-in user, so the client may sign in without asking.
	Proxy bool `json:"proxy"`
}

// LinkedIdentity is an identity at a provider linked to the caller's account.
type LinkedIdentity struct {
	ID       uuid.UUID `json:"id"`
	Provider string    `json:"provider" doc:"oidc, google, microsoft, github, or proxy."`
	// ProviderName is the provider as the sign-in page names it.
	ProviderName string     `json:"providerName"`
	Email        string     `json:"email"`
	CreatedAt    time.Time  `json:"createdAt"`
	LastUsedAt   *time.Time `json:"lastUsedAt,omitempty"`
	// Unlinkable is false while this is the only way left to sign in.
	Unlinkable bool `json:"unlinkable"`
}

// AccountIdentities lists the caller's ways to sign in.
type AccountIdentities struct {
	HasPassword bool             `json:"hasPassword"`
	Identities  []LinkedIdentity `json:"identities"`
	// Available are the configured providers the caller may link.
	Available []SignInProvider `json:"available"`
}

// LinkStart is where the browser goes to link a provider.
type LinkStart struct {
	RedirectURL string `json:"redirectUrl"`
}
