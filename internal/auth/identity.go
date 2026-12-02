package auth

import (
	"context"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// Actor is the signed-in user a request acts for.
type Actor struct {
	UserID    uuid.UUID
	SessionID uuid.UUID
	Email     string
	Name      string
	IsAdmin   bool
}

type actorKey struct{}

// WithActor stores the actor in a context.
func WithActor(ctx context.Context, actor Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, actor)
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
