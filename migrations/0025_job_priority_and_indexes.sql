-- Fairness between kinds of job, and indexes M3's queries and foreign keys
-- were missing.

-- A job's priority is copied from its kind when it is enqueued; due jobs are
-- claimed by priority, then by due time (see internal/jobs). The due index
-- leads with the kind, so a worker reads each kind's queue separately and a
-- long queue of one kind does not slow the claim of another. It also serves
-- "is a job of this kind waiting" (the webhook fanout asks that on every
-- batch of events).
ALTER TABLE deskdb.jobs ADD COLUMN priority smallint NOT NULL DEFAULT 0;
DROP INDEX deskdb.jobs_due_idx;
CREATE INDEX jobs_due_idx ON deskdb.jobs (kind, priority DESC, run_at, id)
    WHERE state IN ('queued', 'failed');

-- The sweeps of webhook deliveries.
CREATE INDEX webhook_deliveries_finished_idx ON deskdb.webhook_deliveries (finished_at)
    WHERE status IN ('delivered', 'failed', 'cancelled');
CREATE INDEX webhook_deliveries_pending_idx ON deskdb.webhook_deliveries (created_at)
    WHERE status = 'pending';

-- Foreign keys without an index on the referencing column: deleting a user
-- or a workspace scanned each of these tables. Nullable columns are indexed
-- only where they are set.
CREATE INDEX notifications_actor_idx ON deskdb.notifications (actor_id) WHERE actor_id IS NOT NULL;
CREATE INDEX notifications_workspace_idx ON deskdb.notifications (workspace_id);
CREATE INDEX record_comments_author_idx ON deskdb.record_comments (author_id) WHERE author_id IS NOT NULL;
CREATE INDEX record_comments_workspace_idx ON deskdb.record_comments (workspace_id);
CREATE INDEX webhooks_workspace_all_idx ON deskdb.webhooks (workspace_id);
CREATE INDEX webhooks_created_by_idx ON deskdb.webhooks (created_by) WHERE created_by IS NOT NULL;
CREATE INDEX webhooks_table_idx ON deskdb.webhooks (table_id) WHERE table_id IS NOT NULL;
CREATE INDEX automations_workspace_idx ON deskdb.automations (workspace_id);
CREATE INDEX automations_owner_idx ON deskdb.automations (owner_id) WHERE owner_id IS NOT NULL;
CREATE INDEX automations_created_by_idx ON deskdb.automations (created_by) WHERE created_by IS NOT NULL;
CREATE INDEX invitations_created_by_idx ON deskdb.invitations (created_by) WHERE created_by IS NOT NULL;
CREATE INDEX invitations_accepted_by_idx ON deskdb.invitations (accepted_by) WHERE accepted_by IS NOT NULL;
CREATE INDEX invitations_revoked_by_idx ON deskdb.invitations (revoked_by) WHERE revoked_by IS NOT NULL;
CREATE INDEX invitations_link_idx ON deskdb.invitations (link_id) WHERE link_id IS NOT NULL;
CREATE INDEX sso_states_link_user_idx ON deskdb.sso_states (link_user_id) WHERE link_user_id IS NOT NULL;
CREATE INDEX sso_states_invitation_idx ON deskdb.sso_states (invitation_id) WHERE invitation_id IS NOT NULL;
CREATE INDEX auth_challenges_user_idx ON deskdb.auth_challenges (user_id);
