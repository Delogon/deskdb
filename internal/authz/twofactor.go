package authz

import (
	"context"

	"github.com/Delogon/deskdb/internal/kernel"
)

// How the request's credential was signed in. The auth middleware marks every
// request that carries a session or an API token; a token counts as two-factor
// when the session that created it was. Work the server does on its own, such
// as a background job acting for a user, carries no mark: it was checked when
// it was asked for.
type assurance struct {
	twoFactor bool
}

type assuranceKey struct{}

// WithAuthentication marks the context as acting for a signed-in credential,
// and says whether it was signed in with two factors.
func WithAuthentication(ctx context.Context, twoFactor bool) context.Context {
	return context.WithValue(ctx, assuranceKey{}, assurance{twoFactor: twoFactor})
}

// TwoFactorFrom reports whether the context's credential was signed in with
// two factors. marked is false when the context carries no credential.
func TwoFactorFrom(ctx context.Context) (twoFactor, marked bool) {
	a, ok := ctx.Value(assuranceKey{}).(assurance)
	return a.twoFactor, ok
}

// TwoFactorRequired is the error for a member whose session was not signed in
// with a second factor, in a workspace that requires one.
func TwoFactorRequired() error {
	return kernel.ForbiddenWithCode(kernel.CodeTwoFactorRequired,
		"This workspace requires two-factor authentication. Set up an authenticator app or a passkey in your account, then sign in with it.")
}

// CheckTwoFactor refuses a request without two factors when the workspace
// requires them. Require applies it; call it directly only where the role is
// read some other way.
func CheckTwoFactor(ctx context.Context, required bool) error {
	if !required {
		return nil
	}
	if twoFactor, marked := TwoFactorFrom(ctx); marked && !twoFactor {
		return TwoFactorRequired()
	}
	return nil
}
