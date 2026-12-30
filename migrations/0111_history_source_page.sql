-- M8-P06: a write made on a page of a base names that as its source.
--
-- The new checks allow one value more than the old ones, so every row passes
-- them. NOT VALID skips the look at old rows, which on a long history would
-- hold up the start.
ALTER TABLE deskdb.record_history DROP CONSTRAINT record_history_source_check;
ALTER TABLE deskdb.record_history ADD CONSTRAINT record_history_source_check
    CHECK (source IN ('web', 'api', 'import', 'automation', 'form', 'mcp', 'page')) NOT VALID;

ALTER TABLE deskdb.changes DROP CONSTRAINT changes_source_check;
ALTER TABLE deskdb.changes ADD CONSTRAINT changes_source_check
    CHECK (source IN ('web', 'api', 'import', 'automation', 'form', 'mcp', 'page')) NOT VALID;

-- The editor of a page is on the page too.
ALTER TABLE deskdb.page_versions DROP CONSTRAINT page_versions_source_check;
ALTER TABLE deskdb.page_versions ADD CONSTRAINT page_versions_source_check
    CHECK (source IN ('web', 'api', 'import', 'automation', 'form', 'mcp', 'page')) NOT VALID;
