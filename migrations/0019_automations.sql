-- Automations (M3, issue #50). An automation belongs to a base: one trigger,
-- optional conditions in the view filter format, and an ordered list of
-- actions. docs/AUTOMATIONS.md describes the engine.
CREATE TABLE deskdb.automations (
    id               uuid PRIMARY KEY DEFAULT uuidv7(),
    workspace_id     uuid NOT NULL REFERENCES deskdb.workspaces (id) ON DELETE CASCADE,
    base_id          uuid NOT NULL REFERENCES deskdb.bases (id) ON DELETE CASCADE,
    name             text NOT NULL,
    enabled          boolean NOT NULL DEFAULT false,
    -- Runs act as the owner, with the owner's role at the time of the run.
    -- A deleted account leaves the automation without an owner; it then
    -- cannot run until someone sets it up again.
    owner_id         uuid REFERENCES deskdb.users (id) ON DELETE SET NULL,
    trigger_type     text NOT NULL,
    -- The table whose record writes a record or form trigger watches, so a
    -- write finds the automations it may fire with one indexed lookup.
    trigger_table_id uuid,
    -- The trigger, the conditions and the actions in the API's JSON form.
    trigger          jsonb NOT NULL,
    conditions       jsonb,
    actions          jsonb NOT NULL DEFAULT '[]'::jsonb,
    loop_limit       integer NOT NULL DEFAULT 0 CHECK (loop_limit BETWEEN 0 AND 5),
    -- When a schedule trigger fires next; NULL for other triggers.
    next_run_at      timestamptz,
    created_by       uuid REFERENCES deskdb.users (id) ON DELETE SET NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX automations_base_idx ON deskdb.automations (base_id, created_at, id);
-- What a record write looks for.
CREATE INDEX automations_table_idx ON deskdb.automations (trigger_table_id)
    WHERE enabled AND trigger_table_id IS NOT NULL;
-- What the scheduler looks for.
CREATE INDEX automations_due_idx ON deskdb.automations (next_run_at)
    WHERE enabled AND next_run_at IS NOT NULL;

-- One row per run. A run is created queued in the transaction of what fired
-- it, and a job (kind automations.run) carries it out.
CREATE TABLE deskdb.automation_runs (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    automation_id uuid NOT NULL REFERENCES deskdb.automations (id) ON DELETE CASCADE,
    status        text NOT NULL DEFAULT 'queued'
                  CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'skipped')),
    -- The data the trigger fired with, as references read it.
    trigger       jsonb NOT NULL DEFAULT '{}'::jsonb,
    -- The automations whose runs led to this one, oldest first. Loop
    -- protection counts them.
    chain         uuid[] NOT NULL DEFAULT '{}',
    -- Each action's type, input, output, error and duration.
    steps         jsonb NOT NULL DEFAULT '[]'::jsonb,
    error         text,
    created_at    timestamptz NOT NULL DEFAULT now(),
    started_at    timestamptz,
    finished_at   timestamptz,
    duration_ms   bigint
);

-- One automation's runs, newest first: what the run history pages through.
CREATE INDEX automation_runs_automation_idx ON deskdb.automation_runs (automation_id, id DESC);
-- Retention removes the oldest runs first.
CREATE INDEX automation_runs_created_idx ON deskdb.automation_runs USING brin (created_at);
