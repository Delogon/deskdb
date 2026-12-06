-- M6 review OA4 (docs/OAUTH.md): a pending authorization request is bound
-- to the browser that started it. /oauth/authorize sets a short-lived
-- HttpOnly cookie holding a random secret; its hash is stored with the
-- request, and the consent API finds the request only with that cookie, so
-- a request id seen in a log is of no use on its own. Requests live ten
-- minutes and were made without the cookie: they are dropped.
DELETE FROM deskdb.oauth_requests;
ALTER TABLE deskdb.oauth_requests ADD COLUMN browser_hash bytea NOT NULL;
