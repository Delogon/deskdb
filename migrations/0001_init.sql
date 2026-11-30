-- Internal metadata for Datenbank.
--
-- Everything the application itself owns lives in the schema "datenbank".
-- User data lives elsewhere: one schema per base, with real tables.

CREATE TABLE users (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    email         text NOT NULL,
    name          text NOT NULL,
    password_hash text NOT NULL,
    is_admin      boolean NOT NULL DEFAULT false,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    disabled_at   timestamptz
);

CREATE UNIQUE INDEX users_email_key ON users (lower(email));

CREATE TABLE sessions (
    id                  uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id             uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash          bytea NOT NULL UNIQUE,
    created_at          timestamptz NOT NULL DEFAULT now(),
    last_seen_at        timestamptz NOT NULL DEFAULT now(),
    idle_expires_at     timestamptz NOT NULL,
    absolute_expires_at timestamptz NOT NULL,
    user_agent          text NOT NULL DEFAULT '',
    ip                  text NOT NULL DEFAULT '',
    revoked_at          timestamptz
);

CREATE INDEX sessions_user_idx ON sessions (user_id) WHERE revoked_at IS NULL;

-- A setup token lets the very first person create the admin account. Only a
-- hash is stored, and setup closes as soon as one user exists.
CREATE TABLE setup_tokens (
    id         uuid PRIMARY KEY DEFAULT uuidv7(),
    token_hash bytea NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    used_at    timestamptz
);

CREATE TABLE workspaces (
    id         uuid PRIMARY KEY DEFAULT uuidv7(),
    name       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE memberships (
    workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role         text NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, user_id)
);

-- Each base owns a PostgreSQL schema named "b_<short id>".
CREATE TABLE bases (
    id           uuid PRIMARY KEY DEFAULT uuidv7(),
    workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    schema_name  text NOT NULL UNIQUE,
    name         text NOT NULL,
    icon         text NOT NULL DEFAULT '',
    color        text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    deleted_at   timestamptz,
    deleted_by   uuid
);

CREATE INDEX bases_workspace_idx ON bases (workspace_id);

-- Each table is a real table in its base's schema. physical_name is the name
-- in SQL; the API refers to fields and tables by their stable ids.
CREATE TABLE tables (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    base_id       uuid NOT NULL REFERENCES bases (id) ON DELETE CASCADE,
    physical_name text NOT NULL,
    name          text NOT NULL,
    ordinal       integer NOT NULL DEFAULT 0,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    deleted_at    timestamptz,
    deleted_by    uuid
);

CREATE UNIQUE INDEX tables_physical_key ON tables (base_id, physical_name);

-- A deleted field keeps its column until the trash is purged, so a restore is
-- a metadata change only.
CREATE TABLE fields (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    table_id      uuid NOT NULL REFERENCES tables (id) ON DELETE CASCADE,
    physical_name text NOT NULL,
    name          text NOT NULL,
    type          text NOT NULL,
    options       jsonb NOT NULL DEFAULT '{}'::jsonb,
    ordinal       integer NOT NULL DEFAULT 0,
    is_primary    boolean NOT NULL DEFAULT false,
    created_at    timestamptz NOT NULL DEFAULT now(),
    deleted_at    timestamptz,
    deleted_by    uuid
);

CREATE UNIQUE INDEX fields_physical_key ON fields (table_id, physical_name);

-- owner_user_id is NULL for a view shared with everyone in the workspace.
CREATE TABLE views (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    table_id      uuid NOT NULL REFERENCES tables (id) ON DELETE CASCADE,
    name          text NOT NULL,
    kind          text NOT NULL DEFAULT 'grid',
    owner_user_id uuid REFERENCES users (id) ON DELETE CASCADE,
    config        jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    deleted_at    timestamptz
);

CREATE INDEX views_table_idx ON views (table_id);

CREATE TABLE trash (
    id           uuid PRIMARY KEY DEFAULT uuidv7(),
    workspace_id uuid NOT NULL,
    base_id      uuid,
    kind         text NOT NULL,
    object_id    uuid NOT NULL,
    parent_id    uuid,
    label        text NOT NULL,
    snapshot     jsonb NOT NULL,
    deleted_by   uuid NOT NULL REFERENCES users (id),
    deleted_at   timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX trash_workspace_idx ON trash (workspace_id, deleted_at DESC);
CREATE UNIQUE INDEX trash_object_key ON trash (kind, object_id);

-- Every write adds an event here in the same transaction. A relay forwards
-- published events to live clients, and later to automations and webhooks.
CREATE TABLE outbox (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    workspace_id uuid NOT NULL,
    topic        text NOT NULL,
    key          uuid NOT NULL,
    event        text NOT NULL,
    payload      jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at   timestamptz NOT NULL DEFAULT now()
);

-- Rows are removed once published, so the default index on id serves the relay.

CREATE TABLE audit_events (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    workspace_id uuid,
    actor_id     uuid,
    action       text NOT NULL,
    object_type  text NOT NULL DEFAULT '',
    object_id    text NOT NULL DEFAULT '',
    ip           text NOT NULL DEFAULT '',
    user_agent   text NOT NULL DEFAULT '',
    details      jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX audit_events_time_idx ON audit_events (created_at DESC);
CREATE INDEX audit_events_workspace_idx ON audit_events (workspace_id, created_at DESC);

-- Base tables keep updated_at correct no matter which write path changes a row.
CREATE FUNCTION datenbank.touch_updated() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    NEW.updated_at := now();
    RETURN NEW;
END;
$$;
