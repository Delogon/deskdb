-- M5 review fixes S2, S3 and S4: what the runtime role may no longer do.
--
-- S3/S4: deskdb.audit_prune and deskdb.audit_set_signature change the chain
-- (they delete the oldest rows and write the signature of an anchor or a
-- pruning marker). A leaked runtime role could use them to remove history
-- older than 23 hours or to put an invalid signature on an anchor, so they
-- are the owner's: the retention job and the signer connect with
-- DESKDB_OWNER_DATABASE_URL (docs/AUDIT.md, "Retention and the pruning
-- marker"). The check of the chain also compares a marker with the configured
-- retention.
--
-- S2: the runtime role only reads deskdb.signing_keys. Which keys are trusted
-- for a backup archive is decided by that table, so adding to it must not be
-- possible with the runtime role; the instance's signing key is created
-- through the owner connection.
--
-- sync_audit_grants (called by sync_roles after every migration and restore)
-- keeps both. Without the roles (a single-role setup) nothing is revoked.
CREATE OR REPLACE FUNCTION deskdb.sync_audit_grants() RETURNS void
LANGUAGE plpgsql
AS $fn$
BEGIN
    IF to_regrole('deskdb_owner') IS NULL OR to_regrole('deskdb_bases') IS NULL OR to_regrole('deskdb_app') IS NULL THEN
        RETURN;
    END IF;
    IF NOT pg_has_role(current_user, 'deskdb_owner', 'MEMBER')
       AND NOT (SELECT rolsuper FROM pg_roles WHERE rolname = current_user) THEN
        RETURN;
    END IF;
    REVOKE UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER ON deskdb.audit_events FROM deskdb_app, deskdb_bases;
    GRANT SELECT, INSERT ON deskdb.audit_events TO deskdb_app;
    REVOKE INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER ON deskdb.audit_anchors, deskdb.audit_prunes FROM deskdb_app, deskdb_bases;
    GRANT SELECT ON deskdb.audit_anchors, deskdb.audit_prunes TO deskdb_app;
    -- M5 review S3, S4: pruning and signing are the owner's.
    REVOKE EXECUTE ON FUNCTION deskdb.audit_prune(timestamptz, integer), deskdb.audit_set_signature(text, bigint, bytea, text)
        FROM PUBLIC, deskdb_app, deskdb_bases;
    -- M5 review S2: the signing keys are read-only for the runtime role.
    REVOKE INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER ON deskdb.signing_keys FROM deskdb_app, deskdb_bases;
    GRANT SELECT ON deskdb.signing_keys TO deskdb_app;
    REVOKE EXECUTE ON FUNCTION deskdb.sync_audit_grants() FROM PUBLIC, deskdb_app, deskdb_bases;
END
$fn$;

SELECT deskdb.sync_roles();
