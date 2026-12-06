package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/ratelimit"
	"github.com/Delogon/deskdb/internal/settings"
)

// Lifetimes (docs/OAUTH.md).
const (
	requestTTL     = 10 * time.Minute
	codeTTL        = 60 * time.Second
	accessTTL      = time.Hour
	refreshTTL     = 30 * 24 * time.Hour
	unusedClientTT = 24 * time.Hour
	// unconnectedClientTTL is how long a client that never got a connection
	// is kept: long enough to finish a sign-in, short enough that a flood of
	// registrations or document addresses is gone within the hour.
	unconnectedClientTTL = time.Hour
)

// Bounds.
const (
	// maxClientsPerKind caps the stored clients of each registration kind
	// (metadata, dynamic), so registration cannot fill the database and a
	// flood of one kind leaves the other working. Blocked clients do not
	// count. Clients that never connect expire after an hour.
	maxClientsPerKind = 500
	// maxBody bounds the body of the token, revoke and register endpoints.
	maxBody = 16 << 10
	// retiredRefreshKept is how many rotated-out refresh tokens of a
	// connection are remembered to recognise a reuse.
	retiredRefreshKept = 50
)

// Paths outside the API.
const (
	PathAuthorize      = "/oauth/authorize"
	PathToken          = "/oauth/token"
	PathRegister       = "/oauth/register"
	PathRevoke         = "/oauth/revoke"
	PathConsent        = "/oauth/consent"
	PathASMetadata     = "/.well-known/oauth-authorization-server"
	PathPRMetadata     = "/.well-known/oauth-protected-resource"
	PathPRMetadataMCP  = "/.well-known/oauth-protected-resource/mcp"
	mcpPath            = "/mcp"
	KeyEnabled         = "oauth.enabled"
	keyMCPEnabled      = "mcp.enabled"
	settingDescription = "Let hosted AI apps such as claude.ai and ChatGPT connect to /mcp by signing in with OAuth: " +
		"each person approves an app on a consent screen, for the bases and capabilities they choose. " +
		"Needs DESKDB_PUBLIC_ORIGIN on https and MCP switched on. Switching it off ends every connected app."
)

// Doer sends an HTTP request. The guarded outbound client is the real one.
type Doer interface {
	Do(*http.Request) (*http.Response, error)
}

// Settings reads the instance settings.
type Settings interface {
	Bool(ctx context.Context, key string) (bool, error)
}

// Options builds a Server.
type Options struct {
	Pool     *pgxpool.Pool
	Settings Settings
	// PublicOrigin is the instance's origin, which is the issuer.
	PublicOrigin string
	// Fetch fetches client metadata documents. It must be the SSRF-guarded
	// outbound client, with its own time and size limits.
	Fetch Doer
	Log   *slog.Logger
}

// Server is the authorization server.
type Server struct {
	pool     *pgxpool.Pool
	settings Settings
	issuer   string
	resource string
	fetch    Doer
	log      *slog.Logger
	// fetching bounds how many metadata documents are fetched at once.
	fetching chan struct{}
	// guard remembers failed fetches and runs one fetch per host at a time.
	guard *fetchGuard

	authorizeLimit, registerLimit, tokenLimit *ratelimit.Limiter
}

// New builds the server. Nothing is served until oauth.enabled is on.
func New(opts Options) *Server {
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	issuer := strings.TrimRight(opts.PublicOrigin, "/")
	resource := issuer + mcpPath
	if c, err := canonicalResource(resource); err == nil {
		resource = c
	}
	return &Server{
		pool: opts.Pool, settings: opts.Settings, fetch: opts.Fetch, log: opts.Log,
		issuer:   issuer,
		resource: resource,
		fetching: make(chan struct{}, 4),
		guard:    newFetchGuard(),
		// Per client address. Hosted clients share addresses, so the token
		// endpoint allows more than a person's browser needs.
		authorizeLimit: ratelimit.New(30, 10),
		registerLimit:  ratelimit.New(10, 5),
		tokenLimit:     ratelimit.New(120, 30),
	}
}

// Issuer is the issuer identifier: the public origin.
func (s *Server) Issuer() string { return s.issuer }

// Resource is the canonical URI of /mcp, the one resource tokens are for.
func (s *Server) Resource() string { return s.resource }

// DefineSettings declares oauth.enabled. Turning it on needs an https public
// origin and MCP on; both are also checked on every request.
func DefineSettings(store *settings.Store, publicOrigin string) {
	store.Define(settings.Def{
		Key: KeyEnabled, Kind: settings.KindBool, Default: false, Description: settingDescription,
		Check: func(v any) (any, error) {
			on, _ := v.(bool)
			if !on {
				return v, nil
			}
			if !strings.HasPrefix(publicOrigin, "https://") {
				return nil, kernel.Invalid("OAuth needs the instance on https: set DESKDB_PUBLIC_ORIGIN to an https address first.")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			mcpOn, err := store.Bool(ctx, keyMCPEnabled)
			if err != nil {
				return nil, err
			}
			if !mcpOn {
				return nil, kernel.Invalid("OAuth is for the MCP endpoint: switch MCP on (mcp.enabled) first.")
			}
			return v, nil
		},
	})
}

// on reports whether OAuth works now: switched on, MCP on, issuer on https.
func (s *Server) on(ctx context.Context) bool {
	if s == nil || s.settings == nil || !strings.HasPrefix(s.issuer, "https://") {
		return false
	}
	on, err := s.settings.Bool(ctx, KeyEnabled)
	if err != nil || !on {
		return false
	}
	mcpOn, err := s.settings.Bool(ctx, keyMCPEnabled)
	return err == nil && mcpOn
}

// switchedOff reports whether an admin has switched OAuth off (or never on).
// MCP being off pauses OAuth; only this ends connections.
func (s *Server) switchedOff(ctx context.Context) (bool, error) {
	on, err := s.settings.Bool(ctx, KeyEnabled)
	return !on, err
}

// Gate is the auth.OAuthGate: an OAuth access token works while OAuth is on
// and only for this instance's /mcp.
func (s *Server) Gate(ctx context.Context, resource string) bool {
	return s.on(ctx) && sameResource(resource, s.resource)
}

// Challenge is the WWW-Authenticate value of a 401 from /mcp: it points at
// the protected resource metadata while OAuth is on (RFC 9728 section 5.1).
func (s *Server) Challenge(r *http.Request) string {
	if !s.on(r.Context()) {
		return "Bearer"
	}
	return `Bearer resource_metadata="` + s.issuer + PathPRMetadataMCP + `"`
}

// Register mounts the endpoints outside the JSON API, as /mcp is mounted:
// with the per-address limit, the body limit and the request timeout.
func (s *Server) Register(srv *httpx.Server) {
	srv.HandleProtected(PathAuthorize, s.gated(s.authorize))
	srv.HandleProtected(PathToken, s.gated(s.token))
	srv.HandleProtected(PathRegister, s.gated(s.register))
	srv.HandleProtected(PathRevoke, s.gated(s.revoke))
	srv.HandleProtected(PathASMetadata, s.gated(s.serverMetadata))
	srv.HandleProtected(PathPRMetadata, s.gated(s.resourceMetadata))
	srv.HandleProtected(PathPRMetadataMCP, s.gated(s.resourceMetadata))
}

// gated answers 404 while OAuth is off, like /mcp while MCP is off.
func (s *Server) gated(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.on(r.Context()) {
			httpx.WriteProblem(w, r, http.StatusNotFound, "Not Found", "Not found.")
			return
		}
		h(w, r)
	})
}

// limited takes a token of l for the client address, answering 429 when
// there is none.
func limited(w http.ResponseWriter, r *http.Request, l *ratelimit.Limiter) bool {
	key := "unknown"
	if info := httpx.Info(r); info != nil {
		key = limitKey(info.ClientIP)
	}
	ok, retry := l.Allow(key)
	if ok {
		return false
	}
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int(retry.Round(time.Second)/time.Second))))
	httpx.WriteProblem(w, r, http.StatusTooManyRequests, "Too Many Requests", "Too many requests. Try again later.")
	return true
}

// limitKey is the rate limit key of a client address: an IPv6 address
// counts by its /64, which one subscriber usually holds whole, so walking
// through the addresses of a network does not give fresh limits.
func limitKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	a = a.Unmap()
	if a.Is4() {
		return a.String()
	}
	p, err := a.WithZone("").Prefix(64)
	if err != nil {
		return ip
	}
	return p.String()
}

// oauthError is an error answer of the token, revoke and register endpoints
// (RFC 6749 section 5.2, RFC 7591 section 3.2.2).
type oauthError struct {
	status int
	code   string
	desc   string
}

func (e *oauthError) Error() string { return e.code + ": " + e.desc }

func errInvalidRequest(desc string) *oauthError {
	return &oauthError{http.StatusBadRequest, "invalid_request", desc}
}

func errInvalidGrant(desc string) *oauthError {
	return &oauthError{http.StatusBadRequest, "invalid_grant", desc}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOAuthError(w http.ResponseWriter, e *oauthError) {
	if e.status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Basic realm="oauth"`)
	}
	writeJSON(w, e.status, map[string]string{"error": e.code, "error_description": e.desc})
}

// fail answers an error: an oauthError as itself, anything else as a server
// error that is logged and not described.
func (s *Server) fail(w http.ResponseWriter, where string, err error) {
	var oe *oauthError
	if errors.As(err, &oe) {
		writeOAuthError(w, oe)
		return
	}
	s.log.Error("oauth: "+where, "err", err)
	writeOAuthError(w, &oauthError{http.StatusInternalServerError, "server_error", "The server could not process the request."})
}

// sameResource compares a resource indicator with the canonical one: scheme
// and host without regard to case, a default port left out, the path
// exactly, no query and no fragment (RFC 8707 section 2).
func sameResource(got, canonical string) bool {
	g, err := canonicalResource(got)
	return err == nil && g == canonical
}

func canonicalResource(raw string) (string, error) {
	if raw == "" || len(raw) > 2048 {
		return "", errors.New("missing or too long")
	}
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		strings.Contains(raw, "#") || u.Host == "" {
		return "", errors.New("not an absolute URI without query and fragment")
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Host)
	if scheme == "https" {
		host = strings.TrimSuffix(host, ":443")
	}
	return fmt.Sprintf("%s://%s%s", scheme, host, u.EscapedPath()), nil
}

// SetFetch replaces the client that fetches metadata documents; for tests,
// which serve documents from a loopback TLS server the guarded client
// rightly refuses.
func (s *Server) SetFetch(d Doer) { s.fetch = d }
