-- PC04: app databases (internal/pgconn, docs/POSTGRES.md "App databases"):
-- a database of its own for another program on DeskDB's PostgreSQL server.
--
-- The login of the database is a row of deskdb.pg_logins, which also holds
-- the database's name. This table holds what the admin said about it and what
-- the health job found. The row goes with the login, once maintain has
-- dropped the database and the role.
CREATE TABLE deskdb.app_databases (
    id               uuid PRIMARY KEY,
    slug             text NOT NULL UNIQUE CHECK (slug ~ '^[a-z][a-z0-9_]{0,40}$'),
    login_id         uuid NOT NULL UNIQUE REFERENCES deskdb.pg_logins (id) ON DELETE CASCADE,
    note             text NOT NULL DEFAULT '',
    size_limit_bytes bigint CHECK (size_limit_bytes >= 1048576),
    -- disabled: to be deleted, seven days after disabled_at.
    state            text NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'disabled', 'dropping')),
    created_by       uuid REFERENCES deskdb.users (id) ON DELETE SET NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    disabled_at      timestamptz,
    -- What the health job measured, and why it made the database read-only.
    size_bytes       bigint,
    measured_at      timestamptz,
    read_only_reason text NOT NULL DEFAULT '' CHECK (read_only_reason IN ('', 'size', 'disk')),
    CONSTRAINT app_databases_disabled CHECK (state <> 'disabled' OR disabled_at IS NOT NULL)
);
