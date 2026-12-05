package httpx

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Delogon/deskdb/internal/kernel"
)

// ProblemTypePrefix starts the type of a problem a client can act on.
const ProblemTypePrefix = "urn:deskdb:problem:"

// problem is an RFC 9457 problem details response. request_id is an extension
// that lets a client quote the failing request.
type problem struct {
	Type      string           `json:"type,omitempty"`
	Title     string           `json:"title"`
	Status    int              `json:"status"`
	Detail    string           `json:"detail,omitempty"`
	RequestID string           `json:"request_id,omitempty"`
	Errors    []*problemDetail `json:"errors,omitempty"`
}

type problemDetail struct {
	Message  string `json:"message"`
	Location string `json:"location,omitempty"`
}

// WriteProblem sends a problem details response.
func WriteProblem(w http.ResponseWriter, r *http.Request, status int, title, detail string) {
	WriteProblemType(w, r, status, "", title, detail)
}

// WriteProblemType sends a problem details response with a problem type a
// client can act on, such as ProblemTypePrefix + kernel.CodeReauthenticate.
func WriteProblemType(w http.ResponseWriter, r *http.Request, status int, typ, title, detail string) {
	body := problem{Type: typ, Title: title, Status: status, Detail: detail}
	if info := Info(r); info != nil {
		body.RequestID = info.ID
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// errorLog receives the cause of every 500 sent to a client. The client never
// sees it, so the log is the only place to look.
var errorLog = slog.Default()

// InstallErrorHooks routes Huma's error creation through one place.
//
// Huma asks NewError for the error value it writes. For client mistakes the
// details are kept, because they describe the client's own input. For server
// faults the cause is logged with the request id and replaced by a generic
// message, so nothing internal leaks out.
//
// A handler that returns one of the kernel's error types without converting it
// first reaches this hook as a 500. It is still answered with its proper
// status, so forgetting the conversion cannot turn a "not found" into a
// server error.
func InstallErrorHooks(log *slog.Logger) {
	errorLog = log
	huma.NewError = func(status int, msg string, errs ...error) huma.StatusError {
		return newError(nil, status, msg, errs...)
	}
	huma.NewErrorWithContext = func(ctx huma.Context, status int, msg string, errs ...error) huma.StatusError {
		return newError(ctx, status, msg, errs...)
	}
}

func newError(ctx huma.Context, status int, msg string, errs ...error) huma.StatusError {
	if status < http.StatusInternalServerError {
		out := &huma.ErrorModel{Status: status, Title: http.StatusText(status), Detail: msg}
		for _, e := range errs {
			out.Add(e)
		}
		return out
	}

	for _, e := range errs {
		if out := fromKernel(e); out != nil {
			if seconds, ok := retryAfterSeconds(e); ok && ctx != nil {
				ctx.SetHeader("Retry-After", strconv.Itoa(seconds))
			}
			return out
		}
	}

	attrs := []any{"status", status, "detail", msg}
	if ctx != nil {
		if info := InfoFromContext(ctx.Context()); info != nil {
			attrs = append(attrs, "request_id", info.ID)
		}
	}
	for _, e := range errs {
		attrs = append(attrs, "cause", e)
	}
	errorLog.Error("server error while handling request", attrs...)
	return internalServerError()
}

func internalServerError() *huma.ErrorModel {
	return &huma.ErrorModel{
		Status: http.StatusInternalServerError,
		Title:  http.StatusText(http.StatusInternalServerError),
		Detail: "The server could not process the request.",
	}
}

// fromKernel converts an error of one of the kernel's types into problem
// details. It returns nil for anything else.
func fromKernel(err error) *huma.ErrorModel {
	var (
		notFound     *kernel.NotFoundError
		invalid      *kernel.InvalidError
		unauthorized *kernel.UnauthorizedError
		conflict     *kernel.ConflictError
		forbidden    *kernel.ForbiddenError
		rejected     *kernel.RejectedError
		tooMany      *kernel.TooManyError
	)
	out := &huma.ErrorModel{}
	switch {
	case errors.As(err, &notFound):
		out.Status, out.Title, out.Detail = http.StatusNotFound, http.StatusText(http.StatusNotFound), notFound.Error()
	case errors.As(err, &invalid):
		out.Status, out.Title, out.Detail = http.StatusUnprocessableEntity, http.StatusText(http.StatusUnprocessableEntity), invalid.Reason
		out.Errors = []*huma.ErrorDetail{{Message: invalid.Reason, Location: invalid.Field}}
		if invalid.Code != "" {
			out.Type = ProblemTypePrefix + invalid.Code
		}
	case errors.As(err, &unauthorized):
		out.Status, out.Title, out.Detail = http.StatusUnauthorized, http.StatusText(http.StatusUnauthorized), "Sign in to continue."
	case errors.As(err, &rejected):
		out.Status, out.Title, out.Detail = http.StatusUnauthorized, http.StatusText(http.StatusUnauthorized), rejected.Reason
	case errors.As(err, &forbidden):
		out.Status, out.Title, out.Detail = http.StatusForbidden, http.StatusText(http.StatusForbidden), forbidden.Reason
		if forbidden.Code != "" {
			out.Type = ProblemTypePrefix + forbidden.Code
		}
	case errors.As(err, &conflict):
		out.Status, out.Title, out.Detail = http.StatusConflict, http.StatusText(http.StatusConflict), conflict.Reason
	case errors.As(err, &tooMany):
		out.Status, out.Title, out.Detail = http.StatusTooManyRequests, http.StatusText(http.StatusTooManyRequests), tooMany.Error()
	default:
		return nil
	}
	return out
}

func retryAfterSeconds(err error) (int, bool) {
	var tooMany *kernel.TooManyError
	if !errors.As(err, &tooMany) {
		return 0, false
	}
	return max(1, int(tooMany.RetryAfter.Round(time.Second)/time.Second)), true
}

// Err converts a module's error into the value a handler returns. Errors of
// the kernel's own types become problem details with the right status. Any
// other error becomes a generic 500; its cause goes to the log.
func Err(err error) error {
	if err == nil {
		return nil
	}
	var se huma.StatusError
	if errors.As(err, &se) {
		return err
	}
	if out := fromKernel(err); out != nil {
		if seconds, ok := retryAfterSeconds(err); ok {
			return huma.ErrorWithHeaders(out, http.Header{"Retry-After": {strconv.Itoa(seconds)}})
		}
		return out
	}
	errorLog.Error("unhandled error", "cause", err)
	return internalServerError()
}
