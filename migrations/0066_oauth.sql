-- The OAuth 2.1 authorization server (M6-A13, docs/OAUTH.md). Hosted AI
-- clients (claude.ai, ChatGPT) connect to /mcp through it. Nothing here is
-- used until an admin turns oauth.enabled on; an upgraded install gets empty
-- tables. All four tables are about the installation, not about one base.

-- A client that identified itself: by an HTTPS URL to its metadata document
-- (registration 'metadata', client_id is that URL, the document is cached
-- here) or by dynamic registration (registration 'dynamic', client_id is the
-- id the server issued). Every string came from the client and is data.
CREATE TABLE deskdb.oauth_clients (
    id                  uuid PRIMARY KEY DEFAULT uuidv7(),
    registration        text NOT NULL CHECK (registration IN ('metadata', 'dynamic')),
    client_id           text NOT NULL UNIQUE,
    name                text NOT NULL,
    uri                 text NOT NULL DEFAULT '',
    redirect_uris       text[] NOT NULL,
    -- metadata: when the cached document is to be fetched again.
    document_expires_at timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    last_used_at        timestamptz,
    -- Removed and blocked by an admin: no new request is accepted.
    blocked_at          timestamptz
);

-- A pending authorization request, between /oauth/authorize and the
-- person's decision on the consent screen. It lives 10 minutes. Its id is a
-- random secret kept only as a hash.
CREATE TABLE deskdb.oauth_requests (
    id_hash        bytea PRIMARY KEY,
    client_id      uuid NOT NULL REFERENCES deskdb.oauth_clients (id) ON DELETE CASCADE,
    redirect_uri   text NOT NULL,
    state          text NOT NULL DEFAULT '',
    code_challenge text NOT NULL,
    resource       text NOT NULL,
    -- The capabilities the client asked for: an upper bound of the grant.
    scopes         text[] NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    expires_at     timestamptz NOT NULL
);

-- An authorization code: single use, 60 seconds. It carries what the person
-- approved until the client exchanges it. A code presented a second time
-- ends the connection it issued (connection_id).
CREATE TABLE deskdb.oauth_codes (
    hash            bytea PRIMARY KEY,
    client_id       uuid NOT NULL REFERENCES deskdb.oauth_clients (id) ON DELETE CASCADE,
    user_id         uuid NOT NULL REFERENCES deskdb.users (id) ON DELETE CASCADE,
    redirect_uri    text NOT NULL,
    code_challenge  text NOT NULL,
    resource        text NOT NULL,
    grants          jsonb NOT NULL,
    two_factor      boolean NOT NULL DEFAULT false,
    connection_days integer NOT NULL CHECK (connection_days BETWEEN 1 AND 365),
    created_at      timestamptz NOT NULL DEFAULT now(),
    expires_at      timestamptz NOT NULL,
    used_at         timestamptz,
    connection_id   uuid
);

-- A connected app: a person, a client, the access token (its row in
-- api_tokens holds the grant) and the current refresh token. A refresh token
-- rotates on every use; the last ones are kept as hashes so that a reused one
-- is recognised and ends the connection.
CREATE TABLE deskdb.oauth_connections (
    id                     uuid PRIMARY KEY DEFAULT uuidv7(),
    user_id                uuid NOT NULL REFERENCES deskdb.users (id) ON DELETE CASCADE,
    client_id              uuid NOT NULL REFERENCES deskdb.oauth_clients (id) ON DELETE CASCADE,
    token_id               uuid NOT NULL UNIQUE REFERENCES deskdb.api_tokens (id) ON DELETE CASCADE,
    -- Where the browser went back to when the person approved it.
    redirect_uri           text NOT NULL DEFAULT '',
    refresh_hash           bytea UNIQUE,
    refresh_expires_at     timestamptz,
    retired_refresh_hashes bytea[] NOT NULL DEFAULT '{}',
    created_at             timestamptz NOT NULL DEFAULT now(),
    expires_at             timestamptz NOT NULL,
    refreshed_at           timestamptz,
    ended_at               timestamptz,
    end_reason             text NOT NULL DEFAULT ''
);

CREATE INDEX oauth_connections_user_idx ON deskdb.oauth_connections (user_id, created_at DESC);
CREATE INDEX oauth_connections_client_idx ON deskdb.oauth_connections (client_id);
CREATE INDEX oauth_connections_retired_idx ON deskdb.oauth_connections USING gin (retired_refresh_hashes);

ALTER TABLE deskdb.oauth_codes
    ADD CONSTRAINT oauth_codes_connection_fk FOREIGN KEY (connection_id)
        REFERENCES deskdb.oauth_connections (id) ON DELETE SET NULL;

-- The resource an OAuth access token was issued for (RFC 8707): /mcp refuses
-- a token issued for any other. Null for personal tokens.
ALTER TABLE deskdb.api_tokens ADD COLUMN resource text;
