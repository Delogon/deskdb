-- Granular permissions (M3, #47). Below the workspace role, an owner or admin
-- may give a member another role in one base, and narrow what each role may
-- do with a table or a field. Nothing here exists after the upgrade, so every
-- member keeps exactly the access the workspace role gave before.
--
-- Owners and admins are never narrowed: they manage these rules and see
-- everything. The rules name only the roles below them.

-- A member's role in one base, in place of the workspace role there. Only an
-- editor, commenter or viewer of the workspace has one, and it is one of
-- those three roles. It goes with the membership.
CREATE TABLE deskdb.base_roles (
    base_id      uuid NOT NULL REFERENCES deskdb.bases (id) ON DELETE CASCADE,
    workspace_id uuid NOT NULL,
    user_id      uuid NOT NULL,
    role         text NOT NULL CHECK (role IN ('editor', 'commenter', 'viewer')),
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (base_id, user_id),
    FOREIGN KEY (workspace_id, user_id)
        REFERENCES deskdb.memberships (workspace_id, user_id) ON DELETE CASCADE
);

CREATE INDEX base_roles_member_idx ON deskdb.base_roles (workspace_id, user_id);

-- A table hidden from a role. Without a row the role works with the table as
-- its role allows.
CREATE TABLE deskdb.table_access (
    table_id uuid NOT NULL REFERENCES deskdb.tables (id) ON DELETE CASCADE,
    role     text NOT NULL CHECK (role IN ('editor', 'commenter', 'viewer')),
    access   text NOT NULL CHECK (access IN ('hide')),
    PRIMARY KEY (table_id, role)
);

-- A field a role may only read, or may not see. Without a row the role works
-- with the field as its role allows.
CREATE TABLE deskdb.field_access (
    field_id uuid NOT NULL REFERENCES deskdb.fields (id) ON DELETE CASCADE,
    role     text NOT NULL CHECK (role IN ('editor', 'commenter', 'viewer')),
    access   text NOT NULL CHECK (access IN ('read_only', 'hide')),
    PRIMARY KEY (field_id, role)
);
