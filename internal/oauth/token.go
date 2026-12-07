package oauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Delogon/deskdb/internal/kernel"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/auth"
)

func jsonOf(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("oauth: encode: %w", err)
	}
	return b, nil
}

// tokenRequest is a parsed request to the token endpoint.
type tokenRequest struct {
	GrantType    string
	Code         string
	RedirectURI  string
	CodeVerifier string
	RefreshToken string
	ClientID     string
	Resource     string
}

// readForm reads a form body (RFC 6749 section 3.2): POST, form encoded,
// bounded, no parameter twice, no client secret.
func readForm(r *http.Request) (url.Values, *oauthError) {
	if r.Method != http.MethodPost {
		return nil, &oauthError{http.StatusMethodNotAllowed, "invalid_request", "Use POST."}
	}
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/x-www-form-urlencoded" {
		return nil, errInvalidRequest("send the parameters as application/x-www-form-urlencoded")
	}
	r.Body = http.MaxBytesReader(nil, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		return nil, errInvalidRequest("the body could not be read")
	}
	if h := r.Header.Get("Authorization"); h != "" {
		return nil, &oauthError{http.StatusUnauthorized, "invalid_client", "public clients send no client credentials"}
	}
	return r.PostForm, nil
}

// parseTokenRequest validates the parameters of a token request.
func parseTokenRequest(form url.Values) (tokenRequest, *oauthError) {
	for k, v := range form {
		if len(v) > 1 {
			return tokenRequest{}, errInvalidRequest("the parameter " + cleanName(k) + " is given more than once")
		}
	}
	if form.Get("client_secret") != "" || form.Get("client_assertion") != "" {
		return tokenRequest{}, &oauthError{http.StatusUnauthorized, "invalid_client", "public clients send no client credentials"}
	}
	t := tokenRequest{
		GrantType: form.Get("grant_type"), Code: form.Get("code"), RedirectURI: form.Get("redirect_uri"),
		CodeVerifier: form.Get("code_verifier"), RefreshToken: form.Get("refresh_token"),
		ClientID: form.Get("client_id"), Resource: form.Get("resource"),
	}
	if t.ClientID == "" || len(t.ClientID) > maxURILen {
		return t, &oauthError{http.StatusUnauthorized, "invalid_client", "client_id is missing"}
	}
	switch t.GrantType {
	case "authorization_code":
		switch {
		case t.Code == "" || len(t.Code) > 200:
			return t, errInvalidRequest("code is missing")
		case t.RedirectURI == "":
			return t, errInvalidRequest("redirect_uri is missing")
		case t.CodeVerifier == "":
			return t, errInvalidRequest("code_verifier is missing: PKCE is required")
		case !pkceValue.MatchString(t.CodeVerifier):
			return t, errInvalidGrant("code_verifier is not valid")
		}
	case "refresh_token":
		if t.RefreshToken == "" || len(t.RefreshToken) > 200 {
			return t, errInvalidRequest("refresh_token is missing")
		}
	case "":
		return t, errInvalidRequest("grant_type is missing")
	default:
		return t, &oauthError{http.StatusBadRequest, "unsupported_grant_type", "only authorization_code and refresh_token are supported"}
	}
	return t, nil
}

// pkceMatches checks a verifier against an S256 challenge in constant time.
func pkceMatches(verifier, challenge string) bool {
	sum := sha256.Sum256([]byte(verifier))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(want), []byte(challenge)) == 1
}

// tokenAnswer is a successful token response (RFC 6749 section 5.1).
type tokenAnswer struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
}

// token is the token endpoint: code exchange and refresh.
func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if limited(w, r, s.tokenLimit) {
		return
	}
	form, oe := readForm(r)
	if oe != nil {
		writeOAuthError(w, oe)
		return
	}
	req, oe := parseTokenRequest(form)
	if oe != nil {
		writeOAuthError(w, oe)
		return
	}
	if req.Resource != "" && !sameResource(req.Resource, s.resource) {
		writeOAuthError(w, &oauthError{http.StatusBadRequest, "invalid_target", "this server issues tokens only for " + s.resource})
		return
	}
	var (
		answer tokenAnswer
		err    error
	)
	if req.GrantType == "authorization_code" {
		answer, err = s.exchangeCode(r.Context(), req)
	} else {
		answer, err = s.refresh(r.Context(), req)
	}
	if err != nil {
		s.fail(w, "token", err)
		return
	}
	writeJSON(w, http.StatusOK, answer)
}

// outcome lets a transaction commit what it found (a replay, an ended
// connection) and still answer an error.
type outcome struct{ err error }

func (o *outcome) set(err error) error { o.err = err; return nil }

// exchangeCode redeems an authorization code. A code works once: the first
// presentation uses it up whatever happens next, and a second one ends the
// connection it issued (RFC 6749 section 4.1.2).
func (s *Server) exchangeCode(ctx context.Context, req tokenRequest) (tokenAnswer, error) {
	var (
		answer tokenAnswer
		o      outcome
	)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			clientRow                        uuid.UUID
			userID                           uuid.UUID
			redirectURI, challenge, resource string
			grantsJSON                       []byte
			twoFactor, expired               bool
			days                             int
			usedAt                           *time.Time
			connectionID                     *uuid.UUID
		)
		hash := kernel.TokenDigest(req.Code)
		err := tx.QueryRow(ctx, `
			SELECT client_id, user_id, redirect_uri, code_challenge, resource, grants, two_factor, connection_days,
			       expires_at <= now(), used_at, connection_id
			FROM deskdb.oauth_codes WHERE hash = $1 FOR UPDATE`, hash).Scan(
			&clientRow, &userID, &redirectURI, &challenge, &resource, &grantsJSON, &twoFactor, &days,
			&expired, &usedAt, &connectionID)
		if errors.Is(err, pgx.ErrNoRows) {
			return o.set(errInvalidGrant("the code is not valid"))
		}
		if err != nil {
			return fmt.Errorf("oauth: read code: %w", err)
		}
		if usedAt != nil {
			if err := audit.Record(ctx, tx, audit.Entry{
				ActorID: &userID, Action: audit.OAuthReplayDetected, ObjectType: "oauth_client", ObjectID: clientRow.String(),
				Details: map[string]any{"kind": "authorization_code", "connectionEnded": connectionID != nil},
			}); err != nil {
				return err
			}
			if connectionID != nil {
				if _, err := s.endConnection(ctx, tx, *connectionID, "code_replay", nil); err != nil {
					return err
				}
			}
			return o.set(errInvalidGrant("the code was already used"))
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.oauth_codes SET used_at = now() WHERE hash = $1`, hash); err != nil {
			return fmt.Errorf("oauth: use code: %w", err)
		}
		if expired {
			return o.set(errInvalidGrant("the code has expired"))
		}
		var (
			c        client
			disabled bool
		)
		if err := tx.QueryRow(ctx, `
			SELECT c.client_id, c.name, c.registration, c.blocked_at IS NOT NULL, u.disabled_at IS NOT NULL
			FROM deskdb.oauth_clients c, deskdb.users u WHERE c.id = $1 AND u.id = $2`,
			clientRow, userID).Scan(&c.ClientID, &c.Name, &c.Registration, &c.Blocked, &disabled); err != nil {
			return fmt.Errorf("oauth: read client of code: %w", err)
		}
		c.ID = clientRow
		switch {
		case c.ClientID != req.ClientID:
			return o.set(errInvalidGrant("the code was issued to another client"))
		case req.RedirectURI != redirectURI:
			return o.set(errInvalidGrant("redirect_uri is not the one of the authorization request"))
		case !pkceMatches(req.CodeVerifier, challenge):
			return o.set(errInvalidGrant("code_verifier does not match the code_challenge"))
		case c.Blocked, disabled:
			return o.set(errInvalidGrant("the code is not valid"))
		}
		var grants []api.TokenGrant
		if err := json.Unmarshal(grantsJSON, &grants); err != nil {
			return fmt.Errorf("oauth: read grants of code: %w", err)
		}
		// Access may have changed in the seconds since the approval.
		if err := auth.CheckOAuthGrants(ctx, tx, userID, grants); err != nil {
			return o.set(errInvalidGrant("the access approved is no longer yours to give"))
		}
		tokenID, access, err := auth.InsertOAuthToken(ctx, tx, auth.OAuthToken{
			UserID: userID, ClientName: c.Name, ClientID: c.ClientID, Grants: grants,
			TwoFactor: twoFactor, Resource: resource, TTL: accessTTL,
		})
		if err != nil {
			return err
		}
		refresh, refreshHash, err := kernel.NewToken(auth.OAuthRefreshPrefix)
		if err != nil {
			return err
		}
		var connID uuid.UUID
		if err := tx.QueryRow(ctx, `
			INSERT INTO deskdb.oauth_connections (user_id, client_id, token_id, redirect_uri, refresh_hash, refresh_expires_at, expires_at)
			VALUES ($1, $2, $3, $4, $5,
			        least(now() + make_interval(secs => $6), now() + make_interval(days => $7)),
			        now() + make_interval(days => $7))
			RETURNING id`,
			userID, clientRow, tokenID, redirectURI, refreshHash, refreshTTL.Seconds(), days).Scan(&connID); err != nil {
			return fmt.Errorf("oauth: store connection: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.oauth_codes SET connection_id = $2 WHERE hash = $1`, hash, connID); err != nil {
			return fmt.Errorf("oauth: link code: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.oauth_clients SET last_used_at = now() WHERE id = $1`, clientRow); err != nil {
			return fmt.Errorf("oauth: touch client: %w", err)
		}
		answer = tokenAnswer{AccessToken: access, TokenType: "Bearer", ExpiresIn: int(accessTTL.Seconds()),
			RefreshToken: refresh, Scope: strings.Join(capabilitiesOf(grants), " ")}
		return nil
	})
	if err != nil {
		return tokenAnswer{}, err
	}
	return answer, o.err
}

// refresh rotates a connection's tokens. A refresh token works once; a
// rotated-out one presented again ends the whole connection, since one of
// the two holders is not the app (OAuth 2.1 section 4.3.1).
func (s *Server) refresh(ctx context.Context, req tokenRequest) (tokenAnswer, error) {
	var (
		answer tokenAnswer
		o      outcome
	)
	if !strings.HasPrefix(req.RefreshToken, auth.OAuthRefreshPrefix) {
		return tokenAnswer{}, errInvalidGrant("the refresh token is not valid")
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		hash := kernel.TokenDigest(req.RefreshToken)
		var (
			connID, tokenID, userID uuid.UUID
			clientID                string
			blocked, expired, first bool
			left                    float64
		)
		err := tx.QueryRow(ctx, `
			SELECT n.id, n.token_id, n.user_id, c.client_id, c.blocked_at IS NOT NULL,
			       n.refresh_expires_at <= now() OR n.expires_at <= now(), n.refreshed_at IS NULL,
			       extract(epoch FROM n.expires_at - now())::float8
			FROM deskdb.oauth_connections n JOIN deskdb.oauth_clients c ON c.id = n.client_id
			WHERE n.refresh_hash = $1 AND n.ended_at IS NULL
			FOR UPDATE OF n`, hash).Scan(&connID, &tokenID, &userID, &clientID, &blocked, &expired, &first, &left)
		if errors.Is(err, pgx.ErrNoRows) {
			return o.set(s.refreshReplay(ctx, tx, hash))
		}
		if err != nil {
			return fmt.Errorf("oauth: read connection: %w", err)
		}
		if clientID != req.ClientID {
			return o.set(errInvalidGrant("the refresh token was issued to another client"))
		}
		end := func(reason, desc string) error {
			if _, err := s.endConnection(ctx, tx, connID, reason, nil); err != nil {
				return err
			}
			return o.set(errInvalidGrant(desc))
		}
		switch {
		case expired:
			return end("expired", "the connection has expired; connect the app again")
		case blocked:
			return end("client_blocked", "this app was removed by an admin of this instance")
		}
		off, err := s.switchedOff(ctx)
		if err != nil {
			return err
		}
		if off {
			return end("oauth_off", "OAuth is switched off on this instance")
		}
		access, grants, err := auth.RotateOAuthToken(ctx, tx, tokenID, min(accessTTL, time.Duration(left*float64(time.Second))))
		if errors.Is(err, auth.ErrTokenGone) {
			return end("token_revoked", "the app's access was revoked; connect it again")
		}
		if err != nil {
			return err
		}
		refresh, refreshHash, err := kernel.NewToken(auth.OAuthRefreshPrefix)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.oauth_connections SET
				retired_refresh_hashes = (array_prepend(refresh_hash, retired_refresh_hashes))[1:$3],
				refresh_hash = $2,
				refresh_expires_at = least(now() + make_interval(secs => $4), expires_at),
				refreshed_at = now()
			WHERE id = $1`, connID, refreshHash, retiredRefreshKept, refreshTTL.Seconds()); err != nil {
			return fmt.Errorf("oauth: rotate refresh token: %w", err)
		}
		// A connection that refreshes keeps its client in use, so the sweep
		// does not take it while the connection is between two grants. At
		// most once an hour, to spare the row.
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.oauth_clients SET last_used_at = now()
			WHERE client_id = $1 AND (last_used_at IS NULL OR last_used_at < now() - interval '1 hour')`, clientID); err != nil {
			return fmt.Errorf("oauth: touch client: %w", err)
		}
		if first {
			if err := audit.Record(ctx, tx, audit.Entry{
				ActorID: &userID, Action: audit.OAuthConnectionRefresh, ObjectType: "oauth_connection", ObjectID: connID.String(),
				Details: map[string]any{"first": true},
			}); err != nil {
				return err
			}
		}
		answer = tokenAnswer{AccessToken: access, TokenType: "Bearer",
			ExpiresIn:    int(min(accessTTL, time.Duration(left*float64(time.Second))).Seconds()),
			RefreshToken: refresh, Scope: strings.Join(capabilitiesOf(grants), " ")}
		return nil
	})
	if err != nil {
		return tokenAnswer{}, err
	}
	return answer, o.err
}

// refreshReplay handles a refresh token that is not current: when it is a
// rotated-out one, its connection ends. Either way the answer is
// invalid_grant.
func (s *Server) refreshReplay(ctx context.Context, tx pgx.Tx, hash []byte) error {
	var (
		connID, userID uuid.UUID
		ended          bool
	)
	err := tx.QueryRow(ctx, `
		SELECT id, user_id, ended_at IS NOT NULL FROM deskdb.oauth_connections
		WHERE retired_refresh_hashes @> ARRAY[$1::bytea] FOR UPDATE`, hash).Scan(&connID, &userID, &ended)
	if errors.Is(err, pgx.ErrNoRows) {
		return errInvalidGrant("the refresh token is not valid")
	}
	if err != nil {
		return fmt.Errorf("oauth: look for a replay: %w", err)
	}
	if err := audit.Record(ctx, tx, audit.Entry{
		ActorID: &userID, Action: audit.OAuthReplayDetected, ObjectType: "oauth_connection", ObjectID: connID.String(),
		Details: map[string]any{"kind": "refresh_token", "connectionEnded": !ended},
	}); err != nil {
		return err
	}
	if !ended {
		if _, err := s.endConnection(ctx, tx, connID, "refresh_replay", nil); err != nil {
			return err
		}
	}
	return errInvalidGrant("the refresh token was already used; the connection has ended")
}

// endConnection ends a connection and revokes its tokens, recording who did
// it (nil: the server itself) and why. It reports whether it was live.
func (s *Server) endConnection(ctx context.Context, tx pgx.Tx, id uuid.UUID, reason string, actorID *uuid.UUID) (bool, error) {
	var (
		tokenID, userID uuid.UUID
		clientName      string
	)
	err := tx.QueryRow(ctx, `
		UPDATE deskdb.oauth_connections n SET ended_at = now(), end_reason = $2, refresh_hash = NULL
		FROM deskdb.oauth_clients c
		WHERE n.id = $1 AND n.ended_at IS NULL AND c.id = n.client_id
		RETURNING n.token_id, n.user_id, c.name`, id, reason).Scan(&tokenID, &userID, &clientName)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("oauth: end connection: %w", err)
	}
	if err := auth.RevokeOAuthTokens(ctx, tx, []uuid.UUID{tokenID}); err != nil {
		return false, err
	}
	if actorID == nil {
		// The person whose connection it was is who the event concerns.
		actorID = &userID
	}
	return true, audit.Record(ctx, tx, audit.Entry{
		ActorID: actorID, Action: audit.OAuthConnectionRevoke, ObjectType: "oauth_connection", ObjectID: id.String(),
		Details: map[string]any{"client": clientName, "reason": reason, "user": userID.String()},
	})
}

// revoke is token revocation (RFC 7009): the app ends its own connection
// with its access or refresh token. The answer is 200 whatever the token
// was, so it tells nothing about tokens.
func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	if limited(w, r, s.tokenLimit) {
		return
	}
	form, oe := readForm(r)
	if oe != nil {
		writeOAuthError(w, oe)
		return
	}
	for _, v := range form {
		if len(v) > 1 {
			writeOAuthError(w, errInvalidRequest("a parameter is given more than once"))
			return
		}
	}
	token, clientID := form.Get("token"), form.Get("client_id")
	if token == "" {
		writeOAuthError(w, errInvalidRequest("token is missing"))
		return
	}
	if clientID == "" {
		writeOAuthError(w, &oauthError{http.StatusUnauthorized, "invalid_client", "client_id is missing"})
		return
	}
	if len(token) <= 200 {
		var where string
		switch {
		case strings.HasPrefix(token, auth.OAuthRefreshPrefix):
			where = `n.refresh_hash = $1 OR n.retired_refresh_hashes @> ARRAY[$1::bytea]`
		case auth.IsOAuthAccess(token):
			where = `n.token_id = (SELECT id FROM deskdb.api_tokens WHERE hash = $1 AND kind = 'oauth')`
		}
		if where != "" {
			err := pgx.BeginFunc(r.Context(), s.pool, func(tx pgx.Tx) error {
				var id uuid.UUID
				err := tx.QueryRow(r.Context(), `
					SELECT n.id FROM deskdb.oauth_connections n JOIN deskdb.oauth_clients c ON c.id = n.client_id
					WHERE (`+where+`) AND c.client_id = $2 AND n.ended_at IS NULL
					FOR UPDATE OF n`, kernel.TokenDigest(token), clientID).Scan(&id)
				if errors.Is(err, pgx.ErrNoRows) {
					return nil
				}
				if err != nil {
					return fmt.Errorf("oauth: find connection to revoke: %w", err)
				}
				_, err = s.endConnection(r.Context(), tx, id, "revoked_by_app", nil)
				return err
			})
			if err != nil {
				s.fail(w, "revoke", err)
				return
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
}
