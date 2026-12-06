-- The AI provider layer (M6, docs/AI.md): the sealed API key, the usage of
-- the model per workspace, user, feature and day, and the per-workspace
-- switches. Nothing is on by default.

-- A workspace opts in to AI features (an owner sets it). The budget is the
-- workspace's own cap in tokens per calendar month; null follows the
-- instance setting. ai_personal_data says whether personal values may go to
-- the AI provider; it is off, and nothing reads it yet besides the layer's
-- refusal of personal fields (the switch and its rule come with the personal
-- data work).
ALTER TABLE deskdb.workspaces
    ADD COLUMN ai_enabled              boolean NOT NULL DEFAULT false,
    ADD COLUMN ai_monthly_token_budget bigint CHECK (ai_monthly_token_budget IS NULL OR ai_monthly_token_budget >= 0),
    ADD COLUMN ai_personal_data        boolean NOT NULL DEFAULT false;

-- Requests and tokens per workspace, user, feature and day (UTC). A row per
-- combination, counted up with every call. user_id is not a foreign key, so
-- that deleting an account does not change what a workspace has used.
CREATE TABLE deskdb.ai_usage (
    workspace_id  uuid   NOT NULL REFERENCES deskdb.workspaces (id) ON DELETE CASCADE,
    user_id       uuid   NOT NULL,
    feature       text   NOT NULL CHECK (feature <> '' AND length(feature) <= 40),
    day           date   NOT NULL,
    requests      bigint NOT NULL DEFAULT 0,
    input_tokens  bigint NOT NULL DEFAULT 0,
    output_tokens bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (workspace_id, user_id, feature, day)
);

CREATE INDEX ai_usage_day_idx ON deskdb.ai_usage (workspace_id, day);

-- The provider's API key, sealed with the instance's secret key
-- (internal/secrets). At most one row.
CREATE TABLE deskdb.ai_secret (
    singleton  boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    api_key    bytea NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    updated_by uuid REFERENCES deskdb.users (id) ON DELETE SET NULL
);
