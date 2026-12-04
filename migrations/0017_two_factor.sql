-- Two-factor authentication (M3, issue #48): one-time codes from an
-- authenticator app (TOTP), single-use recovery codes and passkeys. A passkey
-- is a second factor after a password and a way to sign in on its own.

-- A TOTP secret, sealed with the secrets package under the context
-- "totp:<user id>". A row without confirmed_at is an enrolment in progress:
-- it only counts once the person has typed a code from it. last_step is the
-- 30-second time step of the last code accepted, so a code works only once.
CREATE TABLE deskdb.user_totp (
    user_id      uuid PRIMARY KEY REFERENCES deskdb.users (id) ON DELETE CASCADE,
    secret       bytea NOT NULL,
    confirmed_at timestamptz,
    last_step    bigint NOT NULL DEFAULT 0,
    created_at   timestamptz NOT NULL DEFAULT now()
);

-- Recovery codes. Only a hash of each code is stored; a code is used up when
-- it signs someone in.
CREATE TABLE deskdb.user_recovery_codes (
    id         uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id    uuid NOT NULL REFERENCES deskdb.users (id) ON DELETE CASCADE,
    code_hash  bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    used_at    timestamptz
);

CREATE UNIQUE INDEX user_recovery_codes_hash_key ON deskdb.user_recovery_codes (user_id, code_hash);

-- Passkeys (WebAuthn credentials). credential_id is what the authenticator
-- names the credential by; data is the credential record the WebAuthn library
-- keeps (public key, signature counter, flags), which holds no secret.
CREATE TABLE deskdb.user_passkeys (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id       uuid NOT NULL REFERENCES deskdb.users (id) ON DELETE CASCADE,
    credential_id bytea NOT NULL UNIQUE,
    name          text NOT NULL,
    data          jsonb NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_used_at  timestamptz
);

CREATE INDEX user_passkeys_user_idx ON deskdb.user_passkeys (user_id);

-- A sign-in waiting for its second factor, a passkey sign-in in progress, or
-- a WebAuthn ceremony of a signed-in person. A pending sign-in is bound to
-- the browser by a cookie whose hash is token_hash; a ceremony of a signed-in
-- person is bound to the session. A row is used once.
CREATE TABLE deskdb.auth_challenges (
    id         uuid PRIMARY KEY DEFAULT uuidv7(),
    purpose    text NOT NULL,
    token_hash bytea UNIQUE,
    session_id uuid REFERENCES deskdb.sessions (id) ON DELETE CASCADE,
    user_id    uuid REFERENCES deskdb.users (id) ON DELETE CASCADE,
    -- How the person proved the first factor, such as {password}.
    methods    text[] NOT NULL DEFAULT '{}',
    -- The WebAuthn library's state for a ceremony in progress.
    webauthn   jsonb,
    attempts   integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    used_at    timestamptz,
    CONSTRAINT auth_challenges_purpose_check
        CHECK (purpose IN ('second_factor', 'passkey_sign_in', 'passkey_register', 'reauthenticate')),
    CONSTRAINT auth_challenges_binding_check
        CHECK ((token_hash IS NULL) <> (session_id IS NULL))
);

CREATE INDEX auth_challenges_expiry_idx ON deskdb.auth_challenges (expires_at);
CREATE INDEX auth_challenges_session_idx ON deskdb.auth_challenges (session_id, purpose) WHERE session_id IS NOT NULL;

-- How a session was authenticated. auth_methods lists the factors, such as
-- {password,totp}; two_factor is true when they were two (a passkey that
-- verified the person counts as two); authenticated_at is when the person last
-- proved who they are, which sensitive actions require to be recent. An API
-- token takes two_factor from the session that created it. Existing sessions
-- were signed in with one factor when they were created.
ALTER TABLE deskdb.sessions
    ADD COLUMN auth_methods text[] NOT NULL DEFAULT '{}',
    ADD COLUMN two_factor boolean NOT NULL DEFAULT false,
    ADD COLUMN authenticated_at timestamptz NOT NULL DEFAULT now();

UPDATE deskdb.sessions SET authenticated_at = created_at;

-- An owner may require two-factor authentication of everyone who acts in a
-- workspace.
ALTER TABLE deskdb.workspaces
    ADD COLUMN require_two_factor boolean NOT NULL DEFAULT false;
