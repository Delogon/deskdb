-- Operations (M4, #86): the SMTP password that the admin panel's e-mail
-- section stores. The other e-mail settings are plain instance settings
-- (deskdb.instance_settings); the password is sealed with the instance's
-- secret key (internal/secrets) and never leaves the server. At most one row.
CREATE TABLE deskdb.smtp_secret (
    singleton  boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    password   bytea NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    updated_by uuid REFERENCES deskdb.users (id) ON DELETE SET NULL
);
