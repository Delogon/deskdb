package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/audit"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/naming"
)

// Passkeys (WebAuthn). The relying party is the host of the public origin,
// and only the public origin may run a ceremony. Attestation is not asked
// for: DeskDB trusts the person, not a make of authenticator. A passkey that
// verified the person (a PIN or a fingerprint) signs in on its own; any
// passkey is a second factor after a password.

// newWebAuthn configures the relying party, or returns nil when the public
// origin cannot be one: browsers allow WebAuthn only on a domain name.
func newWebAuthn(cfg *kernel.Config) *webauthn.WebAuthn {
	origin, err := url.Parse(cfg.PublicOrigin)
	if err != nil || origin.Hostname() == "" {
		return nil
	}
	wa, err := webauthn.New(&webauthn.Config{
		RPID:          origin.Hostname(),
		RPDisplayName: "DeskDB",
		RPOrigins:     []string{cfg.PublicOrigin},
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:      protocol.ResidentKeyRequirementPreferred,
			UserVerification: protocol.VerificationPreferred,
		},
		AttestationPreference: protocol.PreferNoAttestation,
	})
	if err != nil {
		slog.Default().Warn("passkeys are not available: the public origin cannot be a WebAuthn relying party",
			"origin", cfg.PublicOrigin, "err", err)
		return nil
	}
	return wa
}

var errNoPasskeys = kernel.Conflict("Passkeys are not available on this server.")

// passkeyUser is an account as the WebAuthn library sees it. Its handle is
// the account id, which says nothing about the person.
type passkeyUser struct {
	id    uuid.UUID
	email string
	name  string
	creds []webauthn.Credential
	// rows maps a credential id to its row.
	rows map[string]uuid.UUID
}

func (u *passkeyUser) WebAuthnID() []byte                         { return u.id[:] }
func (u *passkeyUser) WebAuthnName() string                       { return u.email }
func (u *passkeyUser) WebAuthnDisplayName() string                { return u.name }
func (u *passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

// loadPasskeyUser reads an account and its passkeys.
func loadPasskeyUser(ctx context.Context, q pgxQuerier, userID uuid.UUID) (*passkeyUser, error) {
	u := &passkeyUser{id: userID, rows: map[string]uuid.UUID{}}
	err := q.QueryRow(ctx, `SELECT email, name FROM deskdb.users WHERE id = $1 AND disabled_at IS NULL`, userID).
		Scan(&u.email, &u.name)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, kernel.NotFound("account")
	}
	if err != nil {
		return nil, fmt.Errorf("auth: read account: %w", err)
	}
	rows, err := q.Query(ctx, `SELECT id, data FROM deskdb.user_passkeys WHERE user_id = $1 ORDER BY created_at`, userID)
	if err != nil {
		return nil, fmt.Errorf("auth: read passkeys: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id   uuid.UUID
			data []byte
			cred webauthn.Credential
		)
		if err := rows.Scan(&id, &data); err != nil {
			return nil, fmt.Errorf("auth: read passkeys: %w", err)
		}
		if err := json.Unmarshal(data, &cred); err != nil {
			return nil, fmt.Errorf("auth: read passkey %s: %w", id, err)
		}
		u.creds = append(u.creds, cred)
		u.rows[string(cred.ID)] = id
	}
	return u, rows.Err()
}

// pgxQuerier is a pool or a transaction.
type pgxQuerier interface {
	dbtx
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// optionsMap turns WebAuthn options into the JSON object the browser reads.
func optionsMap(v any) (api.PasskeyOptions, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return api.PasskeyOptions{}, fmt.Errorf("auth: encode passkey options: %w", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return api.PasskeyOptions{}, fmt.Errorf("auth: encode passkey options: %w", err)
	}
	return api.PasskeyOptions{PublicKey: out}, nil
}

// credentialJSON re-encodes a credential the browser sent, for the parser.
func credentialJSON(credential map[string]any) ([]byte, error) {
	raw, err := json.Marshal(credential)
	if err != nil || len(raw) > 64<<10 {
		return nil, kernel.Invalid("The passkey answer is not valid.")
	}
	return raw, nil
}

// storeCeremony keeps the state of a ceremony of a signed-in person, replacing
// an earlier one of the same purpose.
func storeCeremony(ctx context.Context, q dbtx, sessionID, userID uuid.UUID, purpose string, data *webauthn.SessionData) error {
	state, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("auth: encode passkey ceremony: %w", err)
	}
	if _, err := q.Exec(ctx, `
		DELETE FROM deskdb.auth_challenges WHERE session_id = $1 AND purpose = $2`, sessionID, purpose); err != nil {
		return fmt.Errorf("auth: clear passkey ceremony: %w", err)
	}
	if _, err := q.Exec(ctx, `
		INSERT INTO deskdb.auth_challenges (purpose, session_id, user_id, webauthn, expires_at)
		VALUES ($1, $2, $3, $4, now() + make_interval(secs => $5))`,
		purpose, sessionID, userID, state, ceremonyTTL.Seconds()); err != nil {
		return fmt.Errorf("auth: store passkey ceremony: %w", err)
	}
	return nil
}

func (s *Service) listPasskeys(ctx context.Context, userID uuid.UUID) ([]api.Passkey, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, created_at, last_used_at FROM deskdb.user_passkeys
		WHERE user_id = $1 ORDER BY created_at`, userID)
	if err != nil {
		return nil, fmt.Errorf("auth: list passkeys: %w", err)
	}
	defer rows.Close()
	out := []api.Passkey{}
	for rows.Next() {
		var p api.Passkey
		if err := rows.Scan(&p.ID, &p.Name, &p.CreatedAt, &p.LastUsedAt); err != nil {
			return nil, fmt.Errorf("auth: list passkeys: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// BeginPasskeyRegistration starts adding a passkey to the actor's account.
func (s *Service) BeginPasskeyRegistration(ctx context.Context, actor Actor) (api.PasskeyOptions, error) {
	if err := requireRecent(actor); err != nil {
		return api.PasskeyOptions{}, err
	}
	if s.passkeys == nil {
		return api.PasskeyOptions{}, errNoPasskeys
	}
	user, err := loadPasskeyUser(ctx, s.pool, actor.UserID)
	if err != nil {
		return api.PasskeyOptions{}, err
	}
	if len(user.creds) >= maxPasskeys {
		return api.PasskeyOptions{}, kernel.Conflict(fmt.Sprintf("You have %d passkeys, the most allowed. Remove one first.", maxPasskeys))
	}
	creation, state, err := s.passkeys.BeginRegistration(user,
		webauthn.WithExclusions(webauthn.Credentials(user.creds).CredentialDescriptors()))
	if err != nil {
		return api.PasskeyOptions{}, fmt.Errorf("auth: begin passkey registration: %w", err)
	}
	if err := storeCeremony(ctx, s.pool, actor.SessionID, actor.UserID, purposePasskeyRegister, state); err != nil {
		return api.PasskeyOptions{}, err
	}
	return optionsMap(creation.Response)
}

// FinishPasskeyRegistration checks the browser's answer and stores the
// passkey. The account's first second factor comes with recovery codes.
func (s *Service) FinishPasskeyRegistration(ctx context.Context, actor Actor, in api.PasskeyCreate) (api.PasskeyCreated, error) {
	if err := requireRecent(actor); err != nil {
		return api.PasskeyCreated{}, err
	}
	if s.passkeys == nil {
		return api.PasskeyCreated{}, errNoPasskeys
	}
	name, err := naming.Clean(in.Name)
	if err != nil {
		return api.PasskeyCreated{}, err
	}
	raw, err := credentialJSON(in.Credential)
	if err != nil {
		return api.PasskeyCreated{}, err
	}
	var out api.PasskeyCreated
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockFactors(ctx, tx, actor.UserID); err != nil {
			return err
		}
		var state []byte
		err := tx.QueryRow(ctx, `
			UPDATE deskdb.auth_challenges SET used_at = now()
			WHERE session_id = $1 AND purpose = $2 AND used_at IS NULL AND expires_at > now()
			RETURNING webauthn`, actor.SessionID, purposePasskeyRegister).Scan(&state)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.Conflict("Adding the passkey took too long. Start again.")
		}
		if err != nil {
			return fmt.Errorf("auth: read passkey ceremony: %w", err)
		}
		var session webauthn.SessionData
		if err := json.Unmarshal(state, &session); err != nil {
			return fmt.Errorf("auth: read passkey ceremony: %w", err)
		}
		user, err := loadPasskeyUser(ctx, tx, actor.UserID)
		if err != nil {
			return err
		}
		if len(user.creds) >= maxPasskeys {
			return kernel.Conflict(fmt.Sprintf("You have %d passkeys, the most allowed. Remove one first.", maxPasskeys))
		}
		parsed, err := protocol.ParseCredentialCreationResponseBytes(raw)
		if err != nil {
			return kernel.Invalid("The passkey answer is not valid.")
		}
		cred, err := s.passkeys.CreateCredential(user, session, parsed)
		if err != nil {
			slog.Default().Info("passkey registration refused", "user_id", actor.UserID, "err", err)
			return kernel.Invalid("The passkey could not be verified. Try again.")
		}
		data, err := json.Marshal(cred)
		if err != nil {
			return fmt.Errorf("auth: encode passkey: %w", err)
		}
		out.Passkey = api.Passkey{ID: kernel.NewID(), Name: name}
		err = tx.QueryRow(ctx, `
			INSERT INTO deskdb.user_passkeys (id, user_id, credential_id, name, data)
			VALUES ($1, $2, $3, $4, $5) RETURNING created_at`,
			out.Passkey.ID, actor.UserID, cred.ID, name, data).Scan(&out.Passkey.CreatedAt)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return kernel.Conflict("This passkey is already registered.")
		}
		if err != nil {
			return fmt.Errorf("auth: store passkey: %w", err)
		}
		out.RecoveryCodes, err = factorAdded(ctx, tx, actor, MethodPasskey,
			map[string]any{"passkeyId": out.Passkey.ID.String(), "name": name})
		return err
	})
	if err != nil {
		return api.PasskeyCreated{}, err
	}
	return out, nil
}

// RenamePasskey gives one of the actor's passkeys a new name.
func (s *Service) RenamePasskey(ctx context.Context, actor Actor, id uuid.UUID, rawName string) (api.Passkey, error) {
	name, err := naming.Clean(rawName)
	if err != nil {
		return api.Passkey{}, err
	}
	p := api.Passkey{ID: id, Name: name}
	err = s.pool.QueryRow(ctx, `
		UPDATE deskdb.user_passkeys SET name = $3 WHERE id = $1 AND user_id = $2
		RETURNING created_at, last_used_at`, id, actor.UserID, name).Scan(&p.CreatedAt, &p.LastUsedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.Passkey{}, kernel.NotFound("passkey")
	}
	if err != nil {
		return api.Passkey{}, fmt.Errorf("auth: rename passkey: %w", err)
	}
	return p, nil
}

// DeletePasskey removes one of the actor's passkeys.
func (s *Service) DeletePasskey(ctx context.Context, actor Actor, id uuid.UUID) error {
	if err := requireRecent(actor); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockFactors(ctx, tx, actor.UserID); err != nil {
			return err
		}
		var name string
		err := tx.QueryRow(ctx, `
			DELETE FROM deskdb.user_passkeys WHERE id = $1 AND user_id = $2 RETURNING name`, id, actor.UserID).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return kernel.NotFound("passkey")
		}
		if err != nil {
			return fmt.Errorf("auth: remove passkey: %w", err)
		}
		return factorRemoved(ctx, tx, actor, MethodPasskey, map[string]any{"passkeyId": id.String(), "name": name})
	})
}

// checkPasskey verifies a passkey assertion of the actor against a ceremony
// begun for them, and records the passkey's use.
func (s *Service) checkPasskey(ctx context.Context, tx pgx.Tx, actor Actor, state []byte, credential map[string]any) (bool, string, error) {
	if s.passkeys == nil {
		return false, "passkeys_unavailable", nil
	}
	var session webauthn.SessionData
	if err := json.Unmarshal(state, &session); err != nil {
		return false, "", fmt.Errorf("auth: read passkey ceremony: %w", err)
	}
	raw, err := credentialJSON(credential)
	if err != nil {
		return false, "invalid_passkey", nil
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(raw)
	if err != nil {
		return false, "invalid_passkey", nil
	}
	user, err := loadPasskeyUser(ctx, tx, actor.UserID)
	if err != nil {
		return false, "", err
	}
	cred, err := s.passkeys.ValidateLogin(user, session, parsed)
	if err != nil {
		slog.Default().Info("passkey refused", "user_id", actor.UserID, "err", err)
		return false, "invalid_passkey", nil
	}
	return s.notePasskeyUse(ctx, tx, user, cred)
}

// notePasskeyUse stores the credential's new state after a sign-in. A passkey
// whose signature counter went backwards may have been cloned, and is refused.
func (s *Service) notePasskeyUse(ctx context.Context, tx pgx.Tx, user *passkeyUser, cred *webauthn.Credential) (bool, string, error) {
	if cred.Authenticator.CloneWarning {
		slog.Default().Warn("passkey refused: its signature counter went backwards", "user_id", user.id)
		return false, "passkey_clone_warning", nil
	}
	rowID, ok := user.rows[string(cred.ID)]
	if !ok {
		return false, "unknown_passkey", nil
	}
	data, err := json.Marshal(cred)
	if err != nil {
		return false, "", fmt.Errorf("auth: encode passkey: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE deskdb.user_passkeys SET data = $2, last_used_at = now() WHERE id = $1`, rowID, data); err != nil {
		return false, "", fmt.Errorf("auth: note passkey use: %w", err)
	}
	return true, "", nil
}

// BeginSecondFactorPasskey starts a passkey ceremony for a pending sign-in.
func (s *Service) BeginSecondFactorPasskey(ctx context.Context, token string) (api.PasskeyOptions, error) {
	if s.passkeys == nil {
		return api.PasskeyOptions{}, errNoPasskeys
	}
	var out api.PasskeyOptions
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		c, err := lockPending(ctx, tx, token, purposeSecondFactor)
		if err != nil {
			return err
		}
		user, err := loadPasskeyUser(ctx, tx, c.userID)
		if err != nil {
			return err
		}
		if len(user.creds) == 0 {
			return kernel.Conflict("This account has no passkey.")
		}
		assertion, state, err := s.passkeys.BeginLogin(user)
		if err != nil {
			return fmt.Errorf("auth: begin passkey sign-in: %w", err)
		}
		data, err := json.Marshal(state)
		if err != nil {
			return fmt.Errorf("auth: encode passkey ceremony: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE deskdb.auth_challenges SET webauthn = $2 WHERE id = $1`, c.id, data); err != nil {
			return fmt.Errorf("auth: store passkey ceremony: %w", err)
		}
		out, err = optionsMap(assertion.Response)
		return err
	})
	return out, err
}

// BeginReauthPasskey starts a passkey ceremony that confirms who the
// signed-in person is.
func (s *Service) BeginReauthPasskey(ctx context.Context, actor Actor) (api.PasskeyOptions, error) {
	if actor.ViaToken() {
		return api.PasskeyOptions{}, kernel.Forbidden("API tokens cannot do this. Sign in to the web app instead.")
	}
	if s.passkeys == nil {
		return api.PasskeyOptions{}, errNoPasskeys
	}
	user, err := loadPasskeyUser(ctx, s.pool, actor.UserID)
	if err != nil {
		return api.PasskeyOptions{}, err
	}
	if len(user.creds) == 0 {
		return api.PasskeyOptions{}, kernel.Conflict("Your account has no passkey.")
	}
	assertion, state, err := s.passkeys.BeginLogin(user)
	if err != nil {
		return api.PasskeyOptions{}, fmt.Errorf("auth: begin passkey confirmation: %w", err)
	}
	if err := storeCeremony(ctx, s.pool, actor.SessionID, actor.UserID, purposeReauthenticate, state); err != nil {
		return api.PasskeyOptions{}, err
	}
	return optionsMap(assertion.Response)
}

// BeginPasskeySignIn starts a sign-in with a passkey alone. The browser
// offers the passkeys it has for this site; the person must be verified by
// the authenticator, so the passkey counts as two factors. The returned token
// goes into the browser's cookie.
func (s *Service) BeginPasskeySignIn(ctx context.Context, client Client) (api.PasskeyOptions, string, error) {
	if s.passkeys == nil {
		return api.PasskeyOptions{}, "", errNoPasskeys
	}
	if ok, wait := s.perAddress.Allow("ip:" + client.IP); !ok {
		return api.PasskeyOptions{}, "", kernel.TooMany(wait)
	}
	assertion, state, err := s.passkeys.BeginDiscoverableLogin(
		webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return api.PasskeyOptions{}, "", fmt.Errorf("auth: begin passkey sign-in: %w", err)
	}
	data, err := json.Marshal(state)
	if err != nil {
		return api.PasskeyOptions{}, "", fmt.Errorf("auth: encode passkey ceremony: %w", err)
	}
	token, _, err := kernel.NewToken("")
	if err != nil {
		return api.PasskeyOptions{}, "", err
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM deskdb.auth_challenges WHERE expires_at < now() - interval '1 hour'`); err != nil {
		return api.PasskeyOptions{}, "", fmt.Errorf("auth: clear old challenges: %w", err)
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO deskdb.auth_challenges (purpose, token_hash, webauthn, expires_at)
		VALUES ($1, $2, $3, now() + make_interval(secs => $4))`,
		purposePasskeySignIn, kernel.TokenDigest(token), data, ceremonyTTL.Seconds()); err != nil {
		return api.PasskeyOptions{}, "", fmt.Errorf("auth: store passkey ceremony: %w", err)
	}
	out, err := optionsMap(assertion.Response)
	return out, token, err
}

// FinishPasskeySignIn checks the browser's answer to BeginPasskeySignIn and
// opens a session.
func (s *Service) FinishPasskeySignIn(ctx context.Context, token string, credential map[string]any, client Client) (Session, error) {
	if s.passkeys == nil {
		return Session{}, errNoPasskeys
	}
	if ok, wait := s.perAddress.Allow("ip:" + client.IP); !ok {
		s.auditRefusal(ctx, nil, "", client, MethodPasskey, "rate_limited")
		return Session{}, kernel.TooMany(wait)
	}
	raw, err := credentialJSON(credential)
	if err != nil {
		return Session{}, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(raw)
	if err != nil {
		return Session{}, kernel.Invalid("The passkey answer is not valid.")
	}

	var (
		session Session
		refusal string
		refused *uuid.UUID
	)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		refusal, refused = "", nil
		c, err := lockPending(ctx, tx, token, purposePasskeySignIn)
		if err != nil {
			return err
		}
		// The ceremony is used up whatever follows.
		if _, err := tx.Exec(ctx, `UPDATE deskdb.auth_challenges SET used_at = now() WHERE id = $1`, c.id); err != nil {
			return fmt.Errorf("auth: use passkey ceremony: %w", err)
		}
		var state webauthn.SessionData
		if err := json.Unmarshal(c.webauthn, &state); err != nil {
			return fmt.Errorf("auth: read passkey ceremony: %w", err)
		}
		var user *passkeyUser
		handler := func(rawID, userHandle []byte) (webauthn.User, error) {
			id, err := uuid.FromBytes(userHandle)
			if err != nil {
				return nil, errors.New("unknown user handle")
			}
			if user, err = loadPasskeyUser(ctx, tx, id); err != nil {
				return nil, err
			}
			if _, ok := user.rows[string(rawID)]; !ok {
				return nil, errors.New("unknown passkey")
			}
			return user, nil
		}
		_, cred, err := s.passkeys.ValidatePasskeyLogin(handler, state, parsed)
		if err != nil {
			slog.Default().Info("passkey sign-in refused", "err", err)
			refusal = "invalid_passkey"
			if user != nil {
				refused = &user.id
			}
			return nil
		}
		ok, reason, err := s.notePasskeyUse(ctx, tx, user, cred)
		if err != nil {
			return err
		}
		if !ok {
			refusal, refused = reason, &user.id
			return nil
		}
		actor, err := userActor(ctx, tx, user.id)
		if err != nil {
			return err
		}
		if session, err = createSession(ctx, tx, actor, s.cfg, client,
			proof{methods: []string{MethodPasskey}, twoFactor: true}); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			ActorID: &actor.UserID, Action: audit.AuthSignIn, ObjectType: "user", ObjectID: actor.UserID.String(),
			IP: CleanIP(client.IP), UserAgent: kernel.ClipBytes(client.UserAgent, 256),
			Details: map[string]any{"method": MethodPasskey, "result": "success"},
		})
	})
	if err != nil {
		return Session{}, err
	}
	if refusal != "" {
		s.auditRefusal(ctx, refused, "", client, MethodPasskey, refusal)
		return Session{}, kernel.Rejected("This passkey did not sign you in. Try another way.")
	}
	return session, nil
}
