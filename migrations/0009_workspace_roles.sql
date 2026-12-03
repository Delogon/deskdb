-- Workspace roles (M3). Until now every member was created as an owner, and
-- the role was not enforced. Every existing member keeps full control by
-- becoming an owner; from here on the role is one of five and is checked.
UPDATE deskdb.memberships SET role = 'owner' WHERE role <> 'owner';

ALTER TABLE deskdb.memberships
    ADD CONSTRAINT memberships_role_check
    CHECK (role IN ('owner', 'admin', 'editor', 'commenter', 'viewer'));
