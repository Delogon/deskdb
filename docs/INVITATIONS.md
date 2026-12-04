# Invitations

Status: milestone M3, issue #46. Owners and admins add people to a workspace without opening
registration. The code is `internal/invites`; the table is `deskdb.invitations` (migration
`0015_invitations.sql`).

## Two kinds

| | Email invitation | Invitation link |
|---|---|---|
| Made by | `POST /workspaces/{id}/invitations` `{email, role, language?}` | `POST /workspaces/{id}/invitation-links` `{role, expiresInDays?, maxUses?}` |
| Delivered | An email, sent through the job queue (`mail.send`, template `invitation`) | The URL in the answer, shown only once |
| Who may accept | Only the account with the invited address, once | Anyone holding it, until it expires, is revoked or reaches `maxUses` |
| Roles | Any; only an owner may invite an owner | Admin, editor, commenter or viewer, never owner |
| Expires | After `DESKDB_INVITATION_TTL` (default `168h`, between `1h` and `2160h`) | After `expiresInDays` (1 to 90), or `DESKDB_INVITATION_TTL` |

Both need `members.manage` (owners and admins). The link of an invitation is
`<public origin>/invite#<token>`: the token sits after the `#`, which browsers never send to a
server, so it does not reach access logs. The API takes tokens in request bodies only.

**Tokens** are 32 random bytes (`inv_…`). Only their SHA-256 hash is stored.

## Managing

- `GET /workspaces/{id}/invitations` lists the invitations that were neither accepted nor
  revoked, newest first, with `status` `pending`, `expired`, or `used` (a link at its limit).
  The members dialog shows them under *Open invitations*.
- `POST …/invitations/{id}/resend` sends an email invitation again with a **new** token and a new
  expiry; the earlier email stops working. At most once a minute. The member who resends it
  becomes its maker (see below).
- `DELETE …/invitations/{id}` revokes an email invitation or a link at once.
- Inviting an address that already has an open invitation is a 409 ("Resend it instead"), unless
  that invitation expired: then the new one replaces it. Inviting a member is a 409.
- An admin can neither resend nor revoke an invitation that makes an owner.

## Accepting

| Who | How |
|---|---|
| Signed in | `POST /invitations/accept {token}` (a session, not an API token). A member already in the workspace keeps their role; an email invitation is still marked accepted, a link counts no use. |
| New, email invitation | `POST /invitations/register {token, name, password}` opens the account and signs it in. It works while registration is closed: the token in the email shows that the person controls the address. If the address already has an account, it is a 409 and the person signs in instead. |
| New, link | `POST /invitations/request {token, email}` sends an email invitation with the link's role to that address, which then continues as above. The answer is 202 whether or not the address has an account or is already a member, so a link does not reveal who uses the server. Every address it sends to counts as one use of the link. If the address already has an open email invitation, the request changes nothing: a link never resends, revives or re-attributes someone else's invitation. |
| Through single sign-on | `POST /invitations/sso/{provider} {token}` answers with the provider's URL and sets the sign-in state cookie. On the way back the identity signs in as usual and accepts the invitation; with registration closed, a verified email matching an email invitation, or any verified identity for a link, may open an account (`auth.identity_link` with `proof: invitation`). An existing account is still linked only by the rules in [`SSO.md`](SSO.md). The browser lands on `/?joined=<workspace>`, or on `/?invitationError=<code>` when the sign-in worked but the invitation did not (`invitation_invalid`, `invitation_email`, `invitation_expired`). |

`POST /invitations/preview {token}` tells the page what an invitation is for: workspace, inviter,
role, the invited address, whether it expired and whether the address has an account.

The public endpoints (`preview`, `register`, `request`, `sso`) are rate limited per client
address like sign-in.

### Refusals

| Case | Answer |
|---|---|
| Unknown, used, revoked or replaced token; a link at its limit | 404, the same for each |
| Expired | 409 "This invitation has expired" |
| An email invitation accepted by another account | 403 |
| The invitation's maker may no longer give its role | 404 |

The last rule closes role escalation through old invitations: an invitation is worth no more than
its maker may still give. When the member who made it is removed, loses `members.manage`, or is no
longer an owner while the invitation makes owners, it stops working. An owner or admin who resends
an email invitation vouches for it again.

## Audit log

Every event is written in the transaction that makes the change, to `deskdb.audit_events`, with
`object_type` `invitation` and the invitation's id:

| Action | When | Details |
|---|---|---|
| `invitation.create` | An email invitation or a link is made | `kind`, `role`; `email`, or `maxUses` and `expiresAt` |
| `invitation.request` | A link sends an email invitation | `kind`, `email`, `role`, `link` (the link's id); no actor |
| `invitation.resend` | An email invitation is sent again (by a member, or through a link) | `kind`, `email`, `role` |
| `invitation.revoke` | An invitation or a link is revoked | `kind`, `role`; `email` or `uses` |
| `invitation.accept` | Someone joins through an invitation | `kind`, `role`, `email` for an email invitation, `alreadyMember` when they were in already |
| `auth.sign_up` | An account is opened through an email invitation | `method: invitation`, `email` |

## Cleanup

The daily job `invitations.cleanup` deletes invitations that were revoked, accepted or expired
more than 30 days ago.
