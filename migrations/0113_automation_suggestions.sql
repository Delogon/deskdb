-- M8-P19: what the daily job found in the record history of each table that a
-- person could let an automation or a default value do
-- (docs/AUTOMATIONS.md, "Suggested automations"). Derived data: the next run
-- replaces it. data holds field and option ids, counts, member ids and
-- record ids, never a cell value of text or numbers.
CREATE TABLE deskdb.automation_suggestions (
    table_id    uuid NOT NULL REFERENCES deskdb.tables (id) ON DELETE CASCADE,
    key         text NOT NULL,
    pattern     text NOT NULL CHECK (pattern IN ('followup', 'default', 'reminder', 'form')),
    data        jsonb NOT NULL,
    computed_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (table_id, key)
);
