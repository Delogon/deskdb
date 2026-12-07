-- Workspace time zone (M7 fix pass, C7).
--
-- The IANA time zone a workspace's days begin and end in. It is the default
-- of every bucketed aggregate, chart and share link that names no zone of its
-- own, and of the MCP aggregate tool. A chart view stores the zone it was
-- saved with, so changing this later moves no saved chart.
--
-- 'UTC' is the default, which is what a bucket without a zone used before.
-- The name is checked against PostgreSQL's zone database when it is set.
ALTER TABLE deskdb.workspaces
    ADD COLUMN time_zone text NOT NULL DEFAULT 'UTC'
        CHECK (time_zone ~ '^[A-Za-z0-9_+\-]+(/[A-Za-z0-9_+\-]+){0,2}$' AND length(time_zone) <= 64);
