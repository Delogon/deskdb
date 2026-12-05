-- Recovery key and recovery kit (M5-S03).
--
-- recovery_keys holds the 256-bit recovery keys of this instance, each sealed
-- with the instance secret key (internal/secrets, context
-- "deskdb.recovery_key"). One key is current; keys retired by a rotation are
-- kept, still sealed, so that older archives can be restored by this instance.
CREATE TABLE deskdb.recovery_keys (
    id         text        PRIMARY KEY CHECK (id ~ '^[0-9a-f]{16}$'),
    sealed_key bytea       NOT NULL,
    state      text        NOT NULL DEFAULT 'current' CHECK (state IN ('current', 'retired')),
    created_at timestamptz NOT NULL DEFAULT now(),
    retired_at timestamptz,
    CHECK ((state = 'retired') = (retired_at IS NOT NULL))
);
CREATE UNIQUE INDEX recovery_keys_one_current ON deskdb.recovery_keys ((true)) WHERE state = 'current';

-- recovery_kit is the single row about the kit of the current recovery key:
-- when it was made and who confirmed that it was saved. Only a hash of the
-- check code is stored.
CREATE TABLE deskdb.recovery_kit (
    singleton       boolean     PRIMARY KEY DEFAULT true CHECK (singleton),
    key_id          text        NOT NULL REFERENCES deskdb.recovery_keys (id),
    created_at      timestamptz NOT NULL DEFAULT now(),
    check_code_hash bytea,
    confirmed_by    uuid        REFERENCES deskdb.users (id) ON DELETE SET NULL,
    confirmed_at    timestamptz
);
