-- Encrypted secrets (M3, issue #42). One row per key version that has ever
-- been used. check_value is a known string sealed under that key: the server
-- opens it at start, so a missing or wrong DESKDB_SECRET_KEY stops the start
-- with a clear message instead of failing on every secret it reads later.
CREATE TABLE deskdb.secret_keys (
    version     integer     PRIMARY KEY CHECK (version > 0),
    check_value bytea       NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);
