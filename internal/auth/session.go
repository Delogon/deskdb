package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// sessionTokenPrefix namespaces session tokens, so a token of another kind is
// never looked up as a session.
const sessionTokenPrefix = "sess_"

// touchInterval is how rarely a busy session writes its idle expiry back.
const touchInterval = time.Minute

// Session is a session together with its token. The token is handed out once
// and never stored.
type Session struct {
	ID    uuid.UUID
	Token string
	Actor Actor
}

// Resolved is what the middleware found for a request.
type Resolved struct {
	Session
	// Sliding is true when the idle expiry was just extended, so the cookie
	// should be sent to the browser again.
	Sliding bool
}

func tokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// createSession opens a session for the actor and returns it with the token.
func createSession(ctx context.Context, q dbtx, actor Actor, cfg *kernel.Config, client Client) (Session, error) {
	_, raw, err := kernel.NewToken()
	if err != nil {
		return Session{}, err
	}
	token := sessionTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	session := Session{ID: kernel.NewID(), Token: token, Actor: actor}

	_, err = q.Exec(ctx, `
		INSERT INTO deskdb.sessions
			(id, user_id, token_hash, idle_expires_at, absolute_expires_at, user_agent, ip)
		VALUES ($1, $2, $3, now() + make_interval(secs => $4), now() + make_interval(secs => $5), $6, $7)`,
		session.ID, actor.UserID, tokenHash(token),
		cfg.SessionIdle.Seconds(), cfg.SessionAbsolute.Seconds(),
		clipText(client.UserAgent, 256), CleanIP(client.IP))
	if err != nil {
		return Session{}, fmt.Errorf("auth: create session: %w", err)
	}
	return session, nil
}

// Lookup resolves a session token into its actor. A token that is unknown,
// revoked, expired or disabled is an authentication failure like any other.
func (s *Service) Lookup(ctx context.Context, token string) (Resolved, error) {
	if token == "" || len(token) > 200 {
		return Resolved{}, kernel.Unauthorized()
	}

	var (
		actor Actor
		email string
		stale bool
	)
	err := s.pool.QueryRow(ctx, `
		SELECT s.id, u.id, u.email, u.name, u.is_admin,
		       s.last_seen_at < now() - make_interval(secs => $2)
		FROM deskdb.sessions s
		JOIN deskdb.users u ON u.id = s.user_id
		WHERE s.token_hash = $1
		  AND s.revoked_at IS NULL
		  AND s.idle_expires_at > now()
		  AND s.absolute_expires_at > now()
		  AND u.disabled_at IS NULL`,
		tokenHash(token), touchInterval.Seconds(),
	).Scan(&actor.SessionID, &actor.UserID, &email, &actor.Name, &actor.IsAdmin, &stale)
	if errors.Is(err, pgx.ErrNoRows) {
		return Resolved{}, kernel.Unauthorized()
	}
	if err != nil {
		return Resolved{}, fmt.Errorf("auth: look up session: %w", err)
	}
	actor.Email = email

	resolved := Resolved{Session: Session{ID: actor.SessionID, Token: token, Actor: actor}}
	if stale {
		// Extend the idle expiry. A failed write is not fatal: the session
		// simply keeps its old expiry.
		tag, err := s.pool.Exec(ctx, `
			UPDATE deskdb.sessions
			SET last_seen_at = now(), idle_expires_at = now() + make_interval(secs => $2)
			WHERE id = $1 AND revoked_at IS NULL`,
			actor.SessionID, s.cfg.SessionIdle.Seconds())
		if err == nil && tag.RowsAffected() == 1 {
			resolved.Sliding = true
		}
	}
	return resolved, nil
}

// Revoke ends a session.
func (s *Service) Revoke(ctx context.Context, sessionID uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `UPDATE deskdb.sessions SET revoked_at = now() WHERE id = $1`, sessionID)
	if err != nil {
		return fmt.Errorf("auth: revoke session: %w", err)
	}
	return nil
}

// LiveSessions returns the actors of the given sessions that are still valid,
// by session id. A session is valid on the same terms as in Lookup, but it is
// not extended here: a connection that stays open never keeps a session alive.
func LiveSessions(ctx context.Context, pool *pgxpool.Pool, ids []uuid.UUID) (map[uuid.UUID]Actor, error) {
	out := make(map[uuid.UUID]Actor, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := pool.Query(ctx, `
		SELECT s.id, u.id, u.email, u.name, u.is_admin
		FROM deskdb.sessions s
		JOIN deskdb.users u ON u.id = s.user_id
		WHERE s.id = ANY($1)
		  AND s.revoked_at IS NULL
		  AND s.idle_expires_at > now()
		  AND s.absolute_expires_at > now()
		  AND u.disabled_at IS NULL`, ids)
	if err != nil {
		return nil, fmt.Errorf("auth: read live sessions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var sessionID uuid.UUID
		var actor Actor
		if err := rows.Scan(&sessionID, &actor.UserID, &actor.Email, &actor.Name, &actor.IsAdmin); err != nil {
			return nil, fmt.Errorf("auth: read live sessions: %w", err)
		}
		actor.SessionID = sessionID
		out[sessionID] = actor
	}
	return out, rows.Err()
}

// Middleware resolves the session cookie of every API request. A missing or
// invalid session is not an error here: public endpoints exist, and protected
// ones refuse through Protected.
func (s *Service) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxy, fromProxy := s.readProxy(r)
		if fromProxy {
			r = r.WithContext(context.WithValue(r.Context(), proxyKey{}, proxy))
		}
		token := ""
		fromCookie := false
		if c, err := r.Cookie(s.cfg.CookieName); err == nil && c.Value != "" {
			token = c.Value
			fromCookie = true
		}
		if token == "" {
			// Clients without cookies may send the same token as a bearer.
			const bearer = "Bearer "
			if h := r.Header.Get("Authorization"); len(h) > len(bearer) && h[:len(bearer)] == bearer {
				token = h[len(bearer):]
			}
		}
		if token == "" {
			next.ServeHTTP(w, r)
			return
		}

		lookupCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		resolved, err := s.Lookup(lookupCtx, token)
		if err != nil || (fromProxy && !s.proxyOwns(lookupCtx, proxy.User, resolved.Actor.UserID)) {
			next.ServeHTTP(w, r)
			return
		}
		if info := httpx.Info(r); info != nil {
			info.SetUser(resolved.Actor.UserID)
		}
		if resolved.Sliding && fromCookie {
			w.Header().Add("Set-Cookie", s.cookieHeader(token, int(s.cfg.SessionIdle.Seconds())))
		}
		next.ServeHTTP(w, r.WithContext(WithActor(r.Context(), resolved.Actor)))
	})
}

// cookieHeader builds the session cookie header. A negative maxAge removes it.
func (s *Service) cookieHeader(token string, maxAge int) string {
	c := &http.Cookie{
		Name:     s.cfg.CookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	}
	if maxAge < 0 {
		c.Expires = time.Unix(1, 0).UTC()
	}
	return c.String()
}

// clearCookieHeader removes the session cookie from the browser.
func (s *Service) clearCookieHeader() string {
	return s.cookieHeader("", -1)
}
