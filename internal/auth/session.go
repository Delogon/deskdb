package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/ratelimit"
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

// tokenHash is how a token is stored. Every token it sees is 32 random bytes
// from kernel.NewToken, so a fast hash is right here: there is nothing to
// guess, and a slow password hash would only cost time on every request.
// Passwords go through hashPassword instead.
func tokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// proof is how a person proved who they are when a session opens: the
// methods, such as password and totp, and whether they add up to two factors.
type proof struct {
	methods   []string
	twoFactor bool
}

// oneFactor is the proof of a sign-in with a single method.
func oneFactor(method string) proof { return proof{methods: []string{method}} }

// createSession opens a session for the actor and returns it with the token.
func createSession(ctx context.Context, q dbtx, actor Actor, cfg *kernel.Config, client Client, p proof) (Session, error) {
	_, raw, err := kernel.NewToken()
	if err != nil {
		return Session{}, err
	}
	token := sessionTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	actor.Methods, actor.TwoFactor = strings.Join(p.methods, "+"), p.twoFactor
	session := Session{ID: kernel.NewID(), Token: token, Actor: actor}

	err = q.QueryRow(ctx, `
		INSERT INTO deskdb.sessions
			(id, user_id, token_hash, idle_expires_at, absolute_expires_at, user_agent, ip,
			 auth_methods, two_factor)
		VALUES ($1, $2, $3, now() + make_interval(secs => $4), now() + make_interval(secs => $5), $6, $7, $8, $9)
		RETURNING authenticated_at`,
		session.ID, actor.UserID, tokenHash(token),
		cfg.SessionIdle.Seconds(), cfg.SessionAbsolute.Seconds(),
		clipText(client.UserAgent, 256), CleanIP(client.IP), p.methods, p.twoFactor).
		Scan(&session.Actor.AuthenticatedAt)
	if err != nil {
		return Session{}, fmt.Errorf("auth: create session: %w", err)
	}
	session.Actor.SessionID = session.ID
	return session, nil
}

// Lookup resolves a session token into its actor. A token that is unknown,
// revoked, expired or disabled is an authentication failure like any other.
func (s *Service) Lookup(ctx context.Context, token string) (Resolved, error) {
	if token == "" || len(token) > 200 || IsAPIToken(token) {
		return Resolved{}, kernel.Unauthorized()
	}

	var (
		actor     Actor
		email     string
		stale     bool
		hasFactor bool
	)
	// An instance admin's session also ends after adminIdle without activity
	// (M5-S11), which can be shorter than the idle time of other sessions.
	err := s.pool.QueryRow(ctx, `
		SELECT s.id, u.id, u.email, u.name, u.is_admin,
		       s.last_seen_at < now() - make_interval(secs => $2),
		       array_to_string(s.auth_methods, '+'), s.two_factor, s.authenticated_at,
		       u.is_admin AND (
		         EXISTS (SELECT 1 FROM deskdb.user_totp t WHERE t.user_id = u.id AND t.confirmed_at IS NOT NULL)
		         OR EXISTS (SELECT 1 FROM deskdb.user_passkeys p WHERE p.user_id = u.id))
		FROM deskdb.sessions s
		JOIN deskdb.users u ON u.id = s.user_id
		WHERE s.token_hash = $1
		  AND s.kind = 'session'
		  AND s.revoked_at IS NULL
		  AND s.idle_expires_at > now()
		  AND s.absolute_expires_at > now()
		  AND (NOT u.is_admin OR s.last_seen_at > now() - make_interval(secs => $3))
		  AND u.disabled_at IS NULL`,
		tokenHash(token), touchInterval.Seconds(), s.adminIdle(ctx).Seconds(),
	).Scan(&actor.SessionID, &actor.UserID, &email, &actor.Name, &actor.IsAdmin, &stale,
		&actor.Methods, &actor.TwoFactor, &actor.AuthenticatedAt, &hasFactor)
	if errors.Is(err, pgx.ErrNoRows) {
		return Resolved{}, kernel.Unauthorized()
	}
	if err != nil {
		return Resolved{}, fmt.Errorf("auth: look up session: %w", err)
	}
	actor.Email = email
	actor.EnrolmentRequired = actor.IsAdmin && !hasFactor && s.requireAdminSecondFactor(ctx)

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

// SignOut ends the actor's session and records it. The event names the user,
// never the session.
func (s *Service) SignOut(ctx context.Context, actor Actor) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE deskdb.sessions SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL`, actor.SessionID)
		if err != nil {
			return fmt.Errorf("auth: revoke session: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &actor.UserID, Action: audit.AuthSignOut, ObjectType: "user", ObjectID: actor.UserID.String(),
		})
	})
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
		SELECT s.id, u.id, u.email, u.name, u.is_admin, s.two_factor
		FROM deskdb.sessions s
		JOIN deskdb.users u ON u.id = s.user_id
		WHERE s.id = ANY($1)
		  AND s.kind = 'session'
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
		if err := rows.Scan(&sessionID, &actor.UserID, &actor.Email, &actor.Name, &actor.IsAdmin, &actor.TwoFactor); err != nil {
			return nil, fmt.Errorf("auth: read live sessions: %w", err)
		}
		actor.SessionID = sessionID
		out[sessionID] = actor
	}
	return out, rows.Err()
}

// Middleware resolves the credential of every API request: the session
// cookie, or else an `Authorization: Bearer` header carrying a personal access
// token or, for clients without cookies, a session token. A personal access
// token is only ever read from the header, never from a cookie, so it cannot
// sign anyone in to the web app.
//
// A missing or invalid credential is not an error here: public endpoints
// exist, and protected ones refuse through Protected.
//
// A signed-in request also counts against its user's rate limit and, when it
// carries a token, against the token's.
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
			const bearer = "Bearer "
			if h := r.Header.Get("Authorization"); len(h) > len(bearer) && strings.EqualFold(h[:len(bearer)], bearer) {
				token = strings.TrimSpace(h[len(bearer):])
			}
		}
		if token == "" {
			next.ServeHTTP(w, r)
			return
		}

		lookupCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		var (
			actor   Actor
			grant   *authz.Grant
			sliding bool
		)
		if IsAPIToken(token) {
			if fromCookie {
				next.ServeHTTP(w, r)
				return
			}
			var err error
			if actor, grant, err = s.LookupToken(lookupCtx, token); err != nil {
				next.ServeHTTP(w, r)
				return
			}
		} else {
			resolved, err := s.Lookup(lookupCtx, token)
			// While the trusted proxy names a user, a session counts only
			// if it belongs to that user.
			if err != nil || (fromProxy && !s.proxyOwns(lookupCtx, proxy.User, resolved.Actor.UserID)) {
				next.ServeHTTP(w, r)
				return
			}
			actor, sliding = resolved.Actor, resolved.Sliding
		}
		if info := httpx.Info(r); info != nil {
			info.SetUser(actor.UserID)
		}
		if !s.allowRequest(w, r, actor) {
			return
		}
		if actor.EnrolmentRequired && (actor.ViaToken() || !mayEnrol(r)) {
			httpx.WriteProblemType(w, r, http.StatusForbidden, httpx.ProblemTypePrefix+kernel.CodeSecondFactorEnrolment,
				"Forbidden", "Set up a second factor first: instance admins must use an authenticator app or a passkey.")
			return
		}
		if sliding && fromCookie {
			w.Header().Add("Set-Cookie", s.cookieHeader(token, int(s.cfg.SessionIdle.Seconds())))
		}
		ctx := WithActor(r.Context(), actor)
		ctx = authz.WithAuthentication(ctx, actor.TwoFactor)
		if actor.ViaToken() {
			// What a token writes says in record history that it came
			// through the API.
			ctx = history.WithSource(ctx, history.SourceAPI)
			ctx = audit.WithToken(ctx, actor.TokenID.String())
		}
		if grant != nil {
			ctx = authz.WithGrant(ctx, grant)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// allowRequest applies the per-user and per-token rate limits and describes
// them in the RateLimit-Policy and RateLimit headers. It answers 429 itself
// when a limit is spent.
func (s *Service) allowRequest(w http.ResponseWriter, r *http.Request, actor Actor) bool {
	type policy struct {
		name    string
		limiter *ratelimit.Limiter
		state   ratelimit.State
	}
	policies := []policy{{name: "user", limiter: s.perUser}}
	if actor.ViaToken() {
		policies = append(policies, policy{name: "token", limiter: s.perToken})
	}
	// The headers describe the policy that binds: a refused one, or else the
	// one with the fewest requests left.
	tightest := 0
	for i := range policies {
		key := actor.UserID.String()
		if policies[i].name == "token" {
			key = actor.TokenID.String()
		}
		policies[i].state = policies[i].limiter.Take(key)
		cur, best := policies[i].state, policies[tightest].state
		if best.OK && (!cur.OK || cur.Remaining < best.Remaining) {
			tightest = i
		}
	}

	defs := make([]string, len(policies))
	for i, p := range policies {
		defs[i] = fmt.Sprintf("%q;q=%d;w=60", p.name, p.limiter.PerMinute())
	}
	h := w.Header()
	h.Set("RateLimit-Policy", strings.Join(defs, ", "))
	t := policies[tightest]
	reset := t.state.Reset
	if !t.state.OK {
		reset = t.state.RetryAfter
	}
	h.Set("RateLimit", fmt.Sprintf("%q;r=%d;t=%d", t.name, t.state.Remaining, seconds(reset)))
	if t.state.OK {
		return true
	}
	h.Set("Retry-After", strconv.Itoa(seconds(t.state.RetryAfter)))
	what := "your account"
	if t.name == "token" {
		what = "this API token"
	}
	httpx.WriteProblem(w, r, http.StatusTooManyRequests, "Too Many Requests",
		"Too many requests for "+what+". Try again later.")
	return false
}

// seconds rounds a wait up to whole seconds, at least one.
func seconds(d time.Duration) int {
	return max(1, int((d+time.Second-1)/time.Second))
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

// enrolmentPaths are the routes a session may use while its instance admin
// still has to set up a second factor (M5-S11): reading the session, the
// enrolment of an authenticator app or a passkey, confirming who the person
// is, and signing out. (The recovery kit step of the first-run setup comes
// after the factor.) The
// sign-in routes stay open so that another account can sign in on the same
// browser; they open a session of their own.
var enrolmentPaths = map[string]bool{
	"/auth/session":                       true,
	"/auth/sign-out":                      true,
	"/auth/identities":                    true, // the confirmation asks whether the account has a password
	"/auth/locale":                        true,
	"/auth/two-factor":                    true,
	"/auth/two-factor/totp":               true,
	"/auth/two-factor/totp/confirm":       true,
	"/auth/two-factor/recovery-codes":     true,
	"/auth/passkeys/options":              true,
	"/auth/passkeys":                      true,
	"/auth/reauthenticate":                true,
	"/auth/reauthenticate/options":        true,
	"/auth/sign-in":                       true,
	"/auth/sign-in/second-factor":         true,
	"/auth/sign-in/second-factor/passkey": true,
	"/auth/passkey/options":               true,
	"/auth/passkey/sign-in":               true,
	"/setup":                              true,
}

// mayEnrol reports whether a request is one an admin without a second factor
// may make.
func mayEnrol(r *http.Request) bool {
	path, ok := strings.CutPrefix(r.URL.Path, httpx.APIPrefix)
	if !ok {
		return false
	}
	path = strings.TrimSuffix(path, "/")
	return enrolmentPaths[path]
}
