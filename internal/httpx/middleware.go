package httpx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/metrics"
)

// RequestInfo identifies one request. Identity middleware fills in the user
// once it has resolved the session, so the access log can include it.
type RequestInfo struct {
	ID       string
	ClientIP string
	// PeerIP is the direct peer of the connection, before any forwarding
	// header is considered: the proxy itself when there is one.
	PeerIP    string
	UserAgent string
	UserID    uuid.UUID
	HasUser   bool
	route     atomic.Pointer[string]
}

// SetRoute records the matched low-cardinality route template for metrics.
func (info *RequestInfo) SetRoute(pattern string) {
	if info == nil || pattern == "" {
		return
	}
	info.route.Store(&pattern)
}

// Route returns the matched low-cardinality route template, if recorded.
func (info *RequestInfo) Route() string {
	if info == nil {
		return ""
	}
	if p := info.route.Load(); p != nil {
		return *p
	}
	return ""
}

type infoKey struct{}

// Info returns the request's record. It is nil only for requests that bypassed
// the middleware, as in some tests.
func Info(r *http.Request) *RequestInfo {
	info, _ := r.Context().Value(infoKey{}).(*RequestInfo)
	return info
}

// InfoFromContext is Info for a context, for code that no longer has the request.
func InfoFromContext(ctx context.Context) *RequestInfo {
	info, _ := ctx.Value(infoKey{}).(*RequestInfo)
	return info
}

// SetUser records who is making the request.
func (info *RequestInfo) SetUser(id uuid.UUID) {
	if info == nil {
		return
	}
	info.UserID, info.HasUser = id, true
}

// RequestID gives every request an identifier that is echoed to the client and
// included in its log line, so a reported error can be found again.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-Id")
		if !validRequestID(id) {
			id = newRequestID()
		}
		info := &RequestInfo{ID: id, UserAgent: r.UserAgent()}
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), infoKey{}, info)))
	})
}

func validRequestID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func newRequestID() string {
	var b [16]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		// crypto/rand only fails when the operating system refuses entropy.
		panic("httpx: cannot generate request id: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// Recover turns a panic into a 500 response and a log entry with the stack.
func Recover(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				rec := recover()
				if rec == nil {
					return
				}
				if rec == http.ErrAbortHandler {
					// The caller aborted on purpose, for example a vanished client.
					panic(rec)
				}
				id := ""
				if info := Info(r); info != nil {
					id = info.ID
				}
				log.Error("panic while handling request",
					"request_id", id, "method", r.Method, "path", r.URL.Path, "panic", rec,
					"stack", string(debug.Stack()))
				WriteProblem(w, r, http.StatusInternalServerError, "Internal Server Error",
					"The server could not process the request.")
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// statusWriter remembers the status code and size for the access log.
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytes += n
	return n, err
}

// Unwrap exposes the writer underneath, as http.ResponseController expects.
// Without it a WebSocket upgrade could not hijack the connection.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// oauthRequests is the path of the OAuth consent API, whose next segment
// is a pending request's id: the route pattern is logged instead.
const oauthRequests = APIPrefix + "/oauth/requests/"

func redactOAuthRequest(path string) string {
	rest, ok := strings.CutPrefix(path, oauthRequests)
	if !ok {
		return path
	}
	if _, action, more := strings.Cut(rest, "/"); more {
		return oauthRequests + "{requestId}/" + action
	}
	return oauthRequests + "{requestId}"
}

// Log writes one line per request. Successful health checks and static files
// are left out, because they would drown everything else.
func Log(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			sw := &statusWriter{ResponseWriter: w}
			next.ServeHTTP(sw, r)

			status := sw.status
			quiet := (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
				(r.URL.Path == "/healthz" || r.URL.Path == "/readyz" || r.URL.Path == "/metrics" || strings.HasPrefix(r.URL.Path, "/assets/"))
			if quiet && status < 400 {
				return
			}
			path := r.URL.Path
			if strings.HasPrefix(path, "/shared/") {
				path = "/shared/{token}"
			}
			path = redactOAuthRequest(path)
			attrs := []any{
				"method", r.Method, "path", path, "status", status,
				"bytes", sw.bytes, "duration_ms", time.Since(start).Milliseconds(),
			}
			level := slog.LevelInfo
			if status >= 500 {
				level = slog.LevelError
			} else if status >= 400 {
				level = slog.LevelWarn
			}
			if info := Info(r); info != nil {
				attrs = append(attrs, "request_id", info.ID, "client_ip", info.ClientIP)
				if info.HasUser {
					attrs = append(attrs, "user_id", info.UserID)
				}
			}
			log.Log(r.Context(), level, "request", attrs...)
		})
	}
}

// ClientIP works out the address a request really came from. Forwarding headers
// are honoured only when the direct peer is a trusted proxy; otherwise any
// client could claim any address.
func ClientIP(trusted []netip.Prefix) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if info := Info(r); info != nil {
				info.ClientIP = resolveClientIP(r, trusted)
				info.PeerIP = peerIP(r)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// peerIP is the address of the direct peer, or "" when it is not an IP.
func peerIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return ""
	}
	return addr.Unmap().String()
}

func resolveClientIP(r *http.Request, trusted []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		// Not an IP, for example a Unix socket. Report it as it is.
		return host
	}
	peer = peer.Unmap()
	if len(trusted) == 0 || !isTrusted(peer, trusted) {
		return peer.String()
	}

	// Walk the forwarded chain from the server side. The first address that is
	// not itself a trusted proxy is the client.
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		candidate, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		peer = candidate.Unmap()
		if !isTrusted(peer, trusted) {
			break
		}
	}
	return peer.String()
}

func isTrusted(addr netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// SecurityHeaders adds the headers every response carries. The Content
// Security Policy is set where the HTML is served, in the webui package.
func SecurityHeaders(https bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("Cross-Origin-Opener-Policy", "same-origin")
			h.Set("Cross-Origin-Resource-Policy", "same-origin")
			h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
			if https {
				h.Set("Strict-Transport-Security", "max-age=31536000")
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ObserveMetrics records HTTP request counts, latencies, and in-flight gauges
// using low-cardinality route labels.
func ObserveMetrics(m *metrics.Metrics) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			m.IncInFlight()
			sw := &statusWriter{ResponseWriter: w}
			defer func() {
				m.DecInFlight()
				status := sw.status
				if status == 0 {
					status = http.StatusOK
				}
				m.ObserveHTTP(r.Method, routeLabel(r), status, time.Since(start))
			}()
			next.ServeHTTP(sw, r)
		})
	}
}

// routeLabel maps a request to a strictly bounded low-cardinality Prometheus label.
func routeLabel(r *http.Request) string {
	if info := Info(r); info != nil {
		if route := info.Route(); route != "" {
			return route
		}
	}
	switch r.URL.Path {
	case "/healthz", "/readyz", "/metrics", "/api/v1/realtime", "/api/openapi.json", "/api/openapi.yaml":
		return r.URL.Path
	}
	if strings.HasPrefix(r.URL.Path, "/assets/") {
		return "/assets/*"
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		return "/api/unmatched"
	}
	return "/"
}
