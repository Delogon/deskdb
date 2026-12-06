-- Review AS3: a notification's title and excerpt may quote field values, such
-- as a record's primary value or an automation's text built from a record.
-- The fields that fed them are kept with the notification, so that the inbox
-- and the digest can check, each time they are read, that the reader may
-- still see those fields; a reader who may not gets the neutral form (the
-- table's name, no excerpt) instead of the text stored at creation.
ALTER TABLE deskdb.notifications
    ADD COLUMN title_fields   uuid[] NOT NULL DEFAULT '{}',
    ADD COLUMN excerpt_fields uuid[] NOT NULL DEFAULT '{}';

-- Entries made before: a comment or mention titled with a record label used
-- the table's primary field; an automation's notice may have quoted any field
-- of its record's table, so every one counts.
UPDATE deskdb.notifications n
SET title_fields = ARRAY[f.id]
FROM deskdb.fields f
WHERE n.kind IN ('mention', 'comment') AND n.record_id IS NOT NULL
  AND f.table_id = n.table_id AND f.is_primary;

UPDATE deskdb.notifications n
SET title_fields = all_fields.ids, excerpt_fields = all_fields.ids
FROM (SELECT table_id, array_agg(id) AS ids FROM deskdb.fields GROUP BY table_id) all_fields
WHERE n.kind = 'automationNotify' AND n.table_id = all_fields.table_id;
