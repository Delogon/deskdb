-- M8-P11: the roles a page with access 'roles' is shown to. Owners, admins and
-- the page's creator see it without a row here.
CREATE TABLE deskdb.page_access (
    page_id uuid NOT NULL REFERENCES deskdb.pages (id) ON DELETE CASCADE,
    role    text NOT NULL CHECK (role IN ('editor', 'commenter', 'viewer')),
    PRIMARY KEY (page_id, role)
);
