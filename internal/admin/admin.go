// Package admin is the instance administration API behind the admin panel
// (web/src/pages/admin): settings, users, workspaces and quotas. docs/ADMIN.md
// describes what an instance admin can do.
//
// Who may use it is decided in one place, guard below, for every route under
// /api/v1/admin: an instance admin (users.is_admin) signed in with a session.
// Everybody else, including an admin's API token, is told the route does not
// exist (404, not 403), before the request is even read. Anonymous callers
// get the usual 401.
//
// Later admin features (backups, operations, the scorecard) add their routes
// with Register in their own package and use this package's Guard, so the one
// check stays the one check.
package admin

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/mail"
	"github.com/Delogon/deskdb/internal/quota"
	"github.com/Delogon/deskdb/internal/settings"
)

// Service implements the admin API.
type Service struct {
	pool     *pgxpool.Pool
	auth     *auth.Service
	settings *settings.Store
	quota    *quota.Service
	mail     *mail.Service
}

// Options are what New needs.
type Options struct {
	Pool     *pgxpool.Pool
	Auth     *auth.Service
	Settings *settings.Store
	Quota    *quota.Service
	Mail     *mail.Service
}

// New creates the service.
func New(o Options) *Service {
	return &Service{pool: o.Pool, auth: o.Auth, settings: o.Settings, quota: o.Quota, mail: o.Mail}
}

// Path is the prefix of every admin route.
const Path = httpx.APIPrefix + "/admin"

// Operation is httpx.SessionOperation for an admin route. It hides the route
// from anyone who is not an instance admin before the request is read.
func Operation(method, path, id, summary string) huma.Operation {
	op := httpx.SessionOperation(method, path, id, summary)
	op.Errors = append(op.Errors, http.StatusNotFound)
	op.Middlewares = append(op.Middlewares, hideFromNonAdmins)
	return op
}

// Guard wraps the handler of an admin route. It is the check behind
// Operation's middleware, so a route cannot forget it.
func Guard[I any, O any](next func(ctx context.Context, input *I, actor auth.Actor) (*O, error)) func(context.Context, *I) (*O, error) {
	return auth.Protected(func(ctx context.Context, input *I, actor auth.Actor) (*O, error) {
		if !isAdmin(actor) {
			return nil, httpx.Err(errHidden())
		}
		return next(ctx, input, actor)
	})
}

func isAdmin(actor auth.Actor) bool { return actor.IsAdmin && !actor.ViaToken() }

func errHidden() error { return kernel.NotFound("page") }

// hideFromNonAdmins answers 404 to a signed-in caller who may not use the
// admin API, before the body is read or validated.
func hideFromNonAdmins(ctx huma.Context, next func(huma.Context)) {
	actor, ok := auth.ActorFrom(ctx.Context())
	if !ok || isAdmin(actor) {
		next(ctx) // an anonymous caller gets the 401 of any protected route
		return
	}
	body := map[string]any{"title": http.StatusText(http.StatusNotFound), "status": http.StatusNotFound, "detail": "page not found"}
	if info := httpx.InfoFromContext(ctx.Context()); info != nil {
		body["request_id"] = info.ID
	}
	ctx.SetHeader("Content-Type", "application/problem+json")
	ctx.SetStatus(http.StatusNotFound)
	_ = json.NewEncoder(ctx.BodyWriter()).Encode(body)
}
