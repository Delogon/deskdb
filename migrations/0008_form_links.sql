CREATE TABLE deskdb.form_links (
    view_id uuid PRIMARY KEY REFERENCES deskdb.views(id) ON DELETE CASCADE,
    token_hash bytea NOT NULL UNIQUE,
    require_sign_in boolean NOT NULL DEFAULT false,
    response_cap integer CHECK (response_cap > 0),
    response_count bigint NOT NULL DEFAULT 0 CHECK (response_count >= 0)
);
