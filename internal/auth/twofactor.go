package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/secrets"
)

// EndCredentials ends everything a person could still sign in or reset with,
// inside tx: their sessions and API tokens are revoked, and pending sign-ins,
// unused password reset links and sign-up links for their address are
// dropped. It says how many sessions it ended.
func EndCredentials(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (sessionsEnded int64, err error) {
	tag, err := tx.Exec(ctx, `UPDATE deskdb.sessions SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`, userID)
	if err != nil {
		return 0, fmt.Errorf("auth: end sessions: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE deskdb.api_tokens SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`, userID); err != nil {
		return 0, fmt.Errorf("auth: end tokens: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM deskdb.auth_challenges WHERE user_id = $1`, userID); err != nil {
		return 0, fmt.Errorf("auth: drop challenges: %w", err)
	}
	// Links issued before may not work again later: the mailbox, or the
	// device, may be the reason they are ended.
	if _, err := tx.Exec(ctx, `DELETE FROM deskdb.password_resets WHERE user_id = $1 AND used_at IS NULL`, userID); err != nil {
		return 0, fmt.Errorf("auth: drop reset links: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM deskdb.pending_signups WHERE lower(email) = (SELECT lower(email) FROM deskdb.users WHERE id = $1)`, userID); err != nil {
		return 0, fmt.Errorf("auth: drop sign-up links: %w", err)
	}
	return tag.RowsAffected(), nil
}

// RemoveSecondFactors deletes every second factor of an account inside tx
// (authenticator app, passkeys, recovery codes) and its pending sign-ins, and
// says how many of each there were, under "totp", "passkeys" and
// "recoveryCodes".
func RemoveSecondFactors(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (map[string]int64, error) {
	counts := map[string]int64{}
	for name, table := range map[string]string{"totp": "user_totp", "passkeys": "user_passkeys", "recoveryCodes": "user_recovery_codes"} {
		tag, err := tx.Exec(ctx, `DELETE FROM deskdb.`+table+` WHERE user_id = $1`, userID)
		if err != nil {
			return nil, fmt.Errorf("auth: remove %s: %w", name, err)
		}
		counts[name] = tag.RowsAffected()
	}
	if _, err := tx.Exec(ctx, `DELETE FROM deskdb.auth_challenges WHERE user_id = $1`, userID); err != nil {
		return nil, fmt.Errorf("auth: drop challenges: %w", err)
	}
	return counts, nil
}

// Two-factor authentication. After the first factor (a password, a provider
// or the trusted proxy), an account with a second factor gets a pending
// sign-in instead of a session: a row in deskdb.auth_challenges, bound to the
// browser by a cookie. The second factor (a code from an authenticator app, a
// recovery code or a passkey) turns it into a session that records both
// factors. A passkey that verified the person signs in on its own and counts
// as two factors.
//
// Changing factors and creating API tokens are sensitive: the session must
// have proved who the person is within recentAuthWindow, at sign-in or with
// POST /auth/reauthenticate.

const (
	// recentAuthWindow is how long a sign-in or a confirmation allows
	// sensitive actions.
	recentAuthWindow = 15 * time.Minute
	// secondFactorTTL is how long a pending sign-in waits for its second
	// factor.
	secondFactorTTL = 10 * time.Minute
	// ceremonyTTL is how long a WebAuthn ceremony may take.
	ceremonyTTL = 5 * time.Minute
	// maxSecondFactorAttempts wrong answers end a pending sign-in; the
	// person starts again with the first factor, which is rate-limited too.
	maxSecondFactorAttempts = 5
	recoveryCodeCount       = 10
	maxPasskeys             = 20
	// mfaCookie holds a pending sign-in, so only the browser that started it
	// can finish it.
	mfaCookie = "deskdb_mfa"
)

// The methods a session records.
const (
	MethodPassword     = "password"
	MethodSetup        = "setup"
	MethodTOTP         = "totp"
	MethodRecoveryCode = "recovery_code"
	MethodPasskey      = "passkey"
)

// The purposes of a challenge row.
const (
	purposeSecondFactor    = "second_factor"
	purposePasskeySignIn   = "passkey_sign_in"
	purposePasskeyRegister = "passkey_register"
	purposeReauthenticate  = "reauthenticate"
)

// ErrNoSecretKey tells the person why an authenticator app cannot be set up.
var errNoSecretKey = kernel.Conflict("Authenticator apps need a secret key on the server to store their secrets. " +
	"Ask your administrator to set DESKDB_SECRET_KEY, or use a passkey.")

// SetSecrets gives the service the keyring that seals TOTP secrets. Without
// one, authenticator apps cannot be set up, and those set up before cannot be
// used.
func (s *Service) SetSecrets(k *secrets.Keyring) { s.keys = k }

// SignInOutcome is the result of a first factor: a session, or a sign-in
// waiting for its second factor.
type SignInOutcome struct {
	Session *Session
	Pending *PendingSignIn
}

// PendingSignIn is a sign-in waiting for its second factor. Token goes into
// the browser's cookie; Methods are the second factors the account has.
type PendingSignIn struct {
	Token   string
	Methods []string
}

// requireRecent refuses a sensitive action when the session has not proved
// who the person is recently.
func requireRecent(actor Actor) error {
	if actor.ViaToken() {
		return kernel.Forbidden("API tokens cannot do this. Sign in to the web app instead.")
	}
	if time.Since(actor.AuthenticatedAt) > recentAuthWindow {
		return kernel.ForbiddenWithCode(kernel.CodeReauthenticate,
			"Confirm it is you first: enter your password, a code from your authenticator app, or use a passkey.")
	}
	return nil
}

// RequireRecent is requireRecent for other packages: sensitive account and
// workspace-security changes need a session that confirmed itself lately.
func RequireRecent(actor Actor) error { return requireRecent(actor) }

// secondFactors lists the second factors of an account, in the order a
// sign-in offers them. A recovery code is listed only next to a real factor.
func secondFactors(ctx context.Context, q dbtx, userID uuid.UUID) ([]string, error) {
	var totp, codes, passkeys bool
	err := q.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.user_totp WHERE user_id = $1 AND confirmed_at IS NOT NULL),
		       EXISTS (SELECT 1 FROM deskdb.user_recovery_codes WHERE user_id = $1 AND used_at IS NULL),
		       EXISTS (SELECT 1 FROM deskdb.user_passkeys WHERE user_id = $1)`, userID).
		Scan(&totp, &codes, &passkeys)
	if err != nil {
		return nil, fmt.Errorf("auth: read second factors: %w", err)
	}
	var out []string
	if totp {
		out = append(out, MethodTOTP)
	}
	if passkeys {
		out = append(out, MethodPasskey)
	}
	if len(out) > 0 && codes {
		out = append(out, MethodRecoveryCode)
	}
	return out, nil
}

// securityOf describes how the actor's session was signed in.
func (s *Service) securityOf(ctx context.Context, q dbtx, actor Actor) (api.SessionSecurity, error) {
	factors, err := secondFactors(ctx, q, actor.UserID)
	if err != nil {
		return api.SessionSecurity{}, err
	}
	methods := []string{}
	if actor.Methods != "" {
		methods = strings.Split(actor.Methods, "+")
	}
	out := api.SessionSecurity{
		Methods:         methods,
		TwoFactor:       actor.TwoFactor,
		HasSecondFactor: slices.Contains(factors, MethodTOTP) || slices.Contains(factors, MethodPasskey),
	}
	out.EnrolmentRequired = actor.IsAdmin && !out.HasSecondFactor && s.requireAdminSecondFactor(ctx)
	if !actor.AuthenticatedAt.IsZero() {
		out.RecentUntil = actor.AuthenticatedAt.Add(recentAuthWindow).UTC()
	}
	return out, nil
}

// finishFirstFactor ends a sign-in whose first factor is proved: with a
// session when the account has no second factor, or else with a pending
// sign-in. It runs in the caller's transaction.
func (s *Service) finishFirstFactor(ctx context.Context, tx pgx.Tx, actor Actor, method string, client Client) (SignInOutcome, error) {
	factors, err := secondFactors(ctx, tx, actor.UserID)
	if err != nil {
		return SignInOutcome{}, err
	}
	if len(factors) == 0 {
		session, err := createSession(ctx, tx, actor, s.cfg, client, oneFactor(method))
		if err != nil {
			return SignInOutcome{}, err
		}
		if err := audit.Record(ctx, tx, audit.Entry{
			ActorID: &actor.UserID, Action: audit.AuthSignIn, ObjectType: "user", ObjectID: actor.UserID.String(),
			IP: CleanIP(client.IP), UserAgent: kernel.ClipBytes(client.UserAgent, 256),
			Details: map[string]any{"method": method, "result": "success"},
		}); err != nil {
			return SignInOutcome{}, err
		}
		return SignInOutcome{Session: &session}, nil
	}

	token, _, err := kernel.NewToken("")
	if err != nil {
		return SignInOutcome{}, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM deskdb.auth_challenges WHERE expires_at < now() - interval '1 hour'`); err != nil {
		return SignInOutcome{}, fmt.Errorf("auth: clear old challenges: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO deskdb.auth_challenges (purpose, token_hash, user_id, methods, expires_at)
		VALUES ($1, $2, $3, $4, now() + make_interval(secs => $5))`,
		purposeSecondFactor, kernel.TokenDigest(token), actor.UserID, []string{method}, secondFactorTTL.Seconds()); err != nil {
		return SignInOutcome{}, fmt.Errorf("auth: store pending sign-in: %w", err)
	}
	if err := audit.Record(ctx, tx, audit.Entry{
		ActorID: &actor.UserID, Action: audit.AuthSignIn, ObjectType: "user", ObjectID: actor.UserID.String(),
		IP: CleanIP(client.IP), UserAgent: kernel.ClipBytes(client.UserAgent, 256),
		Details: map[string]any{"method": method, "result": "second_factor_required"},
	}); err != nil {
		return SignInOutcome{}, err
	}
	return SignInOutcome{Pending: &PendingSignIn{Token: token, Methods: factors}}, nil
}

// pendingChallenge is a challenge row read for its owner.
type pendingChallenge struct {
	id       uuid.UUID
	userID   uuid.UUID
	methods  []string
	webauthn []byte
	attempts int
}

// errNoPendingSignIn is the answer for an unknown, used or expired pending
// sign-in.
func errNoPendingSignIn() error {
	return kernel.Rejected("This sign-in has expired. Sign in again.")
}

// lockPending reads a browser's pending challenge of a purpose, locked.
func lockPending(ctx context.Context, tx pgx.Tx, token, purpose string) (pendingChallenge, error) {
	var c pendingChallenge
	if token == "" || len(token) > 200 {
		return c, errNoPendingSignIn()
	}
	var userID *uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT id, user_id, methods, webauthn, attempts FROM deskdb.auth_challenges
		WHERE token_hash = $1 AND purpose = $2 AND used_at IS NULL AND expires_at > now()
		FOR UPDATE`, kernel.TokenDigest(token), purpose).Scan(&c.id, &userID, &c.methods, &c.webauthn, &c.attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, errNoPendingSignIn()
	}
	if err != nil {
		return c, fmt.Errorf("auth: read pending sign-in: %w", err)
	}
	if userID != nil {
		c.userID = *userID
	}
	return c, nil
}

// PendingMethods returns the second factors a pending sign-in may use.
func (s *Service) PendingMethods(ctx context.Context, token string) ([]string, error) {
	var methods []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		c, err := lockPending(ctx, tx, token, purposeSecondFactor)
		if err != nil {
			return err
		}
		methods, err = secondFactors(ctx, tx, c.userID)
		return err
	})
	return methods, err
}

// userActor reads an account that may sign in.
func userActor(ctx context.Context, q dbtx, userID uuid.UUID) (Actor, error) {
	actor := Actor{UserID: userID}
	err := q.QueryRow(ctx, `
		SELECT email, name, is_admin FROM deskdb.users WHERE id = $1 AND disabled_at IS NULL`, userID).
		Scan(&actor.Email, &actor.Name, &actor.IsAdmin)
	if errors.Is(err, pgx.ErrNoRows) {
		return Actor{}, errNoPendingSignIn()
	}
	if err != nil {
		return Actor{}, fmt.Errorf("auth: read account: %w", err)
	}
	return actor, nil
}

// errWrongSecondFactor is the answer for a second factor that did not match.
var errWrongSecondFactor = kernel.Rejected("That did not work. Check the code and try again.")

// secondFactorRefusal is a wrong answer, noted by the transaction that
// counted it and reported once it has committed.
type secondFactorRefusal struct {
	method string
	reason string
	userID uuid.UUID
}

func (r *secondFactorRefusal) Error() string { return "auth: second factor refused: " + r.reason }

// CompleteSecondFactor finishes a pending sign-in with a second factor and
// opens a session that records both factors.
func (s *Service) CompleteSecondFactor(ctx context.Context, token string, in api.SecondFactorInput, client Client) (Session, error) {
	if ok, wait := s.perAddress.Allow("ip:" + client.IP); !ok {
		s.auditRefusal(ctx, nil, "", client, "second_factor", "rate_limited")
		return Session{}, kernel.TooMany(wait)
	}
	method, err := chosenFactor(in.Code, in.RecoveryCode, in.Passkey)
	if err != nil {
		return Session{}, err
	}

	var (
		session Session
		refused *secondFactorRefusal
		limited *rateLimited
	)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		refused, limited = nil, nil
		c, err := lockPending(ctx, tx, token, purposeSecondFactor)
		if err != nil {
			return err
		}
		if ok, wait := s.perSecondFactor.Allow(c.userID.String()); !ok {
			limited = &rateLimited{userID: c.userID, wait: wait}
			return nil
		}
		actor, err := userActor(ctx, tx, c.userID)
		if err != nil {
			return err
		}
		ok, detail, err := s.verifySecondFactor(ctx, tx, actor, method, in, c.webauthn)
		if err != nil {
			return err
		}
		if !ok {
			// The wrong answer is counted, and the last allowed one ends
			// the pending sign-in.
			if _, err := tx.Exec(ctx, `
				UPDATE deskdb.auth_challenges
				SET attempts = attempts + 1,
				    used_at = CASE WHEN attempts + 1 >= $2 THEN now() END
				WHERE id = $1`, c.id, maxSecondFactorAttempts); err != nil {
				return fmt.Errorf("auth: count attempt: %w", err)
			}
			refused = &secondFactorRefusal{method: method, reason: detail, userID: actor.UserID}
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.auth_challenges SET used_at = now() WHERE id = $1`, c.id); err != nil {
			return fmt.Errorf("auth: use pending sign-in: %w", err)
		}
		methods := append(slices.Clone(c.methods), method)
		if session, err = createSession(ctx, tx, actor, s.cfg, client, proof{methods: methods, twoFactor: true}); err != nil {
			return err
		}
		details := map[string]any{"method": strings.Join(methods, "+"), "result": "success"}
		if method == MethodRecoveryCode {
			var left int
			if err := tx.QueryRow(ctx, `
				SELECT count(*) FROM deskdb.user_recovery_codes WHERE user_id = $1 AND used_at IS NULL`,
				actor.UserID).Scan(&left); err != nil {
				return fmt.Errorf("auth: count recovery codes: %w", err)
			}
			details["recoveryCodesLeft"] = left
		}
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &actor.UserID, Action: audit.AuthSignIn, ObjectType: "user", ObjectID: actor.UserID.String(),
			IP: CleanIP(client.IP), UserAgent: kernel.ClipBytes(client.UserAgent, 256), Details: details,
		})
	})
	switch {
	case err != nil:
		return Session{}, err
	case refused != nil:
		s.auditWrongSecondFactor(ctx, refused, client)
		return Session{}, errWrongSecondFactor
	case limited != nil:
		s.auditRefusal(ctx, &limited.userID, "", client, "second_factor", "rate_limited")
		return Session{}, kernel.TooMany(limited.wait)
	}
	return session, nil
}

// rateLimited carries a refusal for too many attempts out of a transaction.
type rateLimited struct {
	userID uuid.UUID
	wait   time.Duration
}

func (r *rateLimited) Error() string { return "auth: too many attempts" }

// chosenFactor names the one second factor the input carries.
func chosenFactor(code, recovery string, passkey map[string]any) (string, error) {
	var methods []string
	if strings.TrimSpace(code) != "" {
		methods = append(methods, MethodTOTP)
	}
	if strings.TrimSpace(recovery) != "" {
		methods = append(methods, MethodRecoveryCode)
	}
	if len(passkey) > 0 {
		methods = append(methods, MethodPasskey)
	}
	if len(methods) != 1 {
		return "", kernel.Invalid("Give one of a code, a recovery code or a passkey.")
	}
	return methods[0], nil
}

// verifySecondFactor checks one second factor of the actor. A wrong answer is
// ok=false with the reason for the audit log; err is for failures.
func (s *Service) verifySecondFactor(ctx context.Context, tx pgx.Tx, actor Actor, method string,
	in api.SecondFactorInput, ceremony []byte) (ok bool, reason string, err error) {
	switch method {
	case MethodTOTP:
		return s.checkTOTP(ctx, tx, actor.UserID, in.Code)
	case MethodRecoveryCode:
		return useRecoveryCode(ctx, tx, actor.UserID, in.RecoveryCode)
	case MethodPasskey:
		if ceremony == nil {
			return false, "passkey_not_started", nil
		}
		return s.checkPasskey(ctx, tx, actor, ceremony, in.Passkey)
	}
	return false, "unknown_method", nil
}

// checkTOTP accepts a code of the account's confirmed authenticator app once.
func (s *Service) checkTOTP(ctx context.Context, tx pgx.Tx, userID uuid.UUID, code string) (bool, string, error) {
	var (
		sealed   []byte
		lastStep int64
	)
	err := tx.QueryRow(ctx, `
		SELECT secret, last_step FROM deskdb.user_totp
		WHERE user_id = $1 AND confirmed_at IS NOT NULL
		FOR UPDATE`, userID).Scan(&sealed, &lastStep)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, "no_totp", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("auth: read authenticator app: %w", err)
	}
	secret, err := s.keys.Open(sealed, totpContext(userID))
	if err != nil {
		return false, "", fmt.Errorf("auth: open authenticator app secret: %w", err)
	}
	step, ok := matchTOTP(secret, code, s.now(), lastStep)
	if !ok {
		return false, "invalid_code", nil
	}
	if _, err := tx.Exec(ctx, `UPDATE deskdb.user_totp SET last_step = $2 WHERE user_id = $1`, userID, step); err != nil {
		return false, "", fmt.Errorf("auth: note used code: %w", err)
	}
	return true, "", nil
}

// totpContext binds a sealed TOTP secret to its account.
func totpContext(userID uuid.UUID) string { return "totp:" + userID.String() }

// recoveryEncoding writes recovery codes in lower-case base32, which has no
// 0, 1 or 8 to mistake for letters.
var recoveryEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// newRecoveryCode returns a code of 80 random bits, as four groups of four.
func newRecoveryCode() (string, error) {
	raw := make([]byte, 10)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("auth: cannot read entropy: %w", err)
	}
	s := strings.ToLower(recoveryEncoding.EncodeToString(raw))
	return s[0:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:16], nil
}

// recoveryHash is how a recovery code is stored. A code has 80 random bits,
// so a fast hash is enough; the account id keeps equal codes apart.
func recoveryHash(userID uuid.UUID, code string) []byte {
	normalized := strings.ToLower(normalizeCode(code))
	sum := sha256.Sum256(append(userID[:], normalized...))
	return sum[:]
}

// useRecoveryCode spends one of the account's recovery codes.
func useRecoveryCode(ctx context.Context, tx pgx.Tx, userID uuid.UUID, code string) (bool, string, error) {
	tag, err := tx.Exec(ctx, `
		UPDATE deskdb.user_recovery_codes SET used_at = now()
		WHERE user_id = $1 AND code_hash = $2 AND used_at IS NULL`, userID, recoveryHash(userID, code))
	if err != nil {
		return false, "", fmt.Errorf("auth: use recovery code: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return false, "invalid_recovery_code", nil
	}
	return true, "", nil
}

// replaceRecoveryCodes makes new recovery codes for the account and retires
// the old ones. The codes are returned once and only their hashes are kept.
func replaceRecoveryCodes(ctx context.Context, tx pgx.Tx, userID uuid.UUID) ([]string, error) {
	if _, err := tx.Exec(ctx, `DELETE FROM deskdb.user_recovery_codes WHERE user_id = $1`, userID); err != nil {
		return nil, fmt.Errorf("auth: retire recovery codes: %w", err)
	}
	codes := make([]string, recoveryCodeCount)
	for i := range codes {
		code, err := newRecoveryCode()
		if err != nil {
			return nil, err
		}
		codes[i] = code
		if _, err := tx.Exec(ctx, `
			INSERT INTO deskdb.user_recovery_codes (user_id, code_hash) VALUES ($1, $2)`,
			userID, recoveryHash(userID, code)); err != nil {
			return nil, fmt.Errorf("auth: store recovery code: %w", err)
		}
	}
	return codes, nil
}

// factorAdded runs in the transaction that gives the account a second factor.
// The account's first factor comes with recovery codes, and the session that
// added it now counts as signed in with two factors.
func factorAdded(ctx context.Context, tx pgx.Tx, actor Actor, kind string, details map[string]any) ([]string, error) {
	var codes []string
	var left int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM deskdb.user_recovery_codes WHERE user_id = $1 AND used_at IS NULL`,
		actor.UserID).Scan(&left); err != nil {
		return nil, fmt.Errorf("auth: count recovery codes: %w", err)
	}
	if left == 0 {
		var err error
		if codes, err = replaceRecoveryCodes(ctx, tx, actor.UserID); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE deskdb.sessions
		SET two_factor = true,
		    auth_methods = CASE WHEN $2 = ANY (auth_methods) THEN auth_methods ELSE auth_methods || $2::text END
		WHERE id = $1`, actor.SessionID, kind); err != nil {
		return nil, fmt.Errorf("auth: note second factor on the session: %w", err)
	}
	// The account's first second factor ends every other session: whoever
	// held them did so with one factor.
	factors, err := secondFactors(ctx, tx, actor.UserID)
	if err != nil {
		return nil, err
	}
	n := 0
	for _, f := range factors {
		if f == MethodTOTP || f == MethodPasskey {
			n++
		}
	}
	if n == 1 {
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.sessions SET revoked_at = now()
			WHERE user_id = $1 AND id <> $2 AND revoked_at IS NULL`,
			actor.UserID, actor.SessionID); err != nil {
			return nil, fmt.Errorf("auth: end other sessions: %w", err)
		}
	}
	if details == nil {
		details = map[string]any{}
	}
	details["kind"] = kind
	details["recoveryCodesIssued"] = len(codes) > 0
	return codes, audit.Record(ctx, tx, audit.Entry{
		ActorID: &actor.UserID, Action: audit.AuthFactorAdd, ObjectType: "user", ObjectID: actor.UserID.String(),
		IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx), Details: details,
	})
}

// lockFactors serialises changes to an account's factors.
func lockFactors(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM deskdb.users WHERE id = $1 FOR UPDATE`, userID); err != nil {
		return fmt.Errorf("auth: lock account: %w", err)
	}
	return nil
}

// factorRemoved runs in the transaction that takes a second factor away. When
// it was the last one, the recovery codes go too, and no session or token of
// the account counts as two-factor any longer. The last factor cannot be
// removed while a workspace the person belongs to requires one.
func factorRemoved(ctx context.Context, tx pgx.Tx, actor Actor, kind string, details map[string]any) error {
	factors, err := secondFactors(ctx, tx, actor.UserID)
	if err != nil {
		return err
	}
	last := !slices.Contains(factors, MethodTOTP) && !slices.Contains(factors, MethodPasskey)
	if last {
		var name string
		err := tx.QueryRow(ctx, `
			SELECT w.name FROM deskdb.workspaces w
			JOIN deskdb.memberships m ON m.workspace_id = w.id
			WHERE m.user_id = $1 AND w.require_two_factor
			ORDER BY w.name LIMIT 1`, actor.UserID).Scan(&name)
		if err == nil {
			return kernel.Conflict(fmt.Sprintf("The workspace %q requires two-factor authentication. "+
				"Add another authenticator app or passkey before you remove this one.", name))
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("auth: read workspace requirements: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM deskdb.user_recovery_codes WHERE user_id = $1`, actor.UserID); err != nil {
			return fmt.Errorf("auth: retire recovery codes: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.sessions SET two_factor = false WHERE user_id = $1`, actor.UserID); err != nil {
			return fmt.Errorf("auth: note sessions: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.api_tokens SET two_factor = false WHERE user_id = $1`, actor.UserID); err != nil {
			return fmt.Errorf("auth: note tokens: %w", err)
		}
	}
	if details == nil {
		details = map[string]any{}
	}
	details["kind"] = kind
	details["lastFactor"] = last
	return audit.Record(ctx, tx, audit.Entry{
		ActorID: &actor.UserID, Action: audit.AuthFactorRemove, ObjectType: "user", ObjectID: actor.UserID.String(),
		IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx), Details: details,
	})
}

// TwoFactorStatus describes the actor's second factors.
func (s *Service) TwoFactorStatus(ctx context.Context, actor Actor) (api.TwoFactorStatus, error) {
	out := api.TwoFactorStatus{TOTPAvailable: s.keys != nil, Passkeys: []api.Passkey{}}
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM deskdb.user_totp WHERE user_id = $1 AND confirmed_at IS NOT NULL),
		       (SELECT count(*) FROM deskdb.user_recovery_codes WHERE user_id = $1 AND used_at IS NULL)`,
		actor.UserID).Scan(&out.TOTP, &out.RecoveryCodesLeft)
	if err != nil {
		return api.TwoFactorStatus{}, fmt.Errorf("auth: read second factors: %w", err)
	}
	if out.Passkeys, err = s.listPasskeys(ctx, actor.UserID); err != nil {
		return api.TwoFactorStatus{}, err
	}
	out.Enabled = out.TOTP || len(out.Passkeys) > 0
	if out.Session, err = s.securityOf(ctx, s.pool, actor); err != nil {
		return api.TwoFactorStatus{}, err
	}
	return out, nil
}

// StartTOTP begins setting up an authenticator app. The secret is stored
// sealed and counts only once ConfirmTOTP has seen a code from it.
func (s *Service) StartTOTP(ctx context.Context, actor Actor) (api.TOTPEnrolment, error) {
	if err := requireRecent(actor); err != nil {
		return api.TOTPEnrolment{}, err
	}
	if s.keys == nil {
		return api.TOTPEnrolment{}, errNoSecretKey
	}
	secret, err := newTOTPSecret()
	if err != nil {
		return api.TOTPEnrolment{}, err
	}
	sealed, err := s.keys.Seal(secret, totpContext(actor.UserID))
	if err != nil {
		return api.TOTPEnrolment{}, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockFactors(ctx, tx, actor.UserID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			INSERT INTO deskdb.user_totp (user_id, secret) VALUES ($1, $2)
			ON CONFLICT (user_id) DO UPDATE SET secret = EXCLUDED.secret, created_at = now(), last_step = 0
			WHERE deskdb.user_totp.confirmed_at IS NULL`, actor.UserID, sealed)
		if err != nil {
			return fmt.Errorf("auth: store authenticator app: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return kernel.Conflict("An authenticator app is already set up. Remove it before you set up another.")
		}
		return nil
	})
	if err != nil {
		return api.TOTPEnrolment{}, err
	}
	uri := totpURI(s.totpIssuer(), actor.Email, secret)
	qrCode, err := qrSVG(uri)
	if err != nil {
		return api.TOTPEnrolment{}, err
	}
	return api.TOTPEnrolment{Secret: totpEncoding.EncodeToString(secret), URI: uri, QRCode: qrCode}, nil
}

// totpIssuer names this server in authenticator apps.
func (s *Service) totpIssuer() string {
	host := s.cfg.PublicOrigin
	if _, rest, ok := strings.Cut(host, "://"); ok {
		host = rest
	}
	return "DeskDB (" + host + ")"
}

// ConfirmTOTP finishes setting up an authenticator app with a code from it.
// The account's first second factor comes with recovery codes.
func (s *Service) ConfirmTOTP(ctx context.Context, actor Actor, code string) ([]string, error) {
	if err := requireRecent(actor); err != nil {
		return nil, err
	}
	if s.keys == nil {
		return nil, errNoSecretKey
	}
	if ok, wait := s.perSecondFactor.Allow(actor.UserID.String()); !ok {
		return nil, kernel.TooMany(wait)
	}
	var codes []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockFactors(ctx, tx, actor.UserID); err != nil {
			return err
		}
		var sealed []byte
		err := tx.QueryRow(ctx, `
			SELECT secret FROM deskdb.user_totp WHERE user_id = $1 AND confirmed_at IS NULL`, actor.UserID).Scan(&sealed)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.Conflict("Start setting up the authenticator app again.")
		}
		if err != nil {
			return fmt.Errorf("auth: read authenticator app: %w", err)
		}
		secret, err := s.keys.Open(sealed, totpContext(actor.UserID))
		if err != nil {
			return fmt.Errorf("auth: open authenticator app secret: %w", err)
		}
		step, ok := matchTOTP(secret, code, s.now(), 0)
		if !ok {
			return &kernel.InvalidError{Field: "body.code",
				Reason: "The code does not match. Check that the time on your device is right, and enter the newest code."}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE deskdb.user_totp SET confirmed_at = now(), last_step = $2 WHERE user_id = $1`,
			actor.UserID, step); err != nil {
			return fmt.Errorf("auth: confirm authenticator app: %w", err)
		}
		codes, err = factorAdded(ctx, tx, actor, MethodTOTP, nil)
		return err
	})
	return codes, err
}

// DisableTOTP removes the account's authenticator app.
func (s *Service) DisableTOTP(ctx context.Context, actor Actor) error {
	if err := requireRecent(actor); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockFactors(ctx, tx, actor.UserID); err != nil {
			return err
		}
		var confirmed bool
		err := tx.QueryRow(ctx, `
			DELETE FROM deskdb.user_totp WHERE user_id = $1 RETURNING confirmed_at IS NOT NULL`, actor.UserID).Scan(&confirmed)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.NotFound("authenticator app")
		}
		if err != nil {
			return fmt.Errorf("auth: remove authenticator app: %w", err)
		}
		if !confirmed {
			return nil
		}
		return factorRemoved(ctx, tx, actor, MethodTOTP, nil)
	})
}

// RegenerateRecoveryCodes replaces the account's recovery codes.
func (s *Service) RegenerateRecoveryCodes(ctx context.Context, actor Actor) ([]string, error) {
	if err := requireRecent(actor); err != nil {
		return nil, err
	}
	var codes []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockFactors(ctx, tx, actor.UserID); err != nil {
			return err
		}
		factors, err := secondFactors(ctx, tx, actor.UserID)
		if err != nil {
			return err
		}
		if !slices.Contains(factors, MethodTOTP) && !slices.Contains(factors, MethodPasskey) {
			return kernel.Conflict("Set up an authenticator app or a passkey first.")
		}
		if codes, err = replaceRecoveryCodes(ctx, tx, actor.UserID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &actor.UserID, Action: audit.AuthRecoveryCodesReplace, ObjectType: "user", ObjectID: actor.UserID.String(),
			IP: audit.IP(ctx), UserAgent: audit.UserAgent(ctx),
		})
	})
	return codes, err
}

// Reauthenticate confirms who the signed-in person is with a password, a code
// from the authenticator app or a passkey, so sensitive actions are allowed
// for recentAuthWindow.
func (s *Service) Reauthenticate(ctx context.Context, actor Actor, in api.ReauthenticateInput) (Actor, error) {
	if actor.ViaToken() {
		return Actor{}, kernel.Forbidden("API tokens cannot do this. Sign in to the web app instead.")
	}
	client := clientFrom(ctx)
	method := MethodPassword
	if in.Password == "" {
		var err error
		if method, err = chosenFactor(in.Code, in.RecoveryCode, in.Passkey); err != nil {
			return Actor{}, err
		}
		if method == MethodRecoveryCode {
			return Actor{}, kernel.Invalid("Recovery codes are for signing in when your other factors are lost. Use your password, a code or a passkey.")
		}
	} else if in.Code != "" || in.RecoveryCode != "" || len(in.Passkey) > 0 {
		return Actor{}, kernel.Invalid("Give one of a password, a code or a passkey.")
	}
	if ok, wait := s.perSecondFactor.Allow(actor.UserID.String()); !ok {
		s.auditReauth(ctx, actor, client, method, "rate_limited")
		return Actor{}, kernel.TooMany(wait)
	}

	if method == MethodPassword {
		// With a second factor on the account a password alone proves nothing:
		// a one-factor session made with a stolen password must not be able
		// to confirm itself and then change the account's factors.
		factors, err := secondFactors(ctx, s.pool, actor.UserID)
		if err != nil {
			return Actor{}, err
		}
		if len(factors) > 0 {
			s.auditReauth(ctx, actor, client, method, "second_factor_required")
			return Actor{}, kernel.Invalid("Your account has two-factor authentication. Confirm with a code from your authenticator app or a passkey.")
		}
		var hash string
		if err := s.pool.QueryRow(ctx, `SELECT password_hash FROM deskdb.users WHERE id = $1`, actor.UserID).
			Scan(&hash); err != nil {
			return Actor{}, fmt.Errorf("auth: read account: %w", err)
		}
		hasPassword := hash != ""
		if !hasPassword {
			hash = s.dummyHash
		}
		if !s.verify(hash, in.Password) || !hasPassword {
			s.auditReauth(ctx, actor, client, method, "invalid_credentials")
			return Actor{}, kernel.Rejected("The password is not right.")
		}
	}

	var refused string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		refused = ""
		if method != MethodPassword {
			var ceremony []byte
			if method == MethodPasskey {
				err := tx.QueryRow(ctx, `
					UPDATE deskdb.auth_challenges SET used_at = now()
					WHERE session_id = $1 AND purpose = $2 AND used_at IS NULL AND expires_at > now()
					RETURNING webauthn`, actor.SessionID, purposeReauthenticate).Scan(&ceremony)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return fmt.Errorf("auth: read passkey ceremony: %w", err)
				}
			}
			ok, reason, err := s.verifySecondFactor(ctx, tx, actor, method,
				api.SecondFactorInput{Code: in.Code, Passkey: in.Passkey}, ceremony)
			if err != nil {
				return err
			}
			if !ok {
				refused = reason
				return nil
			}
		}
		if err := tx.QueryRow(ctx, `
			UPDATE deskdb.sessions SET authenticated_at = now() WHERE id = $1 RETURNING authenticated_at`,
			actor.SessionID).Scan(&actor.AuthenticatedAt); err != nil {
			return fmt.Errorf("auth: note confirmation: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &actor.UserID, Action: audit.AuthReauthenticate, ObjectType: "user", ObjectID: actor.UserID.String(),
			IP: CleanIP(client.IP), UserAgent: kernel.ClipBytes(client.UserAgent, 256),
			Details: map[string]any{"method": method, "result": "success"},
		})
	})
	if err != nil {
		return Actor{}, err
	}
	if refused != "" {
		s.auditReauth(ctx, actor, client, method, refused)
		return Actor{}, errWrongSecondFactor
	}
	return actor, nil
}

// auditReauth records a refused confirmation.
// auditWrongSecondFactor records a wrong answer to a pending sign-in as a
// failed sign-in with reason "mfa_invalid", the factor tried as the method
// and the cause as the detail.
func (s *Service) auditWrongSecondFactor(ctx context.Context, r *secondFactorRefusal, client Client) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &r.userID, Action: audit.AuthSignInFailed, ObjectType: "user", ObjectID: r.userID.String(),
			IP: CleanIP(client.IP), UserAgent: kernel.ClipBytes(client.UserAgent, 256),
			Details: map[string]any{"method": r.method, "result": "refused", "reason": "mfa_invalid", "detail": r.reason},
		})
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Default().Warn("could not record a wrong second factor", "err", err)
	}
}

func (s *Service) auditReauth(ctx context.Context, actor Actor, client Client, method, reason string) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &actor.UserID, Action: audit.AuthReauthenticate, ObjectType: "user", ObjectID: actor.UserID.String(),
			IP: CleanIP(client.IP), UserAgent: kernel.ClipBytes(client.UserAgent, 256),
			Details: map[string]any{"method": method, "result": "refused", "reason": reason},
		})
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Default().Warn("could not record refused confirmation", "err", err)
	}
}

// SecurityFor describes how the actor's session was signed in.
func (s *Service) SecurityFor(ctx context.Context, actor Actor) (api.SessionSecurity, error) {
	return s.securityOf(ctx, s.pool, actor)
}
