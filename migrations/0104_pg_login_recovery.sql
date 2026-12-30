-- What the maintenance process has to finish, or must not repeat, when it
-- stops in the middle of work on a PostgreSQL login (internal/pgconn).

-- The role has a new password, and the sessions that signed in with the old
-- one may still be open. Set with the new password in one transaction, and
-- cleared when they have ended.
ALTER TABLE deskdb.pg_logins ADD COLUMN end_sessions boolean NOT NULL DEFAULT false;

-- The job (pgconn.restore) whose copy was put in the place of the database
-- last. Set in the transaction that swaps the two, so that a job that runs
-- again does not replace what was written since.
ALTER TABLE deskdb.app_databases ADD COLUMN restored_job uuid;
