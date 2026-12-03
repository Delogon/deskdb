CREATE TABLE deskdb.view_links (
    view_id uuid PRIMARY KEY REFERENCES deskdb.views(id) ON DELETE CASCADE,
    token_hash bytea NOT NULL UNIQUE,
    password_hash bytea,
    embed_origins text[] NOT NULL DEFAULT '{}'
);
