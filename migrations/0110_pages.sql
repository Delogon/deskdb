-- M8-P01: the pages of a base (package internal/pages).
--
-- A page is one JSON document of blocks that name tables, fields, views,
-- automations and pages by id. Nothing here refers to those with a foreign
-- key: deleting one of them never fails because of a page, the page then says
-- what is missing.
CREATE TABLE deskdb.pages (
    id         uuid PRIMARY KEY,
    base_id    uuid NOT NULL REFERENCES deskdb.bases (id) ON DELETE CASCADE,
    name       text NOT NULL,
    icon       text NOT NULL DEFAULT '',
    position   integer NOT NULL DEFAULT 0,
    -- Who sees the page: everybody who may read the base, chosen roles, or
    -- its creator.
    access     text NOT NULL DEFAULT 'base' CHECK (access IN ('base', 'roles', 'draft')),
    document   jsonb NOT NULL,
    -- The number of the newest row of page_versions.
    version    integer NOT NULL DEFAULT 1 CHECK (version > 0),
    -- No foreign key: a snapshot must load after the person is gone.
    created_by uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz,
    deleted_by uuid
);
CREATE INDEX pages_base_idx ON deskdb.pages (base_id, position);

-- What a page was after each change of its name, icon or document. The last
-- 100 stay, and everything of the last 30 days.
CREATE TABLE deskdb.page_versions (
    page_id    uuid NOT NULL REFERENCES deskdb.pages (id) ON DELETE CASCADE,
    version    integer NOT NULL CHECK (version > 0),
    name       text NOT NULL,
    icon       text NOT NULL,
    document   jsonb NOT NULL,
    author_id  uuid,
    source     text NOT NULL
        CHECK (source IN ('web', 'api', 'import', 'automation', 'form', 'mcp')),
    -- The change set that made it (deskdb.changes).
    change_id  uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (page_id, version)
);
CREATE INDEX page_versions_change_idx ON deskdb.page_versions (change_id) WHERE change_id IS NOT NULL;

-- A change set is about the records of a table or about one page.
ALTER TABLE deskdb.changes ADD COLUMN page_id uuid;
ALTER TABLE deskdb.changes ALTER COLUMN table_id DROP NOT NULL;
ALTER TABLE deskdb.changes ADD CONSTRAINT changes_subject_check CHECK (num_nonnulls(table_id, page_id) = 1);
