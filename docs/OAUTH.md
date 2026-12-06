# OAuth: connecting AI apps without copying a token

DeskDB can act as an OAuth 2.1 authorization server for its MCP endpoint (see [MCP.md](MCP.md)).
An AI app such as an assistant in a browser or a command-line agent then connects the way the MCP
authorization specification (revision 2026-07-28) describes: the person is sent to DeskDB, signs in,
picks what the app may reach, and the app receives short-lived tokens. Nobody copies an API token by
hand, and the person can end the connection at any time.

OAuth tokens work on `/mcp` only. The REST API (`/api/v1`) does not accept them; it is for personal
API tokens and the web app.

## Turn it on

OAuth is off by default. While it is off, every endpoint below answers 404 and `/mcp` answers a
missing token with a plain `WWW-Authenticate: Bearer`.

It can be turned on only when:

- `DESKDB_PUBLIC_ORIGIN` is an `https://` address. It is the issuer, and the address apps are sent
  back to must not be readable on the way.
- MCP is on (`mcp.enabled`).

Then an instance admin sets `oauth.enabled` in **Admin > AI and agents**, or with
`PATCH /api/v1/admin/settings` and the body `{"values": {"oauth.enabled": true}}`.

Switching it off ends every connection at the next sweep (within five minutes) and refuses every
OAuth token at once.

## Endpoints

| Path | Method | What it does |
|---|---|---|
| `/.well-known/oauth-protected-resource/mcp` (also at `/.well-known/oauth-protected-resource`) | GET | Protected resource metadata of `/mcp` (RFC 9728). A 401 from `/mcp` names it in `WWW-Authenticate: Bearer resource_metadata="..."`. |
| `/.well-known/oauth-authorization-server` | GET | Authorization server metadata (RFC 8414). |
| `/oauth/register` | POST | Dynamic client registration (RFC 7591), for apps without a client metadata document. |
| `/oauth/authorize` | GET | Starts a request and sends the browser to the consent screen `/oauth/consent?request=...`. |
| `/oauth/token` | POST | Exchanges a code, or a refresh token, for tokens. |
| `/oauth/revoke` | POST | Token revocation (RFC 7009). |

The consent screen is part of the web app. It reads and answers the request through
`/api/v1/oauth/requests/{requestId}` (and `/approve`, `/deny`), with the person's session.

A request belongs to the browser that started it: `/oauth/authorize` sets the cookie
`__Host-deskdb_oauth` (HttpOnly, Secure, SameSite=Lax, 10 minutes) holding a random secret whose hash
is stored with the request, and these three endpoints answer 404 without it. A request id that turns
up in a proxy's log of the consent address therefore lets nobody else, signed in or not, read,
approve or deny the request. DeskDB's own access log writes the route pattern
(`/api/v1/oauth/requests/{requestId}`), never the id. The person's
connected apps are at `/api/v1/oauth/connections`, the instance's apps for admins at
`/api/v1/admin/oauth/clients`.

## What is implemented, and why

- **Authorization code with PKCE, S256 only.** No implicit grant, no password grant, no `plain`
  challenge. Every client is public: there are no client secrets, and a request that sends one, or an
  `Authorization` header, is refused.
- **Client ID metadata documents first.** The client id is an `https://` URL; DeskDB fetches the JSON
  document there from public addresses only (never a private, loopback or link-local address, and
  never this instance itself), with no redirects, at most 5 KiB, within 5 seconds, and caches it for
  5 minutes to 24 hours. The document's `client_id` must be its own URL. The document's host is the
  one thing DeskDB checks about the app, so the consent screen, the person's connected apps and the
  admin's list of apps show it next to the name ("Identified by ..."), and the app's home page only when
  it is on that host. Anyone can publish a document that calls its app "Claude"; the host tells them
  apart.
- **Dynamic registration as the fallback.** Bounded body, rate-limited, at most 500 stored clients
  that registered themselves and, separately, 500 identified by a metadata document (blocked clients
  do not count), so a flood of one kind does not stop the other. A client that never connects is
  deleted after an hour, one that did after a day without use. Such an app has only the name it
  gave itself: the consent screen says "An app that calls itself ..." and that it registered itself.
- **Redirect URIs** must be `https://`, or `http://` to a loopback address (`localhost`, `127.0.0.1`,
  `[::1]`) for apps that run on the person's computer. A redirect URI must match a registered one
  exactly; only on loopback may the port differ (RFC 8252). An unknown client or an unregistered
  redirect URI is answered with an error page, never with a redirect. Every redirect carries `iss`
  (RFC 9207) and `state`.
- **Audience binding.** `resource` (RFC 8707) is required and must be this instance's `/mcp`. The token
  is stored with it; `/mcp` refuses a token issued for another resource.
- **What the app gets is what the person approved**: workspaces and capabilities (`read`, `records`,
  `schema`, `delete`, `personal`), never `manage`, never more than the scopes the app asked for, and
  never more than the person has. Approving needs a recent sign-in, as making a token does. The grant
  narrows like any token's when the person loses access.
- **Opaque tokens.** Access tokens (`dso_...`) and refresh tokens (`dsr_...`) are random and stored as
  hashes; there are no JWTs. An access token is an `api_tokens` row of kind `oauth`, so it shows in the
  person's token list and is checked like a personal token.

## Lifetimes

| What | Lifetime |
|---|---|
| A started authorization request | 10 minutes |
| Authorization code | 60 seconds, single use |
| Access token | 1 hour (less near the end of the connection) |
| Refresh token | 30 days, rotated on every use |
| Connection | 1 to 365 days, as the person chose on the consent screen |

A code used twice ends the connection it created. A refresh token used twice (an old one coming back)
ends the whole connection: a stolen token and the real app cannot both keep working.

## How access ends

- The person disconnects the app in their settings (connected apps), or revokes its token in the token
  list.
- An admin removes an app ("Remove and block"): its connections end and it cannot connect again. What
  that stops depends on how the app identified itself. An app with a metadata document is blocked by
  its document address; the same software at another address is a new app. An app that registered
  itself is blocked by its client id, and a new registration with exactly the same set of redirect
  URIs is refused; it can still register again with other redirect URIs, and then shows up as a new
  app. To keep every app out, switch `oauth.enabled` off.
- The app revokes its own token at `/oauth/revoke`.
- The person's account is disabled, or they are removed from a workspace the grant names.
- The connection reaches its end date, or `oauth.enabled` is switched off.

Each ending is recorded in the audit log (`oauth.connection_revoke`, see [AUDIT.md](AUDIT.md)).

## Limits

Per client address: authorize 30 a minute, registration 10 a minute, token 120 a minute. An IPv6
address counts by its /64 network. Answers are
within the time limits that clients document (seconds, not tens of seconds); fetching a metadata
document is the slowest step, and is cut off after 5 seconds. At most four documents are fetched at
once, and at most one per host, so a slow host makes only its own apps wait. A fetch that failed is
answered from memory for 60 seconds without fetching again.
