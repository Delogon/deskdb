# Two-factor authentication

Status: milestone M3, issue #48. Companion to [`SSO.md`](SSO.md),
[`PERMISSIONS.md`](PERMISSIONS.md) and [`API.md`](API.md).

An account may add a **second factor** to the way it signs in: an
authenticator app (TOTP), one or more **passkeys**, and the **recovery codes**
that come with the first of them. A passkey can also sign in on its own.

## 1. Factors

| Factor | What the server keeps | Notes |
| --- | --- | --- |
| Authenticator app | The 160-bit secret, encrypted by the secrets store (`internal/secrets`, context `totp:<user id>`), and the last time step used | RFC 6238: SHA-1, six digits, 30-second steps. One step of clock skew either way is accepted. A code, or any earlier one, is never accepted twice. Needs `DESKDB_SECRET_KEY`; without it the app is not offered. |
| Passkeys | Credential id, public key and sign counter (`user_passkeys`) | Up to 20 per account, each named. WebAuthn with no attestation; the relying party is the host of `DESKDB_PUBLIC_ORIGIN`. A passkey whose counter goes backwards is refused as a likely clone. |
| Recovery codes | Ten codes, SHA-256 hashed with the user id | 80 bits each, shown once as `xxxx-xxxx-xxxx-xxxx`. Each works once, as a second factor only. Issued with the first factor, replaced on request, deleted with the last factor. |

Setting up the authenticator app is two steps: `POST /auth/two-factor/totp`
answers the secret with an `otpauth://` URI and a QR code (an SVG data URL
drawn on the server), and `POST /auth/two-factor/totp/confirm` turns it on
once a code from the app matches.

## 2. Signing in

Every first factor asks for the second one when the account has any:

1. The password (`POST /auth/sign-in`), single sign-on (the callback) or the
   trusted proxy (`POST /auth/proxy/sign-in`) succeeds.
2. Instead of a session the server answers `status: second_factor_required`
   with the methods the account has (`totp`, `passkey`, `recovery_code`).
   It keeps a **pending sign-in** for ten minutes, bound to the browser by
   the `HttpOnly` cookie `deskdb_mfa`. Single sign-on redirects to
   `/sign-in?step=second-factor`.
3. `POST /auth/sign-in/second-factor` finishes it with a `code`, a
   `recoveryCode` or a `passkey` (after
   `POST /auth/sign-in/second-factor/passkey` for the WebAuthn options).

Wrong answers are counted: five end the pending sign-in, and the second-factor
answers of one account share a rate limit (the sign-in limit per minute), so
starting new sign-ins does not buy more guesses. Each wrong answer is audited.

**Passkey alone.** `POST /auth/passkey/options` and `POST /auth/passkey/sign-in`
sign in with a discoverable passkey and no password. The passkey must verify
the person (PIN or biometrics), so it counts as two factors.

**Invitations.** An account opened through an invitation is new and has no
second factor, so its password (or provider) signs it in. An existing account
that signs in at a provider to accept an invitation gives its second factor
first; the invitation is not accepted on the way, and the web app returns to
it once the sign-in is complete.

A provider's own multi-factor authentication is not trusted (its `amr` claim
is not read): an account with a second factor gives it here too.

## 3. Sessions and recent sign-in

A session records how it was made: `auth_methods` (such as `password+totp`,
`sso:github`, `passkey`), `two_factor`, and `authenticated_at`. `GET
/auth/session` shows them under `security`.

**Sensitive actions** need a sign-in within the last 15 minutes: creating an
API token, adding or removing a factor, replacing recovery codes, linking or unlinking a sign-in identity, and changing a workspace's security settings.
Otherwise the server answers 403 with problem type
`urn:deskdb:problem:reauthentication-required`; the web app asks for the
password, an authenticator code or a passkey (`POST /auth/reauthenticate`)
and retries. Recovery codes do not count for this. When the account has a
second factor, the password alone does not confirm: a code or a passkey is
needed (422 otherwise), so a stolen password cannot be used to change the
account's factors.

Adding a factor marks the current session as two-factor. Adding the account's
first second factor ends every other session of the account. Removing the last
one marks every session and API token of the account as one-factor and
deletes the recovery codes; it is refused (409) while a workspace the person
belongs to requires two-factor authentication.

**API tokens** inherit `two_factor` from the session that created them.

### Instance admins (M5-S11)

An instance admin must have a second factor, whatever a workspace requires. An
admin without one gets a session that can reach only `GET /auth/session`, the
enrolment endpoints (`/auth/two-factor/...`, `/auth/passkeys`,
`/auth/reauthenticate`), the sign-in routes and `POST /auth/sign-out`; all
other routes answer 403 with the problem type
`urn:deskdb:problem:second-factor-enrolment-required`, and
`security.enrolmentRequired` in the session says so. The first-run setup
enrols the factor before it shows the recovery kit. `deskdb admin reset-2fa
<email>` is the way back when every factor and recovery code is lost
([ADMIN.md](ADMIN.md#sign-in-security-m5-s11)). Admin sessions also end after
12 idle hours, and changing backup targets, showing the kit, granting or
revoking admin and resetting factors need a recent sign-in.

## 4. Requiring two-factor authentication in a workspace

An owner turns it on with `PUT /workspaces/{id}/security`
(`security.manage`, owners only). The owner must be signed in with two
factors to turn it on, and a recent sign-in. Tokens cannot change it. Role
changes and member removal are held to the requirement too.

While it is on, every request in the workspace from a session or token
without `two_factor` is refused with 403 and problem type
`urn:deskdb:problem:two-factor-required`. The check sits in
`authz.Require`, after the membership is found, so a non-member still gets
404. The workspace stays listed, with `requireTwoFactor: true`, and the web
app shows a banner that opens the account dialog to set up a factor. Realtime
subscriptions are checked the same way when they are made; connections that
are already open are re-checked separately.

## 5. Audit

| Action | When | Details |
| --- | --- | --- |
| `auth.sign_in` | the first factor was right and the second is asked for | `result: second_factor_required` |
| `auth.sign_in_failed` | a wrong second factor | `reason: mfa_invalid`, the factor tried as `method`, and the cause as `detail` (`invalid_code`, `invalid_recovery_code`, `invalid_passkey`, `passkey_clone_warning`, …); `reason: rate_limited` when the account's limit is spent |
| `auth.factor_add` | a factor is added | `kind` (`totp`, `passkey`), `recoveryCodesIssued` |
| `auth.factor_remove` | a factor is removed | `kind`, `lastFactor` |
| `auth.recovery_codes_replace` | new recovery codes | |
| `auth.reauthenticate` | a confirmation succeeds or fails | `method`, `result`, and for a refusal the `reason` |
| `workspace.security_update` | an owner saves the requirement | `requireTwoFactor`, `changed` |

## 6. Endpoints

| Endpoint | Session | Purpose |
| --- | --- | --- |
| `GET /auth/sign-in/second-factor` | pending | The methods of the pending sign-in |
| `POST /auth/sign-in/second-factor` | pending | Finishes it with a code, recovery code or passkey |
| `POST /auth/sign-in/second-factor/passkey` | pending | WebAuthn options for the passkey |
| `POST /auth/passkey/options` | no | WebAuthn options to sign in with a passkey alone |
| `POST /auth/passkey/sign-in` | no | Signs in with the passkey |
| `GET /auth/two-factor` | yes | The caller's factors and recovery codes left |
| `POST /auth/two-factor/totp` | yes, recent | Starts setting up the authenticator app |
| `POST /auth/two-factor/totp/confirm` | yes, recent | Turns it on; answers recovery codes if they are new |
| `DELETE /auth/two-factor/totp` | yes, recent | Removes it |
| `POST /auth/two-factor/recovery-codes` | yes, recent | Replaces the recovery codes |
| `POST /auth/passkeys/options` | yes, recent | WebAuthn options to register a passkey |
| `POST /auth/passkeys` | yes, recent | Registers it |
| `PATCH /auth/passkeys/{id}` | yes | Renames a passkey |
| `DELETE /auth/passkeys/{id}` | yes, recent | Removes a passkey |
| `POST /auth/reauthenticate/options` | yes | WebAuthn options to confirm with a passkey |
| `POST /auth/reauthenticate` | yes | Confirms who the caller is |
| `PUT /workspaces/{id}/security` | yes | Requires two factors in the workspace (`security.manage`) |

The account endpoints act only on the caller's own account and take a session;
an API token gets 403. They are listed as such in the role coverage test.

## 7. For developers

- A new sensitive action calls `requireRecent(actor)` in `internal/auth`
  first.
- `kernel.ForbiddenWithCode(code, message)` gives a 403 whose problem `type`
  is `urn:deskdb:problem:<code>`, for refusals the client acts on.
- A context marked with `authz.WithAuthentication(ctx, twoFactor)` (the auth
  middleware and realtime do this) is subject to the workspace requirement;
  internal jobs carry no mark and are not.
- Realtime holds open connections to the requirement as well. Turning it on
  re-checks them at once (workspace.changed triggers it): a session
  connection without two-factor is closed, and a token feed made without it
  is unsubscribed (`revoked`). `refreshFeeds` checks each connection with its
  own mark, not one answer per user and table.
- The notification inbox (`GET /notifications`) shows entries of a
  workspace that requires two-factor without content to a session without
  it (`available: false`), and `twoFactorHidden` says how many there are so
  the app can point to setting up a factor. E-mail digests are out of band
  and are not held to the requirement.
