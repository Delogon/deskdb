-- PC01: PostgreSQL logins that DeskDB makes for people and other apps
-- (package internal/pgconn, docs/INSTALL.md "Roles for Postgres connections").
--
-- A row is what a login should be; `deskdb maintain`, the only process that
-- may create roles, makes the PostgreSQL role match it (job pgconn.apply) and
-- compares the two every five minutes (job pgconn.check). The server writes
-- rows as deskdb_app, so the constraints below are part of the defence: a row
-- can only ever name a role with one of the two prefixes, never one of
-- DeskDB's own roles.
--
-- No password is stored. pending_verifier is PostgreSQL's SCRAM verifier of a
-- password that is not set yet; it goes as soon as the role has it.
CREATE TABLE deskdb.pg_logins (
    id               uuid PRIMARY KEY,
    kind             text NOT NULL CHECK (kind IN ('read', 'app')),
    role_name        text NOT NULL UNIQUE,
    owner_user_id    uuid REFERENCES deskdb.users (id) ON DELETE SET NULL,
    -- The database of an app login; a read login reads this one.
    database_name    text UNIQUE,
    state            text NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending', 'active', 'disabled', 'dropping', 'failed')),
    conn_limit       integer NOT NULL CHECK (conn_limit BETWEEN 1 AND 100),
    -- Counts the wishes: a job that finishes work for an older version of the
    -- row must not switch the login on.
    version          bigint NOT NULL DEFAULT 1,
    pending_verifier text CHECK (pending_verifier ~ '^SCRAM-SHA-256\$[0-9]{4,6}:[A-Za-z0-9+/=]{24}\$[A-Za-z0-9+/=]{44}:[A-Za-z0-9+/=]{44}$'),
    password_set     boolean NOT NULL DEFAULT false,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    rotated_at       timestamptz,
    disabled_at      timestamptz,
    disabled_reason  text NOT NULL DEFAULT '',
    last_seen_at     timestamptz,
    last_error       text NOT NULL DEFAULT '',
    CONSTRAINT pg_logins_role_name CHECK (
        role_name ~ CASE kind WHEN 'read' THEN '^deskdb_c_[a-z2-7]{12}$' ELSE '^deskdb_a_[a-z2-7]{12}$' END),
    CONSTRAINT pg_logins_database_name CHECK (
        CASE kind WHEN 'read' THEN database_name IS NULL
                  ELSE database_name IS NOT NULL AND database_name ~ '^app_[a-z][a-z0-9_]{0,40}$' END)
);
CREATE INDEX pg_logins_owner ON deskdb.pg_logins (owner_user_id);

-- Which role the maintenance process runs as, and when it last checked: the
-- server reads it to say whether logins can be made at all. One row.
CREATE TABLE deskdb.pgconn_state (
    id           boolean PRIMARY KEY DEFAULT true CHECK (id),
    manager_role text NOT NULL,
    checked_at   timestamptz NOT NULL
);
