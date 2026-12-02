ALTER TABLE deskdb.views
    ADD COLUMN ordinal integer NOT NULL DEFAULT 0,
    ADD COLUMN locked boolean NOT NULL DEFAULT false;

WITH numbered AS (
    SELECT id, row_number() OVER (
        PARTITION BY table_id, owner_user_id ORDER BY created_at, id
    ) - 1 AS ordinal
    FROM deskdb.views
)
UPDATE deskdb.views AS v
SET ordinal = numbered.ordinal
FROM numbered
WHERE v.id = numbered.id;

ALTER TABLE deskdb.trash
    ADD COLUMN owner_user_id uuid REFERENCES deskdb.users (id) ON DELETE CASCADE;

INSERT INTO deskdb.trash
    (workspace_id, kind, object_id, parent_id, label, snapshot, deleted_by, deleted_at, owner_user_id)
SELECT b.workspace_id, 'view', v.id, v.table_id, v.name,
       '{}'::jsonb, deleted.actor_id, v.deleted_at, v.owner_user_id
FROM deskdb.views v
JOIN deskdb.tables t ON t.id = v.table_id
JOIN deskdb.bases b ON b.id = t.base_id
JOIN LATERAL (
    SELECT a.actor_id
    FROM deskdb.audit_events a
    JOIN deskdb.users u ON u.id = a.actor_id
    WHERE a.action = 'view.trash' AND a.object_id = v.id::text
    ORDER BY a.id DESC
    LIMIT 1
) deleted ON true
WHERE v.deleted_at IS NOT NULL
ON CONFLICT (kind, object_id) DO NOTHING;
