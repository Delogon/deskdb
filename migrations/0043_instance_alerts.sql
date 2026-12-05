-- Alerts without SMTP (M5, docs/OPERATIONS.md "Alerts"): instance-wide alerts
-- that the server raises (a failed backup, failing scorecard checks, dead
-- jobs), where they were notified and how the optional channels are set up.

-- One row per occurrence of an alert. An alert is open until the condition
-- that raised it is gone (cleared_at); the cleared rows are the history. At
-- most one occurrence of a key is open at a time.
CREATE TABLE deskdb.instance_alerts (
    id              uuid PRIMARY KEY DEFAULT uuidv7(),
    key             text NOT NULL CHECK (key <> '' AND length(key) <= 100),
    severity        text NOT NULL CHECK (severity IN ('info', 'warning', 'critical')),
    -- The values the message of the key is written from.
    args            jsonb NOT NULL DEFAULT '{}'::jsonb,
    first_seen_at   timestamptz NOT NULL DEFAULT now(),
    last_seen_at    timestamptz NOT NULL DEFAULT now(),
    acknowledged_at timestamptz,
    acknowledged_by uuid REFERENCES deskdb.users (id) ON DELETE SET NULL,
    cleared_at      timestamptz
);

CREATE UNIQUE INDEX instance_alerts_open_key ON deskdb.instance_alerts (key) WHERE cleared_at IS NULL;
CREATE INDEX instance_alerts_first_seen_idx ON deskdb.instance_alerts (first_seen_at DESC);

-- Deduplication: one row per alert key, channel and day (UTC) that was
-- notified. A second notification the same day finds its row and is dropped.
-- alert_id is the occurrence that made the notification; the rows go with it.
CREATE TABLE deskdb.alert_notifications (
    alert_id   uuid NOT NULL REFERENCES deskdb.instance_alerts (id) ON DELETE CASCADE,
    key        text NOT NULL,
    channel    text NOT NULL CHECK (channel IN ('email', 'webhook', 'ntfy')),
    day        date NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (key, channel, day)
);

-- The channel settings that are not secret. At most one row; no row means the
-- defaults (e-mail on, nothing else).
CREATE TABLE deskdb.alert_channels (
    singleton     boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    email_enabled boolean NOT NULL DEFAULT true,
    webhook_url   text NOT NULL DEFAULT '',
    -- The language of what webhook and push receivers are sent.
    language      text NOT NULL DEFAULT 'en' CHECK (language IN ('en', 'de')),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    updated_by    uuid REFERENCES deskdb.users (id) ON DELETE SET NULL
);

-- The channel secrets, each sealed with the instance's secret key
-- (internal/secrets): the webhook signing secret, and the push and heartbeat
-- URLs, which carry a topic or token that is as good as a password.
CREATE TABLE deskdb.alert_secrets (
    name       text PRIMARY KEY CHECK (name IN ('webhook_secret', 'ntfy_url', 'heartbeat_url')),
    value      bytea NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    updated_by uuid REFERENCES deskdb.users (id) ON DELETE SET NULL
);
