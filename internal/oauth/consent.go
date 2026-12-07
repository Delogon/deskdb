package oauth

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/kernel"
)

// pending is a stored authorization request with its client.
type pending struct {
	hash          []byte
	client        client
	redirectURI   string
	state         string
	codeChallenge string
	resource      string
	scopes        []string
	expiresAt     time.Time
}

func errNoRequest() error { return kernel.NotFound("authorization request") }

// loadRequest reads a live request by its id and the secret of the browser
// that started it; with lock, it is locked for the decision. An expired
// request, one of a blocked client, or one asked for without the browser's
// secret is gone.
func (s *Server) loadRequest(ctx context.Context, q pgx.Tx, id, browser string, lock bool) (*pending, error) {
	if id == "" || len(id) > 100 || !validBrowserSecret(browser) {
		return nil, errNoRequest()
	}
	sql := `
		SELECT r.id_hash, r.redirect_uri, r.state, r.code_challenge, r.resource, r.scopes, r.expires_at,
		       c.id, c.registration, c.client_id, c.name, c.uri, c.redirect_uris, c.blocked_at IS NOT NULL, c.document_expires_at
		FROM deskdb.oauth_requests r JOIN deskdb.oauth_clients c ON c.id = r.client_id
		WHERE r.id_hash = $1 AND r.browser_hash = $2 AND r.expires_at > now()`
	if lock {
		sql += ` FOR UPDATE OF r`
	}
	p := &pending{}
	c := &p.client
	err := q.QueryRow(ctx, sql, kernel.TokenDigest(id), kernel.TokenDigest(browser)).Scan(&p.hash, &p.redirectURI, &p.state, &p.codeChallenge, &p.resource, &p.scopes,
		&p.expiresAt, &c.ID, &c.Registration, &c.ClientID, &c.Name, &c.URI, &c.RedirectURIs, &c.Blocked, &c.DocumentExpires)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNoRequest()
	}
	if err != nil {
		return nil, fmt.Errorf("oauth: read request: %w", err)
	}
	if c.Blocked {
		return nil, errNoRequest()
	}
	return p, nil
}

// contractClient is what the screens show of a client.
func contractClient(c client, redirectURI string) Client {
	out := Client{ID: c.ID, Name: c.Name, URI: c.URI, Registration: c.Registration}
	if u, err := url.Parse(redirectURI); err == nil {
		out.RedirectHost = u.Host
	}
	if c.Registration == registrationMetadata {
		out.MetadataURL = c.ClientID
	}
	return out
}

// Handlers are the contract's handlers, filled.
func (s *Server) Handlers() Handlers {
	if s == nil {
		return Handlers{} // only the API description is built
	}
	return Handlers{
		GetRequest:      s.getRequest,
		Approve:         s.approve,
		Deny:            s.deny,
		ListConnections: s.listConnections,
		EndConnection:   s.endOwnConnection,
		ListClients:     s.listClients,
		RemoveClient:    s.removeClient,
	}
}

func (s *Server) getRequest(ctx context.Context, _ auth.Actor, id, browser string) (AuthorizationRequest, error) {
	if !s.on(ctx) {
		return AuthorizationRequest{}, errNoRequest()
	}
	var out AuthorizationRequest
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		p, err := s.loadRequest(ctx, tx, id, browser, false)
		if err != nil {
			return err
		}
		out = AuthorizationRequest{Client: contractClient(p.client, p.redirectURI), RequestedCapabilities: p.scopes, ExpiresAt: p.expiresAt}
		return nil
	})
	return out, err
}

// approve turns a request into an authorization code for what the person
// chose. Like making a token, it needs a recent sign-in, and the grant can
// hold only what the person may hand on, within what the client asked for.
func (s *Server) approve(ctx context.Context, actor auth.Actor, id, browser string, body ApproveBody) (Decision, error) {
	if !s.on(ctx) {
		return Decision{}, errNoRequest()
	}
	if err := auth.RequireRecent(actor); err != nil {
		return Decision{}, err
	}
	days := body.ExpiresInDays
	if days == 0 {
		days = 30
	}
	if days < 1 || days > 365 {
		return Decision{}, &kernel.InvalidError{Field: "body.expiresInDays", Reason: "Choose an expiry between 1 and 365 days."}
	}
	grants, err := auth.CleanOAuthGrants(body.Grants)
	if err != nil {
		return Decision{}, err
	}
	var out Decision
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		p, err := s.loadRequest(ctx, tx, id, browser, true)
		if err != nil {
			return err
		}
		for _, g := range grants {
			for _, c := range g.Capabilities {
				if !slices.Contains(p.scopes, c) {
					return &kernel.InvalidError{Field: "body.grants",
						Reason: fmt.Sprintf("The app did not ask for %s, so it cannot be given.", c)}
				}
			}
		}
		if err := auth.CheckOAuthGrants(ctx, tx, actor.UserID, grants); err != nil {
			return err
		}
		code, hash, err := kernel.NewToken("")
		if err != nil {
			return err
		}
		grantsJSON, err := jsonOf(grants)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.oauth_codes (hash, client_id, user_id, redirect_uri, code_challenge, resource, grants,
				two_factor, connection_days, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, now() + make_interval(secs => $10))`,
			hash, p.client.ID, actor.UserID, p.redirectURI, p.codeChallenge, p.resource, grantsJSON,
			actor.TwoFactor, days, codeTTL.Seconds()); err != nil {
			return fmt.Errorf("oauth: store code: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.oauth_requests WHERE id_hash = $1`, p.hash); err != nil {
			return fmt.Errorf("oauth: drop request: %w", err)
		}
		if err := audit.Record(ctx, tx, audit.Entry{
			ActorID: &actor.UserID, Action: audit.OAuthConnectionApprove, ObjectType: "oauth_client", ObjectID: p.client.ID.String(),
			Details: map[string]any{
				"client": p.client.Name, "registration": p.client.Registration, "redirectHost": hostOf(p.redirectURI),
				"grants": grants, "expiresInDays": days,
			},
		}); err != nil {
			return err
		}
		out.RedirectTo = s.withParams(p.redirectURI, p.state, map[string]string{"code": code})
		return nil
	})
	return out, err
}

func (s *Server) deny(ctx context.Context, actor auth.Actor, id, browser string) (Decision, error) {
	if !s.on(ctx) {
		return Decision{}, errNoRequest()
	}
	var out Decision
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		p, err := s.loadRequest(ctx, tx, id, browser, true)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.oauth_requests WHERE id_hash = $1`, p.hash); err != nil {
			return fmt.Errorf("oauth: drop request: %w", err)
		}
		if err := audit.Record(ctx, tx, audit.Entry{
			ActorID: &actor.UserID, Action: audit.OAuthConnectionDeny, ObjectType: "oauth_client", ObjectID: p.client.ID.String(),
			Details: map[string]any{"client": p.client.Name, "registration": p.client.Registration, "redirectHost": hostOf(p.redirectURI)},
		}); err != nil {
			return err
		}
		out.RedirectTo = s.errorRedirect(p.redirectURI, p.state, "access_denied", "The person denied the request.")
		return nil
	})
	return out, err
}

// capabilitiesOf is the union of the grants' capabilities, in the order of
// the keys: the scope of a token answer.
func capabilitiesOf(grants []api.TokenGrant) []string {
	var out []string
	for _, k := range authz.CapabilityKeys {
		for _, g := range grants {
			if slices.Contains(g.Capabilities, string(k)) {
				out = append(out, string(k))
				break
			}
		}
	}
	return out
}
