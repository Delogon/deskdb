package httpx

import (
	"encoding/json"
	"github.com/Delogon/deskdb/internal/kernel"
	"net/http"
	"strings"
)

// Read-only mode (M5-S08). When the disk is nearly full the instance refuses
// every change with a 503 problem of type ProblemReadOnly, which the web app
// shows as a banner. Reads, sign-in and what an admin needs to recover go on.

// ProblemReadOnly is the type of the 503 problem a write gets in read-only
// mode. A client can act on it: show that the instance is read-only and that
// retrying later (the mode ends by itself) is all that helps.
const ProblemReadOnly = ProblemTypePrefix + "read-only"

// WriteGate says whether the instance is read-only.
type WriteGate interface {
	ReadOnly() bool
}

// ReadOnlyExempt lists the operations that still work in read-only mode, as
// "METHOD path" with the path as the API description writes it. Each is one of:
//
//   - sign-in, second factor and sign-out, so that an admin can get in and
//     out (the sessions are tiny writes the database accepts below the line);
//   - POSTs that only read (a query of records, a ticket for a download or a
//     live connection, a passkey challenge);
//   - what an admin needs to recover: releasing the ballast, choosing another
//     place for backups and running one, acknowledging the alert, discarding
//     a job and changing the log level.
//
// Everything else that is not GET, HEAD or OPTIONS is refused. A test walks
// the API description and checks both lists, so a new write route is refused
// without anyone adding it here, and a renamed exempt route is noticed.
var ReadOnlyExempt = []string{
	"POST /api/v1/auth/sign-in",
	"POST /api/v1/auth/sign-in/second-factor",
	"POST /api/v1/auth/sign-in/second-factor/passkey",
	"POST /api/v1/auth/passkey/options",
	"POST /api/v1/auth/passkey/sign-in",
	"POST /api/v1/auth/proxy/sign-in",
	"POST /api/v1/auth/sign-out",
	"POST /api/v1/auth/reauthenticate",
	"POST /api/v1/auth/reauthenticate/options",

	"POST /api/v1/tables/{tableId}/records/query",
	"POST /api/v1/tables/{tableId}/records/groups",
	"POST /api/v1/tables/{tableId}/records/summaries",
	"POST /api/v1/tables/{tableId}/records/aggregate",
	"POST /api/v1/pages/{pageId}/data",
	"POST /api/v1/realtime/tickets",
	"POST /api/v1/tables/{tableId}/records/{recordId}/fields/{fieldId}/attachments/ticket",
	"POST /api/v1/comments/{commentId}/attachments/{attachmentId}/ticket",

	"POST /api/v1/admin/ballast/release",
	"PUT /api/v1/admin/backups/settings",
	"POST /api/v1/admin/backups/runs",
	"POST /api/v1/admin/alerts/{alertId}/acknowledge",
	"DELETE /api/v1/admin/jobs/{jobId}",
	"PUT /api/v1/admin/log-levels",
}

// readOnlyPrefix limits the mode to the JSON API: the web app's files, the
// realtime socket and the CSP report endpoint are not changes to the data.
const readOnlyPrefix = "/api/"

type exemptRoute struct {
	method string
	parts  []string
}

func parseExempt(patterns []string) []exemptRoute {
	out := make([]exemptRoute, 0, len(patterns))
	for _, p := range patterns {
		method, path, _ := strings.Cut(p, " ")
		out = append(out, exemptRoute{method, strings.Split(strings.Trim(path, "/"), "/")})
	}
	return out
}

func (e exemptRoute) matches(method string, parts []string) bool {
	if e.method != method || len(e.parts) != len(parts) {
		return false
	}
	for i, want := range e.parts {
		if strings.HasPrefix(want, "{") {
			if parts[i] == "" {
				return false
			}
			continue
		}
		if want != parts[i] {
			return false
		}
	}
	return true
}

// IsReadOnlyExempt reports whether a request still works in read-only mode.
func IsReadOnlyExempt(method, path string) bool {
	return exempt(exemptRoutes, method, path)
}

var exemptRoutes = parseExempt(ReadOnlyExempt)

func exempt(routes []exemptRoute, method, path string) bool {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for _, e := range routes {
		if e.matches(method, parts) {
			return true
		}
	}
	return false
}

// refusedInReadOnly says whether a request is a change that read-only mode
// refuses.
func refusedInReadOnly(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	if !strings.HasPrefix(r.URL.Path, readOnlyPrefix) {
		return false
	}
	return !IsReadOnlyExempt(r.Method, r.URL.Path)
}

// ReadOnlyGuard refuses changes while the gate says the instance is read-only.
func ReadOnlyGuard(gate WriteGate) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if gate != nil && gate.ReadOnly() && refusedInReadOnly(r) {
				writeReadOnly(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

const (
	readOnlyDetailEN = "The server is almost out of disk space, so it is read-only for now. Nothing was changed. Reading still works; try again later, or ask an administrator to free up disk space."
	readOnlyDetailDE = "Auf dem Server ist fast kein Speicherplatz mehr frei, deshalb ist er vorübergehend schreibgeschützt. Es wurde nichts geändert. Lesen funktioniert weiterhin; versuchen Sie es später erneut oder bitten Sie eine Administratorin oder einen Administrator, Speicherplatz zu schaffen."
)

// ReadOnlyMessage is what a write refused in read-only mode says, in English,
// for callers outside HTTP such as the MCP tools.
const ReadOnlyMessage = readOnlyDetailEN

func writeReadOnly(w http.ResponseWriter, r *http.Request) {
	title, detail := http.StatusText(http.StatusServiceUnavailable), readOnlyDetailEN
	if kernel.LangFromAccept(r.Header.Get("Accept-Language")) == "de" {
		title, detail = statusTitlesDE[http.StatusServiceUnavailable], readOnlyDetailDE
	}
	body := problem{Type: ProblemReadOnly, Title: title, Status: http.StatusServiceUnavailable, Detail: detail}
	if info := Info(r); info != nil {
		body.RequestID = info.ID
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", "60")
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(body)
}

// SetWriteGate makes the server refuse changes while the gate is read-only.
// Call it before Build.
func (s *Server) SetWriteGate(g WriteGate) { s.gate = g }
