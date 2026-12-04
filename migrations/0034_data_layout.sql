-- Safe upgrades (#85): the data layout version, separate from the migration
-- number. A migration changes the schema; the layout version changes only when
-- stored data needs a conversion that SQL migrations do not do (a file layout, a
-- serialised format). A backup or snapshot carries this table, so a restore can
-- tell which layout the data has and bring it up to the running build's.
-- docs/UPGRADING.md describes the policy.
CREATE TABLE instance_meta (
    key        text PRIMARY KEY,
    value      text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Layout 1 is the layout of every release up to and including this one.
INSERT INTO instance_meta (key, value) VALUES ('layout_version', '1');
