-- Agent-safe tokens (M6-A01). A token gets its own table and a grant of the
-- shape [{workspaceId, baseIds?, capabilities}]: per workspace, optionally per
-- base, and by capability group instead of read or write. Tokens leave
-- deskdb.sessions. There is no compatibility before v0.1: every token made
-- with the old workspace-wide scopes is deleted here and has to be made again.
DELETE FROM deskdb.sessions WHERE kind = 'token';

DROP INDEX IF EXISTS deskdb.sessions_tokens_idx;
ALTER TABLE deskdb.sessions
    DROP CONSTRAINT IF EXISTS sessions_kind_check,
    DROP COLUMN kind,
    DROP COLUMN name,
    DROP COLUMN scopes,
    DROP COLUMN hint,
    DROP COLUMN last_used_at;

CREATE TABLE deskdb.api_tokens (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id       uuid NOT NULL REFERENCES deskdb.users (id) ON DELETE CASCADE,
    -- personal: made by a person (dsk_...). oauth: issued to a connected app.
    kind          text NOT NULL DEFAULT 'personal' CHECK (kind IN ('personal', 'oauth')),
    name          text NOT NULL,
    -- The client's name for an oauth token.
    client_name   text NOT NULL DEFAULT '',
    -- The end of the secret, so its owner can tell tokens apart.
    hint          text NOT NULL DEFAULT '',
    hash          bytea NOT NULL,
    grants        jsonb NOT NULL DEFAULT '[]'::jsonb,
    two_factor    boolean NOT NULL DEFAULT false,
    client_id     text,
    created_at    timestamptz NOT NULL DEFAULT now(),
    expires_at    timestamptz NOT NULL,
    last_used_at  timestamptz,
    -- api, mcp or cli.
    last_used_via text CHECK (last_used_via IN ('api', 'mcp', 'cli')),
    user_agent    text NOT NULL DEFAULT '',
    ip            text NOT NULL DEFAULT '',
    revoked_at    timestamptz
);

CREATE UNIQUE INDEX api_tokens_hash_idx ON deskdb.api_tokens (hash);
CREATE INDEX api_tokens_user_idx ON deskdb.api_tokens (user_id, created_at DESC);
