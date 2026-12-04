-- Automations: outbound actions, the webhook trigger, test runs and failure
-- alerts (M3, issue #54). docs/AUTOMATIONS.md describes them.

ALTER TABLE deskdb.automations
    -- The secret values of the automation: the webhook trigger's URL token
    -- and signing secret, and the secret headers of its "call a URL" steps.
    -- A JSON object sealed with the server's secret key under the context
    -- "automation:<id>:secrets". Never stored in the clear.
    ADD COLUMN secrets bytea,
    -- SHA-256 of the webhook trigger's URL token, so a received request finds
    -- its automation with one indexed lookup. NULL for other triggers.
    ADD COLUMN hook_token_hash bytea,
    -- Failed runs in a row, not counting test runs. A run that succeeds
    -- resets it; reaching the alert threshold tells the owner once.
    ADD COLUMN consecutive_failures integer NOT NULL DEFAULT 0,
    ADD COLUMN failure_alerted boolean NOT NULL DEFAULT false;

CREATE UNIQUE INDEX automations_hook_idx ON deskdb.automations (hook_token_hash)
    WHERE hook_token_hash IS NOT NULL;

-- A test run, started from the builder, acts as whoever started it and does
-- not count towards failure alerts.
ALTER TABLE deskdb.automation_runs ADD COLUMN test boolean NOT NULL DEFAULT false;
