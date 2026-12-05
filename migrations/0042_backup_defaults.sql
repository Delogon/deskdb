-- Backups on and encrypted by default (M5-S04).
--
-- backup_runs.recovery_key_id says which recovery key (internal/recovery, key
-- id) wraps the key of a recovery_key archive, so that the history shows which
-- kit restores which archive. Empty for the other encryption modes.
ALTER TABLE deskdb.backup_runs ADD COLUMN recovery_key_id text NOT NULL DEFAULT '';

-- backup_defaults is the single row behind the default backup schedule.
-- minute_spread is a random minute (0-59) chosen once per instance, so that
-- many instances do not all start their nightly backup in the same minute.
-- upgraded is true when the instance already had users when this migration
-- ran, that is, when it came from an earlier version: the admin panel then
-- tells the admins that the default schedule was switched on. A schedule that
-- an admin stored, even an empty one ("off"), always wins over the default.
CREATE TABLE deskdb.backup_defaults (
    singleton     boolean  PRIMARY KEY DEFAULT true CHECK (singleton),
    minute_spread smallint NOT NULL CHECK (minute_spread BETWEEN 0 AND 59),
    upgraded      boolean  NOT NULL DEFAULT false
);

INSERT INTO deskdb.backup_defaults (minute_spread, upgraded)
SELECT floor(random() * 60)::smallint, EXISTS (SELECT 1 FROM deskdb.users);
