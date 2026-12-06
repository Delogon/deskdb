-- The last time an agent read the base with SQL, set with each statement. The
-- "bases open to SQL are read" scorecard row reads it instead of scanning the
-- audit log, so it does not depend on how long audit events are kept.
ALTER TABLE deskdb.sql_bases ADD COLUMN last_statement_at timestamptz;
