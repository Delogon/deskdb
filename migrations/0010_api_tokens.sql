-- Personal access tokens (M3). A token lives in the same store as a session:
-- only its hash is kept, it expires and it can be revoked. The kind tells the
-- two apart. A token adds a name, its scopes, the last four characters of its
-- secret so its owner can tell tokens apart, and when it was last used. Its
-- one expiry is kept in both expiry columns.
ALTER TABLE deskdb.sessions
    ADD COLUMN kind text NOT NULL DEFAULT 'session',
    ADD COLUMN name text NOT NULL DEFAULT '',
    ADD COLUMN scopes jsonb NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN hint text NOT NULL DEFAULT '',
    ADD COLUMN last_used_at timestamptz,
    ADD CONSTRAINT sessions_kind_check CHECK (kind IN ('session', 'token'));

CREATE INDEX sessions_tokens_idx ON deskdb.sessions (user_id, created_at DESC) WHERE kind = 'token';
