# What is protected

This page says, in three lists, what DeskDB protects without being asked, what it protects only after you take one step, and what nobody can protect yet. It describes the all-in-one image and the shipped compose file, the two setups DeskDB controls. With a binary install or an external PostgreSQL some of the first list moves to the second; each item says so. Every statement here is held by a test or a scorecard row, named in [SECURITY.md](../SECURITY.md) and [ARCHITECTURE.md](../ARCHITECTURE.md#6-security-baseline). The step-by-step lists are the [security checklist](security-checklist.md) and the [backup checklist](backup-checklist.md).

## 1. What DeskDB does by default

**Secrets and keys**

- It makes the **secret key** at the first start when you give none (`DESKDB_DATA_DIR/secret.key`, mode 0600; `/data/secret.key` in the all-in-one image). Webhook secrets, authenticator-app seeds, mail and backup credentials are stored sealed with it (XChaCha20-Poly1305).
- It makes a **recovery key** and the **recovery kit** that holds it, and does not finish the first-run setup until you have saved the kit (see step 1 of the next list).
- It makes a **signing key pair** (Ed25519 and ML-DSA-65) for backups and the audit log; the private halves are sealed with the secret key.

**Backups**

- A **nightly backup** runs with no setup, **encrypted** with the recovery key, kept as the newest 7 plus one per day for 7 days and one per week for 4 weeks.
- Every backup is **read back** from each target after it is written: checksums, every encryption tag and the dump's table of contents. A bad copy raises a critical alert.
- Every Sunday a **restore drill** restores the newest backup into a scratch database and compares row counts. It also runs `pg_amcheck` (index and heap corruption) where it can, which the shipped compose file and all-in-one image **cannot**: the app image has no `pg_amcheck`, and the database role may not install the `amcheck` extension. There the step is skipped and the drill's detail says `amcheck_status = skipped`; the row counts and the restore itself are still checked. The whole drill is skipped, with the reason shown, when the database role may not create databases or the disk is too full.
- Every archive carries a **hybrid signature** (Ed25519 and ML-DSA-65); both must verify.
- **Attachment files** are checksummed on upload and re-read nightly (a sample) and monthly (all of them); a missing or changed file raises a critical alert.
- With the compose file and the all-in-one image PostgreSQL archives its write-ahead log and the app ships it, encrypted, with a weekly base backup: **point-in-time recovery** to within about a minute ([PITR.md](../PITR.md)). Without an off-site target it keeps this on the same server, within a size cap, and the scorecard says that this protects against mistakes, not a lost disk.

**The database**

- Three **least-privilege roles** (`deskdb_owner`, `deskdb_bases`, `deskdb_app`). The server runs as `deskdb_app`, which is not a superuser, cannot read host files or run programs, and cannot change DeskDB's own tables or delete audit rows. The all-in-one image and compose file set this up.
- The server **does not hold the owner role's credentials**. The few jobs that need the owner (the weekly restore drill, audit retention and the signed audit anchor, the collation rebuild) run in a second process, `deskdb maintain`, which has `DESKDB_OWNER_DATABASE_URL`; `deskdb serve` refuses to start with it ([OPERATIONS.md](../OPERATIONS.md#the-maintenance-process)). The scorecard row "The database role has least privilege" warns, and an alert goes out, when no maintenance process runs. What this protects against differs per setup:
  - **Compose:** the two run in separate containers (`deskdb`, `deskdb-maintain`). A flaw that runs code in the server reaches `deskdb_app` only: it cannot change DeskDB's tables, delete audit rows or create databases.
  - **systemd:** two units that share one dynamic user and its state directory. The owner URL is in `/etc/deskdb/maintain.env`, which only root reads, and `deskdb maintain` makes itself non-dumpable, so the server's user cannot read its environment or memory. A flaw that runs code in the server can still stop the maintenance process or plant files in the shared state directory, such as a backup archive for the next drill. The drill restores archives as the runtime role, not as the owner, so a planted archive runs with no more rights than the server already has.
  - **All-in-one image:** the server's environment has no owner URL, which closes leaks of the environment. It does **not** contain a flaw that runs code in the server: the image runs everything as uid 70, PostgreSQL's user, because it starts without any capability (switching users needs one). Such a flaw can read `/data/roles.env` and the cluster in `/data/pg`, and rewrite the socket's `pg_hba.conf`. Use the compose file where that matters.
- In the compose file the **database link uses TLS 1.3 with the post-quantum hybrid group** `X25519MLKEM768` as the only group PostgreSQL accepts, certificates checked (`verify-full`). In the all-in-one image PostgreSQL has no network listener.
- Any database on **another machine is refused** unless `sslmode=verify-full` is set (or you say `DESKDB_DATABASE_INSECURE_TLS=allow`, which the scorecard keeps flagging).
- New clusters use the **built-in `C.UTF-8` collation**, so a library update cannot change the order under an index, and lists sort by an explicit collation of the workspace's sort locale.
- The scorecard checks **data checksums**, checksum failures, collation versions, transaction ID age, abandoned transactions, inactive replication slots, the connection's TLS and the clocks.
- The **disk-full guard** warns when free space falls below 10% or 2 GiB (whichever is smaller), switches the instance to read-only below 5% or 500 MiB (likewise) and keeps a reserve file that an admin can release in an emergency.

**Accounts and the audit log**

- **Instance admins must have a second factor** (authenticator app or passkey) before they can do anything else, their sessions end after 12 idle hours, changing sign-in security settings and granting or revoking admin need a sign-in within the last 15 minutes, and passwords on the common-password list are refused. Registration is closed, there are no default credentials, and the setup token is single-use.
- Every **audit row is chained** to the one before it, so a changed, removed or reordered row is found and named (`deskdb audit verify`, the **Check integrity** button). A daily **anchor** of the chain head is signed (Ed25519 and ML-DSA-65), put in every backup and sent to the alert channels that leave the server.

**Connections that leave the server**

- E-mail needs `starttls` or `tls`, and S3 and WebDAV backup targets need `https`, unless you say otherwise in so many words. SFTP targets are refused unless the server presents the host key you pinned.
- Every outbound TLS connection **offers the hybrid key exchange first**; the admin panel's **Encryption** section shows what each destination negotiated, and "require hybrid" per destination refuses a classical one.
- Webhooks and automations cannot reach private addresses unless you allow the network. DeskDB sends no telemetry.

**Containers and alerts**

- The app container runs as a non-root user with a read-only root filesystem, no Linux capabilities and `no-new-privileges` (compose files); so does the maintenance container. The all-in-one image runs as uid 70, because PostgreSQL does, and so do its server and maintenance process (see the database list above).
- Alerts need no SMTP server: instance admins see a **banner** in the app for failed backups, a failing scorecard, dead jobs, a full disk, a broken PITR chain and an expiring certificate. E-mail, a webhook and a push URL are optional extras.
- `/readyz` checks the database, migrations, jobs and attachment storage.

## 2. What needs one step from you

Each step has a scorecard row (Admin, **Setup scorecard**, or `deskdb doctor`) that stays red or yellow until it is done.

| Step | Why DeskDB cannot do it for you | Where |
|---|---|---|
| **Save the recovery kit** somewhere off the server (a password manager, a printout in a safe), and type its check code. | The server's disk is the first thing that fails, and the keys on it die with it. A kit kept on the same disk is no protection. | Last page of first-run setup; row "Recovery kit saved"; `deskdb kit show`. [Backup checklist](backup-checklist.md#the-recovery-kit). |
| **Add an off-site target** (S3, SFTP or WebDAV), and test a restore from it. | The default target is a directory on the same disk as the data, which a lost disk, a stolen machine or a ransomware infection takes along. | Admin, **Backups**, the target wizard; rows "Off-site copy", "Backups are not on the same disk as the data", "Point-in-time recovery". [BACKUP.md](../BACKUP.md#off-site-targets). |
| **Keep a copy of the audit anchors elsewhere.** | A chain proves nothing against someone who can rewrite the database and every copy kept in it. The anchors in the backups, the webhook and the push URL are the copies. | Set up an alert channel; note a head from `deskdb audit verify`. [AUDIT.md](../AUDIT.md#anchors). |
| **Encrypt the disk of the host** (LUKS, BitLocker, FileVault, or the cloud volume's encryption). | PostgreSQL in the container does not encrypt its files. Without disk encryption, whoever takes the disk or a snapshot of the volume reads the data, except the sealed secrets and encrypted backups. DeskDB cannot see whether the host does it, so no row checks it. | The host or the cloud provider. |
| **Put HTTPS in front of it**, as soon as it is reachable from anything but the machine itself. | DeskDB serves plain HTTP unless you turn HTTPS on. With a public name: a [reverse proxy](reverse-proxy.md) or the built-in `DESKDB_TLS=auto`. **On a LAN without a public name** a public certificate authority will not issue a certificate, so use a proxy with your own CA, or `DESKDB_TLS=file` with a certificate from your own CA that your devices trust ([reverse-proxy.md](reverse-proxy.md#without-a-reverse-proxy)). | Rows "Public address uses HTTPS", "Requests really arrive over HTTPS". |
| **Managed or external PostgreSQL:** create the three roles, connect with `sslmode=verify-full`, check that data checksums are on, and use the provider's point-in-time recovery. | DeskDB does not own the server. It verifies and warns (roles, TLS, checksums, collations, clocks, an unreachable data directory) but cannot change them, and it does not archive WAL there. The hybrid key exchange needs `ssl_groups` on the server and `DESKDB_DATABASE_REQUIRE_HYBRID=on` here. | [INSTALL.md](../INSTALL.md#database-roles); rows "The database role has least privilege", "Database connection is verified", "Data checksums are on". |
| **Honest storage:** keep the data directory on a local disk (not NFS, SMB, FUSE or 9p), and protect the S3 attachment bucket yourself (private, versioned, its own credentials). | A stalled network mount freezes PostgreSQL and loses fsync guarantees. Attachments in S3 are not in the backup archive; only their list is. | Row "Data lives on a local filesystem"; [backup checklist](backup-checklist.md#what-you-need-to-save). |
| **Upgraded installs:** switch the database URL to the least-privilege roles, create the PITR replication role (compose), and add the TLS flags if you changed the `postgres` command. | An existing database volume does not run the init scripts again, and a superuser URL is yours to change. | [UPGRADING.md](../UPGRADING.md). |
| **Read the alerts**: someone looks at the banner, or you add a channel. | With no mail server nobody is told about a failed backup except in the app. | The banner above every page, and the alert channels in Admin. [OPERATIONS.md](../OPERATIONS.md#alerts). |

## 3. What is not possible yet

These need something that does not exist yet outside DeskDB. DeskDB says so in the admin panel instead of claiming it.

- **Post-quantum certificates.** No publicly trusted certificate authority issues them, so the certificate a browser checks is classical. The key exchange of the connection (the hybrid group) is protected; the identity check is not.
- **Post-quantum passkeys.** Passkey authenticators sign with classical algorithms.
- **Post-quantum identity-provider tokens.** OpenID Connect providers sign tokens with classical algorithms, so single sign-on is as strong as the provider's keys.
- **Post-quantum release signatures.** Binaries and images are signed with Sigstore (cosign) and have provenance and an SBOM, but Sigstore has no post-quantum signing yet ([INSTALL.md](../INSTALL.md#verify-what-you-download)). DeskDB's own backup and audit signatures are hybrid.
- **Transparent database encryption in the container.** PostgreSQL has none built in. Protect the files with disk encryption (section 2); sealed secrets and encrypted backups already protect the most sensitive values and the copies that leave the machine.
- **Hybrid key exchange where the other side does not offer it.** The connection falls back to a classical group unless you turn on "require hybrid" for that destination; PostgreSQL outside the compose files offers none until `ssl_groups` names one, and the panel shows which of your other destinations negotiated a classical group.
- **Protection against someone with the database owner role or a superuser.** The audit chain finds changes after the fact, with an anchor kept elsewhere; it does not prevent them.

The wording DeskDB stands behind is **hybrid post-quantum key exchange where the other side supports it, verified in the admin scorecard**. The full table is in [SECURITY.md](../SECURITY.md#post-quantum-status-and-policy).

## 4. Personal data

DeskDB protects personal data only where it is told what is personal. A field, or a whole table, is **flagged**; a field computed from a flagged one is personal too, unless someone marks it "not personal data". The base's **personal data page** lists what is flagged and suggests fields that look personal (an e-mail address, a phone number, a birthday); nothing is flagged without a person's step. The scorecard row "Bases with personal data have it flagged" advises when a base has such fields and nothing flagged.

**What DeskDB does once something is flagged, with no further step**

- Members without the permission **May see personal data**, and API tokens and agents without the capability `personal`, get no personal value: not in lists, records, search, filters, sorting, grouping, history, exports, the trash, realtime updates or published views and forms. A request that needs a hidden field answers as if the field were hidden by a rule. Owners and admins always have the permission; a token also needs the capability, and a token whose owner loses the permission stops getting personal data at once.
- The AI agent endpoint says what it leaves out: `deskdb_describe_base` marks personal fields and how the token gets each (clear, pseudonym, masked or hidden), and the read tools add a hint line, so that an agent does not report a hidden value as missing.
- **Values of personal fields are never sent to the AI provider**, whoever asks, while the workspace's switch "Personal data may be sent to the AI provider" is off, which is the default. Names and types of personal fields are still sent: they are schema.
- Every change of a flag, of a permission, of the AI switch and every export of personal data is an audit event (`personal.*`, `workspace.ai_personal_update`).

**What needs a decision from an owner**

| Decision | Default | What you take on | Where |
|---|---|---|---|
| **Allow personal data for the AI provider** in a workspace. | Off. | Values of flagged fields may then be sent to the provider, only for a person who may see them, and redaction leaves them alone. The dialog names the provider's host and whether it is on your network or a hosted service. **You** are responsible for having a reason to send personal data there: a model on your own network, or a legal basis such as a processing agreement. It switches off by itself, in every workspace, when an admin changes the provider, and the owners are told. | Command palette, "AI in this workspace". [AI.md](../AI.md#personal-data). |
| **Give a token the capability `personal`**, when you connect an agent. | Off, behind "More", offered only to someone who has the permission. | What the model reads reaches its provider's servers. Use it only with a provider you may give this data to. | "Connect an AI agent". The scorecard row "Tokens that may see personal data are in use" advises revoking those idle for 30 days. |

**What is not covered yet**

- A flag protects what DeskDB shows. A person who may see personal data can copy it anywhere; the audit log records exports, not screenshots.
- Redaction is pattern based. It finds e-mail addresses, phone numbers, IBAN-like strings and long digit runs, not names or free text, and it is not a reason to flag less.
