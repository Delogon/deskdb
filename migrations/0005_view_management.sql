ALTER TABLE datenbank.views
    ADD COLUMN ordinal integer NOT NULL DEFAULT 0,
    ADD COLUMN locked boolean NOT NULL DEFAULT false;

WITH numbered AS (
    SELECT id, row_number() OVER (
        PARTITION BY table_id, owner_user_id ORDER BY created_at, id
    ) - 1 AS ordinal
    FROM datenbank.views
)
UPDATE datenbank.views AS v
SET ordinal = numbered.ordinal
FROM numbered
WHERE v.id = numbered.id;

ALTER TABLE datenbank.trash
    ADD COLUMN owner_user_id uuid REFERENCES datenbank.users (id) ON DELETE CASCADE;

INSERT INTO datenbank.trash
    (workspace_id, kind, object_id, parent_id, label, snapshot, deleted_by, deleted_at, owner_user_id)
SELECT b.workspace_id, 'view', v.id, v.table_id, v.name,
       '{}'::jsonb, deleted.actor_id, v.deleted_at, v.owner_user_id
FROM datenbank.views v
JOIN datenbank.tables t ON t.id = v.table_id
JOIN datenbank.bases b ON b.id = t.base_id
JOIN LATERAL (
    SELECT a.actor_id
    FROM datenbank.audit_events a
    JOIN datenbank.users u ON u.id = a.actor_id
    WHERE a.action = 'view.trash' AND a.object_id = v.id::text
    ORDER BY a.id DESC
    LIMIT 1
) deleted ON true
WHERE v.deleted_at IS NOT NULL
ON CONFLICT (kind, object_id) DO NOTHING;
