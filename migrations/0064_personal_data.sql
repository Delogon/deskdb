-- Personal data (M6, docs/PERMISSIONS.md "Personal data"). A field or a table
-- can be marked as personal data, and a member may or may not see it. Nothing
-- is flagged and nobody but owners and admins has the permission after the
-- upgrade, so an upgraded install behaves exactly as before until someone
-- marks something.

-- The flag of a field. personal_handling says what a member without the
-- permission gets instead: only 'hidden' is in use (the field is left out
-- like a field hidden by a rule); 'masked' and 'pseudonym' are reserved for
-- the reduced forms. not_personal marks a computed field that reads personal
-- data but is not personal itself (an age band), by decision of an owner or
-- admin.
ALTER TABLE deskdb.fields
    ADD COLUMN personal_data     boolean NOT NULL DEFAULT false,
    ADD COLUMN personal_handling text    NOT NULL DEFAULT 'hidden'
        CHECK (personal_handling IN ('hidden', 'masked', 'pseudonym')),
    ADD COLUMN not_personal      boolean NOT NULL DEFAULT false;

-- The flag of a whole table: every field of it, also future ones.
ALTER TABLE deskdb.tables
    ADD COLUMN personal_data boolean NOT NULL DEFAULT false;

-- "May see personal data" per member and workspace. A base role can say
-- otherwise in one base; null follows the workspace. Owners and admins always
-- have the permission, whatever is stored.
ALTER TABLE deskdb.memberships
    ADD COLUMN personal_data boolean NOT NULL DEFAULT false;
-- A base role row may now carry only the personal data setting: its role is
-- then null and the member keeps the workspace role in the base.
ALTER TABLE deskdb.base_roles
    ADD COLUMN personal_data boolean,
    ALTER COLUMN role DROP NOT NULL,
    ADD CONSTRAINT base_roles_not_empty CHECK (role IS NOT NULL OR personal_data IS NOT NULL);

-- Whether the payloads of an automation or a webhook carry personal fields.
-- Off by default; turning it on needs the permission.
ALTER TABLE deskdb.automations
    ADD COLUMN include_personal_data boolean NOT NULL DEFAULT false;
ALTER TABLE deskdb.webhooks
    ADD COLUMN include_personal_data boolean NOT NULL DEFAULT false;
