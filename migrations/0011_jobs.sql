-- Background jobs (M3, issue #41). A job is a row; workers claim rows with
-- FOR UPDATE SKIP LOCKED, so several workers, even in several processes, never
-- run the same job twice at once. docs/JOBS.md describes the life of a job.
CREATE TABLE deskdb.jobs (
    id           uuid PRIMARY KEY DEFAULT uuidv7(),
    kind         text NOT NULL,
    payload      jsonb NOT NULL DEFAULT '{}',
    -- queued: waiting for run_at. running: claimed until lease_until.
    -- failed: the last attempt failed; runs again at run_at.
    -- done, skipped and dead are final.
    state        text NOT NULL DEFAULT 'queued'
                 CHECK (state IN ('queued', 'running', 'failed', 'done', 'skipped', 'dead')),
    attempts     integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    max_attempts integer NOT NULL CHECK (max_attempts >= 1),
    run_at       timestamptz NOT NULL DEFAULT now(),
    -- The claim token changes with every claim, so a worker whose lease was
    -- taken over can no longer finish or fail the job.
    claim_token  uuid,
    lease_until  timestamptz,
    last_error   text,
    -- The schedule that created the job, if any.
    schedule     text,
    created_at   timestamptz NOT NULL DEFAULT now(),
    finished_at  timestamptz,
    CHECK ((state = 'running') = (lease_until IS NOT NULL AND claim_token IS NOT NULL))
);

-- What a worker looks for: due work, oldest first.
CREATE INDEX jobs_due_idx ON deskdb.jobs (run_at, id) WHERE state IN ('queued', 'failed');
-- What the reaper looks for: running jobs whose lease ran out.
CREATE INDEX jobs_lease_idx ON deskdb.jobs (lease_until) WHERE state = 'running';
-- Metrics count by state, and retention removes old finished jobs.
CREATE INDEX jobs_state_idx ON deskdb.jobs (state, finished_at);
-- A schedule adds no run while its previous one is unfinished.
CREATE INDEX jobs_schedule_idx ON deskdb.jobs (schedule)
    WHERE schedule IS NOT NULL AND state IN ('queued', 'running', 'failed');

-- Recurring jobs. next_run_at is advanced in the same transaction that
-- enqueues a run, so a restart neither repeats nor loses a run.
CREATE TABLE deskdb.job_schedules (
    name        text PRIMARY KEY,
    kind        text NOT NULL,
    spec        text NOT NULL,
    payload     jsonb NOT NULL DEFAULT '{}',
    next_run_at timestamptz NOT NULL,
    last_run_at timestamptz,
    updated_at  timestamptz NOT NULL DEFAULT now()
);
