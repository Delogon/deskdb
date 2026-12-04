# Single sign-on

Status: M3, issue #45. Companion to [`ARCHITECTURE.md`](ARCHITECTURE.md) §5.6 and
[`PERMISSIONS.md`](PERMISSIONS.md).

People can sign in through an identity provider as well as, or instead of, a password:
any OpenID Connect provider, Google, Microsoft, GitHub, or a trusted reverse proxy such as
Authelia, Authentik or oauth2-proxy. Every provider is a registry entry that stays off until
its settings are present. Signing in only proves who someone is: what they may do is still
decided by their workspace roles.

## 1. Providers

Register DeskDB with the provider as a web application. The redirect URI is

```
${DESKDB_PUBLIC_ORIGIN}/api/v1/auth/sso/<provider>/callback
```

where `<provider>` is `oidc`, `google`, `microsoft` or `github`.

| Provider | Settings | Notes |
| --- | --- | --- |
| Any OpenID Connect | `DESKDB_OIDC_ISSUER`, `DESKDB_OIDC_CLIENT_ID`, `DESKDB_OIDC_CLIENT_SECRET`; optional `DESKDB_OIDC_SCOPES` (default `openid email profile`) and `DESKDB_OIDC_NAME` (the button, default "Single sign-on") | Keycloak, Authentik, Zitadel, Okta, Auth0 and others. The issuer is discovered at first use. |
| Google | `DESKDB_GOOGLE_CLIENT_ID`, `DESKDB_GOOGLE_CLIENT_SECRET` | |
| Microsoft | `DESKDB_MICROSOFT_CLIENT_ID`, `DESKDB_MICROSOFT_CLIENT_SECRET`; optional `DESKDB_MICROSOFT_TENANT` (a tenant ID, or `organizations` (default), `consumers` or `common`) | Add the optional ID token claims `email` and `xms_edov` in the app registration: Entra ID sends no `email_verified`, and `xms_edov` is how it says the tenant verified the domain. `DESKDB_MICROSOFT_AUTHORITY` points at a sovereign cloud. |
| GitHub | `DESKDB_GITHUB_CLIENT_ID`, `DESKDB_GITHUB_CLIENT_SECRET`; optional `DESKDB_GITHUB_URL` for GitHub Enterprise Server | An OAuth app or a GitHub App with the "Email addresses" read permission. |

Issuers must be `https` outside development. A client ID without its secret, or the
reverse, stops the server at start with a message, as any other invalid setting does.

### What is checked

- **OpenID Connect:** authorization code flow with PKCE (S256), a `state` that is random,
  single-use, valid for ten minutes, stored only as a hash and bound to the browser by a
  cookie, and a `nonce` the ID token must carry. The ID token must be signed by the issuer's
  published keys, addressed to this client ID, unexpired, and from the configured issuer.
  For Microsoft's shared tenants, the issuer must be the one of the tenant in the token's
  `tid`, and `organizations` refuses personal accounts while `consumers` refuses work ones.
- **GitHub:** GitHub issues no ID token, so there is no nonce. The code is exchanged with
  PKCE and the state as above; the identity is GitHub's numeric user id, read from its API,
  and the email is the primary address only if GitHub marks it verified.
- **A verified email is required** of every identity. An identity without one is refused,
  whatever else is true.

A callback that comes back with a used, expired or unknown state, a state of another
provider, or without the matching browser cookie is refused, so a callback URL cannot be
replayed and a sign-in started in one browser cannot be finished in another.

## 2. From identity to account

An identity is its issuer and subject (the provider's `iss` and `sub`, GitHub's address and
user id, or the proxy's user name). It reaches an account by these rules, in order:

1. **Already linked:** the identity signs in the account it is linked to.
2. **Linked while signed in:** a signed-in person links a provider from account settings.
   The session is the proof of the account; the person must still be signed in, in the
   same browser, when the provider sends them back.
3. **By verified email, when allowed:** with `DESKDB_SSO_LINK_BY_EMAIL=true`, an identity
   whose verified email equals an account's email links itself to that account at its first
   sign-in. It is off by default: anyone who controls an address at a configured provider
   could otherwise reach the account with that address. Turn it on only for providers whose
   email you trust as much as a password. The trusted proxy always links by email (§3).
   Only an account whose address was itself proved is linked to: setup, invitations,
   providers and a confirmed sign-up (the sign-up link mailed to the address) all prove it;
   an account whose address was never proved answers `link_required`, and the person links
   the provider from inside it. Password sign-up creates an account only after that
   confirmation, so an unconfirmed sign-up for someone else's address cannot be linked to
   when that person arrives through a provider or the proxy.
4. **Registration for allowed domains:** registration is closed by default. With
   `DESKDB_SSO_ALLOWED_DOMAINS=example.org,example.com`, a verified email in one of the
   domains that matches no account creates one, without a password and without workspaces.
   It never creates the first account; that is still made by `deskdb setup`.
5. **Through an invitation:** a sign-in started from an invitation
   (`POST /invitations/sso/{provider}`) may open an account while registration is closed, for
   a verified email that matches an email invitation, or any verified identity for a link,
   and joins the workspace. See [`INVITATIONS.md`](INVITATIONS.md).

Anything else is refused, and the sign-in page says why: an existing account that needs a
link (`link_required`), closed registration (`registration_closed`), an invitation that does not admit the identity
(`invitation_invalid`), an unverified email
(`unverified_email`), an identity linked to someone else (`identity_in_use`), a disabled
account, or a failed exchange with the provider.

An account without a password cannot sign in with one. The password check still runs
against a dummy hash, so it takes as long as for any other account.

### Unlinking

Account settings list the password (set or not) and every linked identity. An identity can be
unlinked while another way to sign in remains: a password, or another identity whose provider
is still configured. The last one cannot be removed (409). Listing, linking and
unlinking identities take a session (not an API token), and linking and unlinking
need a sign-in within the last 15 minutes.

## 3. Trusted reverse proxy

| Setting | Default |
| --- | --- |
| `DESKDB_PROXY_AUTH_NETWORKS` | off. IP addresses or CIDR ranges the proxy connects from. |
| `DESKDB_PROXY_AUTH_USER_HEADER` | `Remote-User` |
| `DESKDB_PROXY_AUTH_EMAIL_HEADER` | `Remote-Email` |
| `DESKDB_PROXY_AUTH_NAME_HEADER` | `Remote-Name` |

The headers are read only when the **direct peer** of the connection is in
`DESKDB_PROXY_AUTH_NETWORKS`. `X-Forwarded-For` plays no part, and the setting is separate
from `DESKDB_TRUSTED_PROXIES`, which only decides which client address is logged and rate
limited. From any other address the headers are dropped before a handler sees them. The proxy
must remove these headers from the requests it forwards, as Authelia, Authentik and
oauth2-proxy do.

When the web app finds no session and the request came through the proxy with a user, it
calls `POST /api/v1/auth/proxy/sign-in` and the person is signed in without a form. The
identity is the proxy's user name. The proxy has already authenticated the person, so its
email counts as verified and links to the account with the same email at first use; with
an allowed domain it may also create the account.

As with the other ways in, an account with a second factor gives it after the proxy sign-in:
the answer is `second_factor_required` instead of a session (see [`TWO_FACTOR.md`](TWO_FACTOR.md)).

While the proxy names a user, a session in the browser counts only if it belongs to that user.
When someone else signs in at the proxy, the old session is no longer used.

## 4. Second factor

When the account has a second factor (an authenticator app or a passkey), a sign-in at a
provider does not end with a session: the callback keeps a pending sign-in and redirects to
`/sign-in?step=second-factor`, where the person gives the second factor. The provider's own
multi-factor authentication is not trusted for this. Details in [`TWO_FACTOR.md`](TWO_FACTOR.md).

## 5. Audit

| Action | When | Details |
| --- | --- | --- |
| `auth.sign_in` | every sign-in, successful or refused | `method` (`password`, `sso:<provider>`, `proxy`, `passkey`; refusals of the proxy are audited with method `proxy`), `result` (`success`, or `second_factor_required`). Refusals are `auth.sign_in_failed`, with the `reason` and email; see [`AUDIT.md`](AUDIT.md) |
| `auth.identity_link` | an identity is linked | `provider`, `email`, `proof`: `signed_in`, `verified_email`, `registration` or `invitation` |
| `auth.identity_unlink` | an identity is unlinked | `provider`, `email` |
| `auth.sign_up` | an account is created by single sign-on | `method`, `email` |

## 6. Endpoints

| Endpoint | Session | Purpose |
| --- | --- | --- |
| `GET /auth/providers` | no | The configured providers, and whether this request came through the proxy with a user |
| `GET /auth/sso/{provider}/start` | no | Redirects to the provider |
| `GET /auth/sso/{provider}/callback` | no | Finishes sign-in or linking and redirects into the app |
| `POST /auth/proxy/sign-in` | no | Signs in as the person the proxy names |
| `GET /auth/identities` | yes | The caller's password state, linked identities and the providers they may link |
| `POST /auth/identities/{provider}` | yes | Starts linking; answers with the provider URL to send the browser to |
| `DELETE /auth/identities/{id}` | yes | Unlinks an identity of the caller |

None of these act in a workspace, so none checks a workspace role; the signed-in ones act
only on the caller's own account. They are listed as such in the role coverage test.

## Outbound requests

Discovery, keys, token and user-info requests go straight to the provider with
a 10-second time limit, not through the outbound guard that webhooks and
automations use. Providers are configured by the operator and often run on the
local network (Authelia, Authentik, Keycloak), where the guard would refuse
them. Only configure providers you trust: their discovery document decides
which URLs the server fetches.

