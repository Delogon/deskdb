-- Languages (M4, #90): the language a person chose in the web app. The server
-- uses it for the e-mails it sends them (alerts, digests, invitations to an
-- existing account). The empty string means "no choice yet"; such mail goes
-- out in the default language. Kept to a language tag such as "de" or "pt-BR".
ALTER TABLE deskdb.users
    ADD COLUMN locale text NOT NULL DEFAULT ''
    CONSTRAINT users_locale_format CHECK (locale ~ '^([a-z]{2,3}(-[A-Za-z0-9]{2,8})?)?$');
