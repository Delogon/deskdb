package oauth

import (
	"errors"
	"github.com/Delogon/deskdb/internal/kernel"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/httpx"
)

// pkceValue checks a PKCE code challenge or verifier: 43 to 128 unreserved
// characters (RFC 7636 section 4.1). An S256 challenge is 43 characters. A
// loop, not a regular expression: {43,128} compiles to about 100 kB that
// would stay in memory for the life of the server.
var pkceValue = pkceChecker{}

type pkceChecker struct{}

func (pkceChecker) MatchString(v string) bool {
	if len(v) < 43 || len(v) > 128 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case 'A' <= c && c <= 'Z', 'a' <= c && c <= 'z', '0' <= c && c <= '9', c == '.', c == '_', c == '~', c == '-':
		default:
			return false
		}
	}
	return true
}

const maxState = 1024

// authzParams is a validated authorization request.
type authzParams struct {
	ClientID      string
	RedirectURI   string
	State         string
	CodeChallenge string
	Resource      string
	Scopes        []string
}

// authzError is a refused authorization request. A redirectable one goes
// back to the client's redirect URI; otherwise the browser gets the error,
// because the redirect URI is not known to be the client's.
type authzError struct {
	code, desc string
	redirect   bool
}

// parseAuthorize validates the parameters of an authorization request,
// except the client and the redirect URI, which need the database. resource
// is this instance's /mcp. The client id and redirect URI come back even
// when another parameter is wrong, so the error can be sent there.
func parseAuthorize(q url.Values, resource string) (authzParams, *authzError) {
	p := authzParams{}
	for k, v := range q {
		if len(v) > 1 {
			// RFC 6749 section 3.1: no parameter twice. Refused without a
			// redirect, since which redirect_uri counts is unclear.
			return p, &authzError{code: "invalid_request", desc: "the parameter " + cleanName(k) + " is given more than once"}
		}
	}
	p.ClientID = q.Get("client_id")
	p.RedirectURI = q.Get("redirect_uri")
	if p.ClientID == "" {
		return p, &authzError{code: "invalid_request", desc: "client_id is missing"}
	}
	if p.RedirectURI == "" {
		return p, &authzError{code: "invalid_request", desc: "redirect_uri is missing"}
	}
	p.State = q.Get("state")
	fail := func(code, desc string) (authzParams, *authzError) {
		return p, &authzError{code: code, desc: desc, redirect: true}
	}
	if len(p.State) > maxState {
		p.State = ""
		return fail("invalid_request", "state is too long")
	}
	switch q.Get("response_type") {
	case "code":
	case "":
		return fail("invalid_request", "response_type is missing")
	default:
		return fail("unsupported_response_type", "only the authorization code flow (response_type=code) is supported")
	}
	if m := q.Get("response_mode"); m != "" && m != "query" {
		return fail("invalid_request", "only response_mode=query is supported")
	}
	if q.Get("request") != "" || q.Get("request_uri") != "" {
		return fail("request_not_supported", "request objects are not supported")
	}
	challenge, method := q.Get("code_challenge"), q.Get("code_challenge_method")
	if challenge == "" {
		return fail("invalid_request", "PKCE is required: send code_challenge with code_challenge_method=S256")
	}
	if method != "S256" {
		return fail("invalid_request", "code_challenge_method must be S256")
	}
	if !pkceValue.MatchString(challenge) {
		return fail("invalid_request", "code_challenge is not a valid S256 challenge")
	}
	p.CodeChallenge = challenge
	res := q.Get("resource")
	if res == "" {
		return fail("invalid_target", "resource is required: send this server's MCP endpoint, "+resource)
	}
	if !sameResource(res, resource) {
		return fail("invalid_target", "this server issues tokens only for "+resource)
	}
	p.Resource = resource
	p.Scopes = parseScopes(q.Get("scope"))
	return p, nil
}

// parseScopes reads the requested scope as an upper bound of capabilities.
// Unknown values (offline_access, openid) are ignored; manage is never
// offered. Without a known one, every scope this server has is the bound.
// read is always there.
func parseScopes(scope string) []string {
	asked := strings.Fields(scope)
	out := []string{string(authz.CapRead)}
	for _, s := range scopesSupported {
		if s != string(authz.CapRead) && slices.Contains(asked, s) {
			out = append(out, s)
		}
	}
	if len(out) == 1 && !slices.Contains(asked, string(authz.CapRead)) {
		return slices.Clone(scopesSupported)
	}
	return out
}

// authorize starts an authorization: it checks the request, stores it for 10
// minutes and sends the browser to the consent screen, which signs the
// person in first when needed. The server renders no page.
func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		httpx.WriteProblem(w, r, http.StatusMethodNotAllowed, "Method Not Allowed", "Use GET.")
		return
	}
	if limited(w, r, s.authorizeLimit) {
		return
	}
	p, perr := parseAuthorize(r.URL.Query(), s.resource)
	if perr != nil && !perr.redirect {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "Bad Request", "The authorization request is not valid: "+perr.desc+".")
		return
	}
	c, err := s.resolveClient(r.Context(), p.ClientID)
	if err != nil {
		var bad *errClient
		var oe *oauthError
		switch {
		case errors.As(err, &bad):
			httpx.WriteProblem(w, r, http.StatusBadRequest, "Bad Request", "The app cannot connect: "+bad.reason+".")
		case errors.As(err, &oe):
			httpx.WriteProblem(w, r, oe.status, "Service Unavailable", oe.desc)
		default:
			s.log.Error("oauth: resolve a client", "err", err)
			httpx.WriteProblem(w, r, http.StatusServiceUnavailable, "Service Unavailable", "The server could not process the request.")
		}
		return
	}
	// Only a redirect URI the client registered ever receives anything,
	// errors included: anything else would be an open redirect.
	if !redirectAllowed(c.RedirectURIs, p.RedirectURI) {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "Bad Request",
			"The app cannot connect: its redirect_uri is not one it registered.")
		return
	}
	if perr != nil {
		http.Redirect(w, r, s.errorRedirect(p.RedirectURI, p.State, perr.code, perr.desc), http.StatusFound)
		return
	}
	secret, hash, err := kernel.NewToken("")
	if err != nil {
		s.log.Error("oauth: make a request id", "err", err)
		httpx.WriteProblem(w, r, http.StatusServiceUnavailable, "Service Unavailable", "The server could not process the request.")
		return
	}
	browser, err := browserSecret(r)
	if err != nil {
		s.log.Error("oauth: make a browser secret", "err", err)
		httpx.WriteProblem(w, r, http.StatusServiceUnavailable, "Service Unavailable", "The server could not process the request.")
		return
	}
	if _, err := s.pool.Exec(r.Context(), `
		INSERT INTO deskdb.oauth_requests (id_hash, client_id, redirect_uri, state, code_challenge, resource, scopes, expires_at, browser_hash)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now() + make_interval(secs => $8), $9)`,
		hash, c.ID, p.RedirectURI, p.State, p.CodeChallenge, p.Resource, p.Scopes, requestTTL.Seconds(),
		kernel.TokenDigest(browser)); err != nil {
		s.log.Error("oauth: store a request", "err", err)
		httpx.WriteProblem(w, r, http.StatusServiceUnavailable, "Service Unavailable", "The server could not process the request.")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: BrowserCookie, Value: browser, Path: "/", MaxAge: int(requestTTL.Seconds()),
		HttpOnly: true, Secure: strings.HasPrefix(s.issuer, "https://"), SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, PathConsent+"?request="+url.QueryEscape(secret), http.StatusFound)
}

// BrowserCookie binds a pending request to the browser that started it: it
// holds a random secret whose hash is stored with the request, and the
// consent API finds the request only with it. So a request id read from a
// log, or from a proxy's log of the consent address, decides nothing. The
// __Host- prefix keeps another host of the domain from setting it.
const BrowserCookie = "__Host-deskdb_oauth"

// browserSecret is the browser's secret: the one it already holds, so two
// requests started in one browser both stay usable, or a new one.
func browserSecret(r *http.Request) (string, error) {
	if c, err := r.Cookie(BrowserCookie); err == nil && validBrowserSecret(c.Value) {
		return c.Value, nil
	}
	secret, _, err := kernel.NewToken("")
	return secret, err
}

// validBrowserSecret checks the form of a secret from kernel.NewToken: 43
// base64url characters.
func validBrowserSecret(v string) bool {
	if len(v) != 43 {
		return false
	}
	for i := 0; i < len(v); i++ {
		switch c := v[i]; {
		case 'A' <= c && c <= 'Z', 'a' <= c && c <= 'z', '0' <= c && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

// errorRedirect is the client's redirect URI with an error, the state and
// the issuer (RFC 6749 section 4.1.2.1, RFC 9207).
func (s *Server) errorRedirect(redirectURI, state, code, desc string) string {
	return s.withParams(redirectURI, state, map[string]string{"error": code, "error_description": desc})
}

// withParams adds parameters to a redirect URI, keeping its own query.
func (s *Server) withParams(redirectURI, state string, params map[string]string) string {
	u, err := url.Parse(redirectURI)
	if err != nil {
		return redirectURI // checked when it was accepted; cannot happen
	}
	q := u.Query()
	for k, v := range params {
		q.Set(k, v)
	}
	if state != "" {
		q.Set("state", state)
	}
	q.Set("iss", s.issuer)
	u.RawQuery = q.Encode()
	return u.String()
}
