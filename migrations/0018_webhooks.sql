-- Webhooks (M3, issue #49). A webhook belongs to a base and sends the changes
-- it selects to a URL. docs/WEBHOOKS.md describes the requests.

CREATE TABLE deskdb.webhooks (
    id                   uuid PRIMARY KEY DEFAULT uuidv7(),
    workspace_id         uuid NOT NULL REFERENCES deskdb.workspaces (id) ON DELETE CASCADE,
    base_id              uuid NOT NULL REFERENCES deskdb.bases (id) ON DELETE CASCADE,
    -- An optional filter: only changes in this table. A purged table takes
    -- its webhooks with it rather than widening them to the whole base.
    table_id             uuid REFERENCES deskdb.tables (id) ON DELETE CASCADE,
    name                 text NOT NULL,
    url                  text NOT NULL,
    events               text[] NOT NULL,
    enabled              boolean NOT NULL DEFAULT true,
    -- A custom JSON body with placeholders, or NULL for the standard body.
    payload_template     text,
    -- The signing secret, sealed with the server's secret key under the
    -- context "webhook:<id>:secret". Never stored in the clear.
    secret               bytea NOT NULL,
    secret_hint          text NOT NULL DEFAULT '',
    -- The member whose access decides what a payload may contain.
    created_by           uuid REFERENCES deskdb.users (id) ON DELETE SET NULL,
    consecutive_failures integer NOT NULL DEFAULT 0,
    disabled_reason      text NOT NULL DEFAULT '',
    disabled_at          timestamptz,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX webhooks_base_idx ON deskdb.webhooks (base_id, created_at);
CREATE INDEX webhooks_workspace_enabled_idx ON deskdb.webhooks (workspace_id) WHERE enabled;

-- Changes waiting to be turned into deliveries. The relay copies the events
-- of workspaces that have an enabled webhook here, and one job at a time
-- works through them in the order they happened.
CREATE TABLE deskdb.webhook_events (
    id           bigint PRIMARY KEY, -- the outbox event's id
    workspace_id uuid NOT NULL,
    topic        text NOT NULL,
    key          uuid NOT NULL,
    event        text NOT NULL,
    payload      jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at   timestamptz NOT NULL
);

-- One message to one webhook. Its id is the idempotency id the receiver sees,
-- the same on every attempt and on a manual redelivery.
CREATE TABLE deskdb.webhook_deliveries (
    id           uuid PRIMARY KEY DEFAULT uuidv7(),
    webhook_id   uuid NOT NULL REFERENCES deskdb.webhooks (id) ON DELETE CASCADE,
    event        text NOT NULL,
    -- Deliveries with the same order key (a record, a table or a base) go
    -- out one after the other, in the order of seq.
    order_key    uuid NOT NULL,
    seq          bigint NOT NULL,
    body         text NOT NULL,
    status       text NOT NULL DEFAULT 'pending'
        CHECK (status IN ('waiting', 'pending', 'delivered', 'failed', 'cancelled')),
    attempts     integer NOT NULL DEFAULT 0,
    job_id       uuid,
    created_at   timestamptz NOT NULL DEFAULT now(),
    finished_at  timestamptz,
    UNIQUE (webhook_id, seq, order_key)
);

CREATE INDEX webhook_deliveries_log_idx ON deskdb.webhook_deliveries (webhook_id, created_at DESC, id DESC);
CREATE INDEX webhook_deliveries_chain_idx ON deskdb.webhook_deliveries (webhook_id, order_key, seq)
    WHERE status IN ('waiting', 'pending');

-- One try at sending a delivery.
CREATE TABLE deskdb.webhook_delivery_attempts (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    delivery_id  uuid NOT NULL REFERENCES deskdb.webhook_deliveries (id) ON DELETE CASCADE,
    attempt      integer NOT NULL,
    manual       boolean NOT NULL DEFAULT false,
    started_at   timestamptz NOT NULL,
    duration_ms  integer NOT NULL,
    status_code  integer,
    success      boolean NOT NULL,
    error        text NOT NULL DEFAULT '',
    -- The first bytes of the response body.
    response     text NOT NULL DEFAULT ''
);

CREATE INDEX webhook_delivery_attempts_delivery_idx ON deskdb.webhook_delivery_attempts (delivery_id, id);
