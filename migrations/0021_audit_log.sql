-- Audit log viewer (M3, issue #52). docs/AUDIT.md is the event catalogue.
--
-- The workspace audit view pages through one workspace's events newest
-- first, by id, optionally for one actor. Retention removes the oldest events
-- by created_at, which audit_events_time_idx already serves.
CREATE INDEX audit_events_workspace_id_idx ON deskdb.audit_events (workspace_id, id DESC);
CREATE INDEX audit_events_workspace_actor_idx ON deskdb.audit_events (workspace_id, actor_id, id DESC);

-- A refused sign-in now has its own action, so it can be filtered for.
UPDATE deskdb.audit_events
SET action = 'auth.sign_in_failed'
WHERE action = 'auth.sign_in' AND details->>'result' = 'refused';
