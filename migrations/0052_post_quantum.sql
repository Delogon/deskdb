-- M5-S15: post-quantum status and policy (docs/SECURITY.md, "Post-quantum").
--
-- signing_keys holds the instance's signing keys: an Ed25519 key and an
-- ML-DSA-65 key that always sign together (a signature is valid only when both
-- verify). The private halves are sealed with the instance secret key
-- (internal/secrets, context "deskdb.signing_key"); the public halves are in
-- the recovery kit, so that a restore can check where a backup came from. One
-- key is current; a retired key stays, so that older signatures still verify.
CREATE TABLE deskdb.signing_keys (
    id             text        PRIMARY KEY CHECK (id ~ '^[0-9a-f]{32}$'),
    ed25519_public bytea       NOT NULL,
    ed25519_sealed bytea       NOT NULL,
    mldsa65_public bytea       NOT NULL,
    mldsa65_sealed bytea       NOT NULL,
    state          text        NOT NULL DEFAULT 'current' CHECK (state IN ('current', 'retired')),
    created_at     timestamptz NOT NULL DEFAULT now(),
    retired_at     timestamptz,
    CHECK ((state = 'retired') = (retired_at IS NOT NULL))
);
CREATE UNIQUE INDEX signing_keys_one_current ON deskdb.signing_keys ((true)) WHERE state = 'current';

-- tls_seen is the key exchange last negotiated with each destination: one row
-- per class (database, backup_s3, smtp, ...) and destination name. The server
-- writes a row when something changes and at most about once an hour
-- otherwise (internal/tlsseen).
CREATE TABLE deskdb.tls_seen (
    class       text        NOT NULL,
    destination text        NOT NULL,
    -- tls, ssh, unix (a local socket) or plaintext.
    transport   text        NOT NULL CHECK (transport IN ('tls', 'ssh', 'unix', 'plaintext')),
    -- The key exchange group or algorithm, as named by the protocol; null for
    -- a connection that has none.
    group_name  text,
    hybrid      boolean     NOT NULL DEFAULT false,
    tls_version text,
    first_seen  timestamptz NOT NULL DEFAULT now(),
    last_seen   timestamptz NOT NULL DEFAULT now(),
    -- The last time a connection was refused because the class requires a
    -- hybrid group, and the group it offered.
    refused_at  timestamptz,
    refused_group text,
    PRIMARY KEY (class, destination)
);

-- The key exchange group of the connection a webhook delivery went over,
-- shown in the delivery log (null for http, or when the attempt never got as
-- far as a handshake). Automation steps carry the same in their output.
ALTER TABLE deskdb.webhook_delivery_attempts ADD COLUMN tls_group text;
