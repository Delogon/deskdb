-- Field descriptions, shown as a hint in the header.
ALTER TABLE datenbank.fields
    ADD COLUMN description text NOT NULL DEFAULT '';

-- The parent of a trash entry is its parent_id; a separate base_id was never
-- needed.
ALTER TABLE datenbank.trash
    DROP COLUMN base_id;
