-- Invitations (M3, #46): add people to a workspace without opening
-- registration.
--
-- An invitation is sent to one email address, or is a link anyone holding it
-- may use until it expires, is revoked or runs out of uses. Only a SHA-256
-- hash of its token is stored; the token itself is in the email or the link.
CREATE TABLE deskdb.invitations (
    id            uuid PRIMARY KEY DEFAULT uuidv7(),
    workspace_id  uuid NOT NULL REFERENCES deskdb.workspaces (id) ON DELETE CASCADE,
    kind          text NOT NULL CHECK (kind IN ('email', 'link')),
    -- The invited address, lower-case. Only an email invitation has one, and
    -- only the account with that address may accept it.
    email         text CHECK (email = lower(email)),
    -- A link never makes anyone an owner.
    role          text NOT NULL CHECK (role IN ('owner', 'admin', 'editor', 'commenter', 'viewer')
                                       AND (kind = 'email' OR role <> 'owner')),
    token_hash    bytea NOT NULL UNIQUE,
    expires_at    timestamptz NOT NULL,
    -- A link may be used this many times; NULL means without limit.
    max_uses      integer CHECK (max_uses > 0),
    uses          integer NOT NULL DEFAULT 0 CHECK (uses >= 0),
    -- The email invitation a link handed out to a new person, if any.
    link_id       uuid REFERENCES deskdb.invitations (id) ON DELETE SET NULL,
    created_by    uuid REFERENCES deskdb.users (id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_sent_at  timestamptz,
    accepted_at   timestamptz,
    accepted_by   uuid REFERENCES deskdb.users (id) ON DELETE SET NULL,
    revoked_at    timestamptz,
    revoked_by    uuid REFERENCES deskdb.users (id) ON DELETE SET NULL,
    CHECK ((kind = 'email') = (email IS NOT NULL)),
    CHECK (kind = 'link' OR max_uses IS NULL)
);

CREATE INDEX invitations_workspace_idx ON deskdb.invitations (workspace_id, created_at);

-- At most one open email invitation per address and workspace.
CREATE UNIQUE INDEX invitations_open_email_key ON deskdb.invitations (workspace_id, email)
    WHERE kind = 'email' AND accepted_at IS NULL AND revoked_at IS NULL;

-- A sign-in through a provider that was started to accept an invitation.
ALTER TABLE deskdb.sso_states
    ADD COLUMN invitation_id uuid REFERENCES deskdb.invitations (id) ON DELETE CASCADE;
