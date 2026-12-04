-- Webhooks: a grace period after a secret rotation, and a way past an event
-- the fanout cannot process.

-- After a rotation, deliveries are signed with the new and the old secret
-- until previous_secret_until, so a receiver can switch without a gap. The
-- old secret is sealed like the current one (same context).
ALTER TABLE deskdb.webhooks
    ADD COLUMN previous_secret bytea,
    ADD COLUMN previous_secret_until timestamptz;

-- An event whose fanout fails is retried later (retry_at) a few times; then it
-- is parked (failed_at) with its last error, and the events behind it go on.
-- Parked events are removed with the old deliveries.
ALTER TABLE deskdb.webhook_events
    ADD COLUMN attempts integer NOT NULL DEFAULT 0,
    ADD COLUMN last_error text,
    ADD COLUMN retry_at timestamptz,
    ADD COLUMN failed_at timestamptz;

-- Marks that an instance was upgraded to M3 with audit events already in its
-- log. Such an instance keeps its audit events forever until the operator sets
-- DESKDB_AUDIT_RETENTION, instead of losing everything older than the new
-- default (one year) at the first daily prune. A new installation has no
-- events yet, gets no mark, and uses the default.
CREATE TABLE deskdb.instance_flags (
    name   text PRIMARY KEY,
    set_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO deskdb.instance_flags (name)
SELECT 'audit_keep_until_configured' WHERE EXISTS (SELECT 1 FROM deskdb.audit_events);
