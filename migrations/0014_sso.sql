-- Single sign-on (M3). A person may sign in through identity providers as
-- well as, or instead of, a password.

-- An account created through a provider has no password. An empty hash never
-- verifies, so password sign-in stays closed for it until one is set.
ALTER TABLE deskdb.users ALTER COLUMN password_hash SET DEFAULT '';

-- One identity at a provider, linked to one account. The issuer and subject
-- name the identity the way the provider does: an OpenID Connect issuer and
-- "sub", GitHub's address and user id, or "proxy" and the proxy's user name.
-- provider is which configured provider it came through.
CREATE TABLE deskdb.user_identities (
    id           uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id      uuid NOT NULL REFERENCES deskdb.users (id) ON DELETE CASCADE,
    provider     text NOT NULL,
    issuer       text NOT NULL,
    subject      text NOT NULL,
    email        text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz
);

CREATE UNIQUE INDEX user_identities_subject_key ON deskdb.user_identities (issuer, subject);
CREATE INDEX user_identities_user_idx ON deskdb.user_identities (user_id);

-- A sign-in that went to a provider and has not come back yet. Only a hash of
-- the state is stored; the browser holds the state itself in a cookie. A row
-- is used once, so a callback cannot be replayed.
CREATE TABLE deskdb.sso_states (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    state_hash    bytea NOT NULL UNIQUE,
    provider      text NOT NULL,
    nonce         text NOT NULL,
    code_verifier text NOT NULL,
    -- Set when a signed-in person links a provider to their account.
    link_user_id  uuid REFERENCES deskdb.users (id) ON DELETE CASCADE,
    created_at    timestamptz NOT NULL DEFAULT now(),
    expires_at    timestamptz NOT NULL,
    used_at       timestamptz
);

CREATE INDEX sso_states_expiry_idx ON deskdb.sso_states (expires_at);
