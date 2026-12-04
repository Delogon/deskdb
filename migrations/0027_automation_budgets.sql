-- Automations: a budget for the runs one chain may start, and a quota for the
-- e-mail an automation sends to addresses outside the workspace (M3 review,
-- B2 and B4). docs/AUTOMATIONS.md describes both.

-- The run that started a chain: the first run that no automation's write
-- led to. A run that starts a chain is its own root. The runs of one root
-- are counted against the chain budget.
ALTER TABLE deskdb.automation_runs ADD COLUMN root_run_id uuid;
UPDATE deskdb.automation_runs SET root_run_id = id;
ALTER TABLE deskdb.automation_runs ALTER COLUMN root_run_id SET NOT NULL;
CREATE INDEX automation_runs_root_idx ON deskdb.automation_runs (root_run_id);

-- E-mail that automations sent to addresses outside the workspace, counted
-- per workspace and clock hour, so the quota holds across processes.
CREATE TABLE deskdb.automation_email_quota (
    workspace_id uuid NOT NULL REFERENCES deskdb.workspaces (id) ON DELETE CASCADE,
    hour         timestamptz NOT NULL,
    sent         integer NOT NULL,
    PRIMARY KEY (workspace_id, hour)
);
