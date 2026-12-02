-- Field descriptions, shown as a hint in the header.
ALTER TABLE deskdb.fields
    ADD COLUMN description text NOT NULL DEFAULT '';

-- The parent of a trash entry is its parent_id; a separate base_id was never
-- needed.
ALTER TABLE deskdb.trash
    DROP COLUMN base_id;
