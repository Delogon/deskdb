package httpx

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
)

// HasSession reports whether a request context carries a signed-in user. The
// auth module sets it, because only it knows how a session is resolved.
var HasSession func(context.Context) bool

// Operation returns an operation with the defaults every endpoint shares: a
// stable id, a summary, and the error statuses a client should expect.
func Operation(method, path, id, summary string) huma.Operation {
	return huma.Operation{
		Method:      method,
		Path:        path,
		OperationID: id,
		Summary:     summary,
		Errors:      []int{http.StatusUnprocessableEntity},
	}
}

// ProtectedOperation is Operation for an endpoint that needs a signed-in user,
// with a session or an API token. The operation is marked as such, and
// Register turns away anyone without a credential before the request is read
// any further.
func ProtectedOperation(method, path, id, summary string) huma.Operation {
	op := Operation(method, path, id, summary)
	op.Security = []map[string][]string{{"session": {}}, {"token": {}}}
	op.Errors = append([]int{http.StatusUnauthorized, http.StatusTooManyRequests}, op.Errors...)
	return op
}

// SessionOperation is ProtectedOperation for an endpoint that only a session
// may call, never an API token. Its handler is wrapped in auth.SessionOnly.
func SessionOperation(method, path, id, summary string) huma.Operation {
	op := ProtectedOperation(method, path, id, summary)
	op.Security = []map[string][]string{{"session": {}}}
	op.Errors = append([]int{http.StatusForbidden}, op.Errors...)
	return op
}

// NoContent is the output of an endpoint that answers with a status code only.
type NoContent struct{}

// Register calls huma.Register with the operation and handler. An operation
// without a tag is filed under the part of the API its path names.
func Register[I any, O any](s *Server, op huma.Operation, handler func(ctx context.Context, input *I) (*O, error)) {
	if len(op.Tags) == 0 {
		op.Tags = []string{tagFor(op.Path)}
	}
	if len(op.Security) > 0 {
		op.Middlewares = append(op.Middlewares, refuseAnonymous)
	}
	huma.Register(s.API(), op, handler)
}

// refuseAnonymous answers a protected operation with 401 before its body is
// read or validated. A caller without a session is told to sign in, whatever
// else is wrong with its request; the handler's own check remains behind it.
func refuseAnonymous(ctx huma.Context, next func(huma.Context)) {
	if HasSession == nil || HasSession(ctx.Context()) {
		next(ctx)
		return
	}
	body := problem{Title: http.StatusText(http.StatusUnauthorized), Status: http.StatusUnauthorized, Detail: "Sign in to continue."}
	if info := InfoFromContext(ctx.Context()); info != nil {
		body.RequestID = info.ID
	}
	ctx.SetHeader("Content-Type", "application/problem+json")
	ctx.SetStatus(http.StatusUnauthorized)
	_ = json.NewEncoder(ctx.BodyWriter()).Encode(body)
}

// tagFor names the part of the API a path belongs to, for the reference.
func tagFor(path string) string {
	rest := strings.TrimPrefix(path, APIPrefix+"/")
	first, _, _ := strings.Cut(rest, "/")
	switch {
	case first == "automations" || strings.Contains(rest, "/automations"):
		return "Automations"
	case strings.Contains(rest, "/attachments"):
		return "Attachments"
	case strings.Contains(rest, "/records") && !strings.Contains(rest, "/trash/"):
		return "Records"
	case strings.HasSuffix(rest, "/import") || strings.Contains(rest, "/import/") || strings.HasSuffix(rest, "/export") ||
		strings.HasSuffix(rest, "/template"):
		return "Import and export"
	case first == "fields" || strings.Contains(rest, "/fields"):
		return "Fields"
	case first == "views" || strings.Contains(rest, "/views"):
		return "Views"
	case first == "trash" || strings.Contains(rest, "/trash"):
		return "Trash"
	case first == "forms":
		return "Public forms"
	case first == "notifications":
		return "Notifications"
	case first == "tokens":
		return "API tokens"
	case first == "auth" || first == "setup":
		return "Account"
	case first == "realtime":
		return "Realtime"
	case first == "tables":
		return "Tables"
	case first == "bases":
		return "Bases"
	case strings.Contains(rest, "/members") || strings.HasSuffix(rest, "/leave") ||
		first == "invitations" || strings.Contains(rest, "/invitation"):
		return "Members"
	case first == "workspaces":
		return "Workspaces"
	default:
		return "Other"
	}
}
