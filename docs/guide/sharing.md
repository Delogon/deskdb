# Sharing

You share work in three ways: with people who have an account (members), with anyone who has a link (public links), and with programs (see [API tokens](api-tokens.md)).

## Roles

Everyone in a workspace has one of five roles.

| Role | May |
|---|---|
| **Owner** | Everything, including managing other owners. |
| **Admin** | Everything except managing owners. |
| **Editor** | Edit records, fields, tables and views. Import data. |
| **Commenter** | Read everything and comment on records. |
| **Viewer** | Read everything. |

Everyone, even a viewer, can keep personal views, export what they can read, and leave the workspace. Only owners and admins can invite people, change roles, publish links, take snapshots, manage webhooks, see the audit log and delete things permanently. Editors can also manage automations. The full table is in [Permissions](../PERMISSIONS.md#the-matrix).

If your role is read-only in a base, a badge near its name says **Read-only** or **Comment only**.

## Invite people

Open the **Workspace menu** in the header and choose **Members**. Owners and admins see **Invite people**.

**By email.** Enter the **Email address to invite**, choose a **Role** and choose **Invite**. DeskDB sends a mail with a link. Only the person with that address can accept it. It works once, for seven days unless your administrator chose another time. This needs e-mail to be set up on your server.

**By link.** Choose **Create invitation link**. Choose the role (not owner), how long it is **Valid for**, and how many **Uses** it has, or **No limit**. Copy the link at once. It is shown only one time. Anyone who holds the link can join with the role you chose, until it expires, so send it only to people you trust, and prefer a small number of uses.

People who have no account create one when they accept, even if registration is closed. People who already have an account sign in and join.

Under **Open invitations** you see what is still open. For each one you can **Send again** (it makes a new link and the old one stops working) or **Revoke** it. A used link shows **2 of 5 used**.

## Change roles and remove people

In **Members**, change the role in the list next to a name, or remove a person. The change applies at once, also to their API tokens. A person can **Leave workspace** themselves. The last owner cannot leave. For details see [Invitations](../INVITATIONS.md).

## Narrow what a role may do in one base

Sometimes a whole workspace role is too much. In a base, owners and admins have a **Permissions** button (a shield) next to the base name.

- **Roles in this base**: give a member another role for this base only.
- **Tables and fields**: for each role, set a table or field to **Can edit**, **Read-only** or **Hidden**. A hidden table or field is not there for that role: it does not show in views, search, exports, history or formulas that read it.

Details: [Permissions](../PERMISSIONS.md#granular-permissions).

## Public links

Owners and admins can make a view readable by people without an account.

1. Open the view's menu and choose **Publish public link**.
2. Confirm that a new link replaces an older one.
3. Optionally type a password.
4. Optionally list the web addresses that may embed the view in their page, separated by commas. Leave it empty to forbid embedding.

The link is copied. Anyone with the link sees the view, read-only. It shows what the **Viewer** role sees: hidden fields are left out. Choose **Revoke public link** to close it.

Publishing a form is a little different. See [Forms](forms.md#share-the-form-outside-the-app).

A public link is not secret from the people you send it to. Do not publish what must stay private.

## Two-factor authentication for a workspace

Workspace owners can require two-factor authentication for every member (**Members**, then **Require two-factor authentication**). Members without it must set it up before they can open the workspace. See [Two-factor authentication](../TWO_FACTOR.md).

## Webhooks

Owners and admins can have DeskDB call a web address when records, tables or fields change: **Webhooks** in the **Base actions** menu of the base overview. This is for developers. See [Webhooks](../WEBHOOKS.md).
