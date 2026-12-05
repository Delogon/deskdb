package auth

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Actor is the signed-in user a request acts for.
type Actor struct {
	UserID uuid.UUID
	// SessionID is the session the request came with. It is zero for a
	// request made with an API token, whose id is in TokenID instead.
	SessionID uuid.UUID
	TokenID   uuid.UUID
	Email     string
	Name      string
	IsAdmin   bool
	// Methods are how the session was signed in, such as "password+totp".
	// TwoFactor is true when they were two factors, or a passkey that
	// verified the person. A token takes TwoFactor from the session that
	// created it. (A string, so an Actor stays comparable.)
	Methods   string
	TwoFactor bool
	// AuthenticatedAt is when the person last proved who they are in this
	// session. Sensitive actions need it to be recent.
	AuthenticatedAt time.Time
	// EnrolmentRequired is true for an instance admin without a second
	// factor while the instance requires one (M5-S11): the session may only
	// set a factor up, or sign out.
	EnrolmentRequired bool
}

// ViaToken reports whether the request was made with an API token.
func (a Actor) ViaToken() bool { return a.TokenID != uuid.Nil }

type actorKey struct{}

// WithActor stores the actor in a context.
func WithActor(ctx context.Context, actor Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, actor)
}

// Assured is ctx marked with how the actor's credential was signed in, for
// work that checks access outside a request, such as a realtime connection.
func Assured(ctx context.Context, actor Actor) context.Context {
	return authz.WithAuthentication(ctx, actor.TwoFactor)
}

// ActorFrom returns the actor of the request and whether there is one.
func ActorFrom(ctx context.Context) (Actor, bool) {
	actor, ok := ctx.Value(actorKey{}).(Actor)
	return actor, ok
}

// ProtectedOperation, the mark of an endpoint that needs a session, goes with
// a gate in httpx that runs before the request body is read. Only this
// package knows how to tell a signed-in request from another, so it answers
// the gate's question.
func init() {
	httpx.HasSession = func(ctx context.Context) bool {
		_, ok := ActorFrom(ctx)
		return ok
	}
}

// Protected wraps an endpoint handler so that it runs only for a signed-in
// user. Any other caller receives 401 and the handler is never entered, so an
// endpoint cannot forget its check. httpx turns such a caller away even
// earlier, before the request body is read; this is the line behind it.
func Protected[I any, O any](next func(ctx context.Context, input *I, actor Actor) (*O, error)) func(context.Context, *I) (*O, error) {
	return func(ctx context.Context, input *I) (*O, error) {
		actor, ok := ActorFrom(ctx)
		if !ok {
			return nil, httpx.Err(kernel.Unauthorized())
		}
		return next(ctx, input, actor)
	}
}

// SessionOnly is Protected for an endpoint an API token must not reach:
// managing tokens, signing out, account and sign-in management, or creating a
// workspace (opening a realtime connection is open to tokens). A token's owner does these in the web app.
func SessionOnly[I any, O any](next func(ctx context.Context, input *I, actor Actor) (*O, error)) func(context.Context, *I) (*O, error) {
	return Protected(func(ctx context.Context, input *I, actor Actor) (*O, error) {
		if actor.ViaToken() {
			return nil, httpx.Err(kernel.Forbidden("API tokens cannot do this. Sign in to the web app instead."))
		}
		return next(ctx, input, actor)
	})
}
