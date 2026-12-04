-- Instance administration (M4, #77): instance settings, per-workspace
-- quotas and password-reset links that an admin sends.

-- Instance-wide settings as key/value pairs. The value is JSON; internal/settings
-- validates it against the setting's definition before it is stored. A
-- setting without a row has its default, and an environment variable that
-- names the setting takes precedence over the row.
CREATE TABLE deskdb.instance_settings (
    key        text PRIMARY KEY,
    value      jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    updated_by uuid REFERENCES deskdb.users (id) ON DELETE SET NULL
);

-- A workspace's own limits. A NULL column inherits the instance default
-- (instance_settings quota.default_*); -1 means unlimited. Rows are written
-- by admins only.
CREATE TABLE deskdb.workspace_quotas (
    workspace_id         uuid PRIMARY KEY REFERENCES deskdb.workspaces (id) ON DELETE CASCADE,
    max_bases            integer CHECK (max_bases IS NULL OR max_bases >= -1),
    max_attachment_bytes bigint CHECK (max_attachment_bytes IS NULL OR max_attachment_bytes >= -1),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    updated_by           uuid REFERENCES deskdb.users (id) ON DELETE SET NULL
);

-- One-time links to choose a new password. Only a hash of the token is kept.
CREATE TABLE deskdb.password_resets (
    id         uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id    uuid NOT NULL REFERENCES deskdb.users (id) ON DELETE CASCADE,
    token_hash bytea NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now(),
    created_by uuid REFERENCES deskdb.users (id) ON DELETE SET NULL,
    expires_at timestamptz NOT NULL,
    used_at    timestamptz
);

CREATE INDEX password_resets_user_idx ON deskdb.password_resets (user_id) WHERE used_at IS NULL;
