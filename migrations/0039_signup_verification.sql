-- Security (M4 review S1): a password sign-up must prove its e-mail address
-- before the account exists. A sign-up is kept here until the person uses the
-- link mailed to the address; only a hash of the link's token is stored, and
-- the password only as the same argon2id hash an account would hold.
CREATE TABLE deskdb.pending_signups (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    email         text NOT NULL,
    name          text NOT NULL,
    password_hash text NOT NULL,
    token_hash    bytea NOT NULL UNIQUE,
    created_at    timestamptz NOT NULL DEFAULT now(),
    expires_at    timestamptz NOT NULL
);

-- One pending sign-up per address: a new request replaces the earlier one.
CREATE UNIQUE INDEX pending_signups_email_idx ON deskdb.pending_signups (lower(email));

-- Whether the account's address was proved: by the person who set the
-- instance up, an invitation sent to it, a single-sign-on provider or a
-- verified sign-up. Accounts that exist already are trusted as they are.
-- Single sign-on and the proxy link to an account by e-mail only when it is
-- verified.
ALTER TABLE deskdb.users ADD COLUMN email_verified boolean NOT NULL DEFAULT true;
