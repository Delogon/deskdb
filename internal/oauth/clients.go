package oauth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/outbound"
)

const (
	registrationMetadata = "metadata"
	registrationDynamic  = "dynamic"

	// maxDocument bounds a client metadata document, as the draft
	// recommends (draft-ietf-oauth-client-id-metadata-document, section 6).
	maxDocument = 5 << 10
	// FetchTimeout bounds one fetch of a metadata document, from dialling to
	// the last byte, so a slow server cannot hold the request.
	FetchTimeout = 5 * time.Second
	// The cache of a metadata document follows its Cache-Control within these.
	minDocumentCache = 5 * time.Minute
	maxDocumentCache = 24 * time.Hour

	maxRedirectURIs = 10
	maxNameRunes    = 80
	maxURILen       = 2000
)

// client is a stored client.
type client struct {
	ID           uuid.UUID
	Registration string
	ClientID     string
	Name         string
	URI          string
	RedirectURIs []string
	Blocked      bool
	// DocumentExpires is when a metadata document is to be fetched again.
	DocumentExpires *time.Time
}

// metadata is client metadata, from a document or a registration request
// (RFC 7591 section 2).
type metadata struct {
	ClientID                 string   `json:"client_id"`
	ClientName               string   `json:"client_name"`
	ClientURI                string   `json:"client_uri"`
	RedirectURIs             []string `json:"redirect_uris"`
	GrantTypes               []string `json:"grant_types"`
	ResponseTypes            []string `json:"response_types"`
	TokenEndpointAuthMethod  string   `json:"token_endpoint_auth_method"`
	TokenEndpointAuthMethods []string `json:"token_endpoint_auth_methods_supported"`
}

// errClient is a client that cannot be used: a bad document or registration.
type errClient struct{ reason string }

func (e *errClient) Error() string { return e.reason }

func badClient(format string, args ...any) error {
	return &errClient{reason: fmt.Sprintf(format, args...)}
}

// cleanName makes a client-chosen name safe to show as text: no control,
// format (bidirectional overrides, zero-width) or private characters, one
// space between words, at most 80 characters.
func cleanName(raw string) string {
	var b strings.Builder
	space := false
	for _, r := range raw {
		switch {
		case r == utf8.RuneError, unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co, unicode.Cs):
			continue
		case unicode.IsSpace(r):
			space = b.Len() > 0
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	out := b.String()
	if utf8.RuneCountInString(out) > maxNameRunes {
		out = string([]rune(out)[:maxNameRunes])
	}
	return out
}

// isLoopbackHost is a host a native client listens on (RFC 8252 section 7.3):
// localhost or a loopback IP literal.
func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(strings.Trim(host, "[]"))
	return err == nil && ip.IsLoopback()
}

// checkRedirectURI says whether a redirect URI may be registered: https, or
// http to a loopback host for a native client. No fragment, no user info,
// no wildcard (MCP authorization, Communication Security).
func checkRedirectURI(raw string) error {
	if raw == "" || len(raw) > maxURILen {
		return errors.New("a redirect URI is empty or too long")
	}
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Opaque != "" {
		return errors.New("a redirect URI is not an absolute URI")
	}
	if u.Fragment != "" || strings.Contains(raw, "#") || u.User != nil {
		return errors.New("a redirect URI may have no fragment and no user info")
	}
	host := u.Hostname()
	if host == "" || strings.ContainsAny(u.Host, "*%") {
		return errors.New("a redirect URI needs a plain host")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if isLoopbackHost(strings.ToLower(host)) {
			return nil
		}
		return errors.New("a redirect URI must use https, or http to localhost, 127.0.0.1 or [::1]")
	}
	return errors.New("a redirect URI must use https, or http to localhost, 127.0.0.1 or [::1]")
}

// redirectAllowed says whether the redirect URI of a request is one the
// client registered. It must match exactly, except that the port of an http
// loopback URI is not compared, since a native client listens on a port it
// picks each time (RFC 8252 sections 7.3 and 8.3; Claude Code registers
// http://localhost/callback and http://127.0.0.1/callback).
func redirectAllowed(registered []string, requested string) bool {
	if requested == "" || checkRedirectURI(requested) != nil {
		return false
	}
	if slices.Contains(registered, requested) {
		return true
	}
	req, _ := url.Parse(requested)
	if req.Scheme != "http" || !isLoopbackHost(req.Hostname()) {
		return false
	}
	for _, r := range registered {
		reg, err := url.Parse(r)
		if err != nil || reg.Scheme != "http" || !isLoopbackHost(reg.Hostname()) {
			continue
		}
		if reg.Hostname() == req.Hostname() && reg.EscapedPath() == req.EscapedPath() && reg.RawQuery == req.RawQuery {
			return true
		}
	}
	return false
}

// checkMetadata validates client metadata and returns the cleaned client.
// raw holds the document's keys, to refuse what a public client must not
// have.
func checkMetadata(m metadata, raw map[string]json.RawMessage) (name, uri string, redirects []string, err error) {
	for _, k := range []string{"client_secret", "client_secret_expires_at"} {
		if _, ok := raw[k]; ok {
			return "", "", nil, badClient("the metadata has %s: only public clients without a secret can connect", k)
		}
	}
	if n := len(m.RedirectURIs); n == 0 || n > maxRedirectURIs {
		return "", "", nil, badClient("give between 1 and %d redirect_uris", maxRedirectURIs)
	}
	for _, r := range m.RedirectURIs {
		if err := checkRedirectURI(r); err != nil {
			return "", "", nil, badClient("%s", err.Error())
		}
	}
	// Token endpoint authentication: public clients only. The list is read
	// before the single value; neither means none.
	if len(m.TokenEndpointAuthMethods) > 0 {
		if !slices.Contains(m.TokenEndpointAuthMethods, "none") {
			return "", "", nil, badClient("this server takes public clients only: token_endpoint_auth_methods_supported must include none")
		}
		for _, method := range m.TokenEndpointAuthMethods {
			if strings.HasPrefix(method, "client_secret") {
				return "", "", nil, badClient("shared secrets are not allowed in a client metadata document")
			}
		}
	} else if m.TokenEndpointAuthMethod != "" && m.TokenEndpointAuthMethod != "none" {
		return "", "", nil, badClient("this server takes public clients only: token_endpoint_auth_method must be none")
	}
	if len(m.GrantTypes) > 0 && !slices.Contains(m.GrantTypes, "authorization_code") {
		return "", "", nil, badClient("grant_types must include authorization_code")
	}
	for _, g := range m.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			return "", "", nil, badClient("grant type %q is not supported", cleanName(g))
		}
	}
	for _, t := range m.ResponseTypes {
		if t != "code" {
			return "", "", nil, badClient("response type %q is not supported", cleanName(t))
		}
	}
	name = cleanName(m.ClientName)
	if m.ClientURI != "" && len(m.ClientURI) <= maxURILen {
		if u, perr := url.Parse(m.ClientURI); perr == nil && u.Scheme == "https" && u.Host != "" && u.User == nil {
			uri = m.ClientURI
		}
	}
	return name, uri, m.RedirectURIs, nil
}

// checkClientIDURL says whether a client id is a usable metadata document
// address: https, a host, a path other than /, no user info, query,
// fragment or dot segments (draft-ietf-oauth-client-id-metadata-document,
// section 3).
func checkClientIDURL(raw string, issuer string) error {
	if len(raw) > maxURILen {
		return badClient("the client id is too long")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		strings.ContainsAny(raw, "#?") || u.Opaque != "" {
		return badClient("a client id that is a URL must be https, with a path and no query or fragment")
	}
	if u.Path == "" || u.Path == "/" {
		return badClient("a client id that is a URL needs a path")
	}
	for _, seg := range strings.Split(u.EscapedPath(), "/") {
		if seg == "." || seg == ".." || strings.EqualFold(seg, "%2e") || strings.EqualFold(seg, "%2e%2e") {
			return badClient("a client id may have no dot segments")
		}
	}
	if port := u.Port(); port != "" && !outbound.PortAllowed(port) {
		return badClient("the client id's port is not allowed")
	}
	if iss, err := url.Parse(issuer); err == nil && strings.EqualFold(iss.Host, u.Host) {
		return badClient("a client id cannot be on this instance")
	}
	return nil
}

// fetchError is a failed fetch. A transient one (network, time limit,
// server error) keeps a cached document in use.
type fetchError struct {
	transient bool
	// local: the fetch did not happen because this server was busy or
	// cannot fetch; it says nothing about the address.
	local  bool
	reason string
}

func (e *fetchError) Error() string { return e.reason }

// fetchDocument fetches and validates a client metadata document. The
// client is the SSRF-guarded outbound client: it resolves once, connects
// only to public addresses, follows no redirect. Here it gets a time limit
// and a size limit of its own, and no cookie or other credential is sent.
func (s *Server) fetchDocument(ctx context.Context, clientID string) (metadata, string, string, []string, time.Duration, error) {
	fail := func(transient bool, format string, args ...any) (metadata, string, string, []string, time.Duration, error) {
		return metadata{}, "", "", nil, 0, &fetchError{transient: transient, reason: fmt.Sprintf(format, args...)}
	}
	busy := func(reason string) (metadata, string, string, []string, time.Duration, error) {
		return metadata{}, "", "", nil, 0, &fetchError{transient: true, local: true, reason: reason}
	}
	if s.fetch == nil {
		return busy("metadata documents cannot be fetched")
	}
	// One fetch per document host at a time, then one of the shared slots:
	// a slow host makes only its own clients wait.
	release, ok := s.guard.host(ctx, clientID)
	if !ok {
		return busy("busy")
	}
	defer release()
	select {
	case s.fetching <- struct{}{}:
		defer func() { <-s.fetching }()
	case <-ctx.Done():
		return busy("busy")
	}
	ctx, cancel := context.WithTimeout(ctx, FetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, clientID, nil)
	if err != nil {
		return fail(false, "the client id is not a URL")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "DeskDB-OAuth")
	resp, err := s.fetch.Do(req)
	if err != nil {
		if errors.Is(err, outbound.ErrBlocked) || errors.Is(err, outbound.ErrPort) {
			return fail(false, "the metadata document's address is not reachable from this server")
		}
		var ne net.Error
		if errors.As(err, &ne) || errors.Is(err, context.DeadlineExceeded) {
			return fail(true, "the metadata document could not be fetched in time")
		}
		return fail(true, "the metadata document could not be fetched")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.Request != nil && resp.Request.URL != nil && resp.Request.URL.String() != clientID {
		// The guarded client follows no redirect; any other must not either.
		return fail(false, "the metadata document's address redirects; redirects are not followed")
	}
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return fail(false, "the metadata document's address redirects; redirects are not followed")
	case resp.StatusCode >= 500:
		return fail(true, "the metadata document's server answered %d", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return fail(false, "the metadata document's server answered %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDocument+1))
	if err != nil {
		if errors.Is(err, outbound.ErrResponseTooLarge) {
			return fail(false, "the metadata document is larger than %d bytes", maxDocument)
		}
		return fail(true, "the metadata document could not be read")
	}
	if len(body) > maxDocument {
		return fail(false, "the metadata document is larger than %d bytes", maxDocument)
	}
	var raw map[string]json.RawMessage
	var m metadata
	if json.Unmarshal(body, &raw) != nil || json.Unmarshal(body, &m) != nil {
		return fail(false, "the metadata document is not a JSON object of client metadata")
	}
	if m.ClientID != clientID {
		return fail(false, "the metadata document's client_id is not the address it was fetched from")
	}
	name, uri, redirects, err := checkMetadata(m, raw)
	if err != nil {
		return fail(false, "%s", err.Error())
	}
	if name == "" {
		return fail(false, "the metadata document has no client_name")
	}
	return m, name, uri, redirects, cacheFor(resp.Header.Get("Cache-Control")), nil
}

// cacheFor reads max-age, within the bounds; no-store or nothing means the
// shortest time.
func cacheFor(header string) time.Duration {
	d := minDocumentCache
	for _, part := range strings.Split(header, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(strings.ToLower(part)), "=")
		switch k {
		case "no-store", "no-cache":
			return minDocumentCache
		case "max-age", "s-maxage":
			if n, err := strconv.Atoi(strings.Trim(v, `"`)); err == nil {
				d = time.Duration(n) * time.Second
			}
		}
	}
	return min(max(d, minDocumentCache), maxDocumentCache)
}

const clientColumns = `id, registration, client_id, name, uri, redirect_uris, blocked_at IS NOT NULL, document_expires_at`

func scanClient(row pgx.Row) (*client, error) {
	c := &client{}
	if err := row.Scan(&c.ID, &c.Registration, &c.ClientID, &c.Name, &c.URI, &c.RedirectURIs, &c.Blocked, &c.DocumentExpires); err != nil {
		return nil, err
	}
	return c, nil
}

// resolveClient finds the client of a request: a metadata document by its
// URL (fetched when not cached or stale), or a registered client by its id.
// A blocked or unknown client is an errClient.
func (s *Server) resolveClient(ctx context.Context, clientID string) (*client, error) {
	if clientID == "" || len(clientID) > maxURILen {
		return nil, badClient("client_id is missing")
	}
	c, err := scanClient(s.pool.QueryRow(ctx, `SELECT `+clientColumns+` FROM deskdb.oauth_clients WHERE client_id = $1`, clientID))
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("oauth: read client: %w", err)
	}
	if c != nil && c.Blocked {
		return nil, badClient("this app was removed by an admin of this instance")
	}
	if !strings.HasPrefix(clientID, "https://") {
		if c == nil || c.Registration != registrationDynamic {
			return nil, badClient("unknown client_id")
		}
		return c, nil
	}
	if err := checkClientIDURL(clientID, s.issuer); err != nil {
		return nil, err
	}
	if c != nil && c.DocumentExpires != nil && time.Now().Before(*c.DocumentExpires) {
		return c, nil
	}
	_, name, uri, redirects, ttl, ferr := s.fetchRemembered(ctx, clientID)
	if ferr != nil {
		var fe *fetchError
		if c != nil && errors.As(ferr, &fe) && fe.transient {
			return c, nil // keep the last valid document
		}
		return nil, badClient("%s", ferr.Error())
	}
	return s.storeMetadataClient(ctx, clientID, name, uri, redirects, ttl)
}

// storeMetadataClient caches a validated document. The first time records
// the client as registered.
func (s *Server) storeMetadataClient(ctx context.Context, clientID, name, uri string, redirects []string, ttl time.Duration) (*client, error) {
	var out *client
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		c, err := scanClient(tx.QueryRow(ctx, `
			UPDATE deskdb.oauth_clients SET name = $2, uri = $3, redirect_uris = $4,
				document_expires_at = now() + make_interval(secs => $5)
			WHERE client_id = $1 AND registration = 'metadata'
			RETURNING `+clientColumns, clientID, name, uri, redirects, ttl.Seconds()))
		if err == nil {
			out = c
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("oauth: update client: %w", err)
		}
		if err := s.roomForClient(ctx, tx, registrationMetadata); err != nil {
			return err
		}
		out, err = scanClient(tx.QueryRow(ctx, `
			INSERT INTO deskdb.oauth_clients (registration, client_id, name, uri, redirect_uris, document_expires_at)
			VALUES ('metadata', $1, $2, $3, $4, now() + make_interval(secs => $5))
			ON CONFLICT (client_id) DO NOTHING
			RETURNING `+clientColumns, clientID, name, uri, redirects, ttl.Seconds()))
		if errors.Is(err, pgx.ErrNoRows) {
			return badClient("try again") // another request stored it at the same time
		}
		if err != nil {
			return fmt.Errorf("oauth: store client: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			Action: audit.OAuthClientRegister, ObjectType: "oauth_client", ObjectID: out.ID.String(),
			Details: map[string]any{"registration": registrationMetadata, "name": name, "metadataHost": hostOf(clientID)},
		})
	})
	return out, err
}

// roomForClient refuses a new client of a kind while that kind's cap is
// reached. Blocked clients stay out of the count.
func (s *Server) roomForClient(ctx context.Context, tx pgx.Tx, registration string) error {
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM deskdb.oauth_clients WHERE registration = $1 AND blocked_at IS NULL`,
		registration).Scan(&n); err != nil {
		return fmt.Errorf("oauth: count clients: %w", err)
	}
	if n >= maxClientsPerKind {
		return &oauthError{http.StatusServiceUnavailable, "temporarily_unavailable",
			"This server holds as many clients as it may. Clients that never connect expire after an hour; try again later."}
	}
	return nil
}

func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}
	return ""
}

// register is dynamic client registration (RFC 7591), the fallback for
// clients without a metadata document. Public clients only: no secret is
// issued. A client that never connects is removed after an hour.
func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeOAuthError(w, &oauthError{http.StatusMethodNotAllowed, "invalid_request", "Use POST."})
		return
	}
	if limited(w, r, s.registerLimit) {
		return
	}
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		writeOAuthError(w, &oauthError{http.StatusBadRequest, "invalid_client_metadata", "Send the metadata as application/json."})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		writeOAuthError(w, &oauthError{http.StatusBadRequest, "invalid_client_metadata", "The metadata is too large."})
		return
	}
	var raw map[string]json.RawMessage
	var m metadata
	if json.Unmarshal(body, &raw) != nil || json.Unmarshal(body, &m) != nil {
		writeOAuthError(w, &oauthError{http.StatusBadRequest, "invalid_client_metadata", "The body is not a JSON object of client metadata."})
		return
	}
	// RFC 7591 defaults to client_secret_basic; this server registers
	// public clients, so a client that asks for nothing is one.
	name, uri, redirects, err := checkMetadata(m, raw)
	if err != nil {
		code := "invalid_client_metadata"
		if strings.Contains(err.Error(), "redirect URI") || strings.Contains(err.Error(), "redirect_uris") {
			code = "invalid_redirect_uri"
		}
		writeOAuthError(w, &oauthError{http.StatusBadRequest, code, err.Error()})
		return
	}
	if name == "" {
		name = "Unnamed app"
	}
	_, rawID, err := kernel.NewToken()
	if err != nil {
		s.fail(w, "register", err)
		return
	}
	clientID := "dcr_" + base64.RawURLEncoding.EncodeToString(rawID[:18])
	var id uuid.UUID
	var created time.Time
	err = pgx.BeginFunc(r.Context(), s.pool, func(tx pgx.Tx) error {
		// An app an admin removed and blocked cannot come straight back
		// under a new id with the same redirect URIs.
		var blocked bool
		if err := tx.QueryRow(r.Context(), `
			SELECT EXISTS (SELECT 1 FROM deskdb.oauth_clients
			               WHERE registration = 'dynamic' AND blocked_at IS NOT NULL
			                 AND redirect_uris @> $1 AND redirect_uris <@ $1)`, redirects).Scan(&blocked); err != nil {
			return fmt.Errorf("oauth: check blocked clients: %w", err)
		}
		if blocked {
			return &oauthError{http.StatusBadRequest, "invalid_redirect_uri",
				"An admin of this server removed and blocked an app with these redirect URIs."}
		}
		if err := s.roomForClient(r.Context(), tx, registrationDynamic); err != nil {
			return err
		}
		if err := tx.QueryRow(r.Context(), `
			INSERT INTO deskdb.oauth_clients (registration, client_id, name, uri, redirect_uris)
			VALUES ('dynamic', $1, $2, $3, $4) RETURNING id, created_at`,
			clientID, name, uri, redirects).Scan(&id, &created); err != nil {
			return fmt.Errorf("oauth: register client: %w", err)
		}
		return audit.Record(r.Context(), tx, audit.Entry{
			Action: audit.OAuthClientRegister, ObjectType: "oauth_client", ObjectID: id.String(),
			Details: map[string]any{"registration": registrationDynamic, "name": name, "redirectHosts": redirectHosts(redirects)},
		})
	})
	if err != nil {
		s.fail(w, "register", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  clientID,
		"client_id_issued_at":        created.Unix(),
		"client_name":                name,
		"redirect_uris":              redirects,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
}

func redirectHosts(uris []string) []string {
	out := make([]string, 0, len(uris))
	for _, u := range uris {
		if h := hostOf(u); h != "" && !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	return out
}
