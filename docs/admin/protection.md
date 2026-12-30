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
  - **What the owner role may do:** it creates databases (the restore drill) and roles (the [PostgreSQL logins](../INSTALL.md#roles-for-postgres-connections)). It has the right to create roles even while that feature is off, because the all-in-one image has no superuser that could give it later. It can manage only the roles it made. `deskdb_app` and the role for read-only SQL cannot create roles; the scorecard fails if they can.
  - **Compose:** the two run in separate containers (`deskdb`, `deskdb-maintain`). A flaw that runs code in the server reaches `deskdb_app` only: it cannot change DeskDB's tables, delete audit rows or create databases.
  - **systemd:** two units that share one dynamic user and its state directory. The owner URL is in `/etc/deskdb/maintain.env`, which only root reads, and `deskdb maintain` makes itself non-dumpable, so the server's user cannot read its environment or memory. A flaw that runs code in the server can still stop the maintenance process or plant files in the shared state directory, such as a backup archive for the next drill. The drill restores archives as the runtime role, not as the owner, so a planted archive runs with no more rights than the server already has.
  - **All-in-one image:** PostgreSQL runs as uid 70, and `deskdb serve` and `deskdb maintain` as uid 65532; the entrypoint starts as root only to prepare `/data` and switch users, and the processes it starts keep no capability. A flaw that runs code in the server cannot read the cluster in `/data/pg` or change the socket's `pg_hba.conf`, and PostgreSQL holds none of DeskDB's secrets. The server's environment has no owner URL, and `deskdb maintain` is non-dumpable, but the two share a user, so such a flaw can still read `/data/roles.env` with the owner's password. Use the compose file where that matters. Started with `--user 70:70` the image runs everything as that one user, which separates nothing.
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

- The app container runs as a non-root user with a read-only root filesystem, no Linux capabilities and `no-new-privileges` (compose files); so does the maintenance container. The all-in-one image starts as root with six capabilities (CHOWN, DAC_OVERRIDE, FOWNER, KILL, SETGID, SETUID) only to prepare its volume and start PostgreSQL as uid 70 and DeskDB as uid 65532, which keep none (see the database list above).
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

**Programs that connect to PostgreSQL** ([POSTGRES.md](../POSTGRES.md), off until an admin turns it on) are limited to their own views or database, but:

- **The owner of an app database can fill it and use the server's CPU and memory.** PostgreSQL has no quota per database. The size limit is advisory: DeskDB measures every five minutes and makes a database that is far above its limit read-only, which its owner can undo for a session.
- **A program that connects can read names in PostgreSQL's catalog:** schemas, tables, columns and the definitions of views, also of other bases. It reads no records of them ([details](../POSTGRES.md#what-a-read-connection-can-still-do)).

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
| **Open a base to SQL with personal data in it**, in the base's SQL settings. | Off. SQL views never hold personal fields unless an owner switches this on. | The views then hold personal values in clear (no mask, no pseudonym), and SQL is offered only to a token with the capability `personal` whose owner has the permission; any other token is told SQL is not offered. What the agent reads reaches its provider. | "SQL for agents" in the base's header. [SQL.md](../SQL.md). |

**What is not covered yet**

- A flag protects what DeskDB shows. A person who may see personal data can copy it anywhere; the audit log records exports, not screenshots.
- Redaction is pattern based. It finds e-mail addresses, phone numbers, IBAN-like strings and long digit runs, not names or free text, and it is not a reason to flag less.

## 5. AI agents and AI features

Two different things send data to an AI, and they work differently. An **agent** (Claude, ChatGPT, a coding assistant, n8n) is a program of yours or a vendor's that connects to DeskDB and asks for data. **DeskDB's own AI features** (describing a filter or a formula in a sentence) call a model provider that an admin set. Both are off until someone turns them on. This section says what each can reach and where the data goes. The people's version is [AI agents](../guide/agents.md), the technical one is [MCP.md](../MCP.md), [OAUTH.md](../OAUTH.md), [SQL.md](../SQL.md) and [AI.md](../AI.md).

### What an agent can reach

- **Nothing, until an admin turns the endpoint on** (**Admin > AI and agents**). While it is off, `/mcp` answers 404. OAuth for hosted apps is a second switch, also off, and it can be turned on only with an `https` public address.
- **Only what its token or connection allows.** A token or an approved app holds a grant: one or more workspaces, optionally only some bases, and capabilities. The agent never has more than the person who owns the grant has now; if that person loses a role, the agent loses it too.

| Capability | An agent that holds it can |
|---|---|
| `read` (always) | List bases, read the structure of a base, read, search and count records, read a record's history, check a filter or formula, and run read-only SQL where a base is open to it (below). |
| `records` | Add and change records and undo its own changes. |
| `delete` | Move records to the trash. They stay there and can be restored. |
| `schema` | Add tables, add and rename fields, write field descriptions, and create, change and trash [pages](../PAGES.md). It cannot change a field's type or remove fields, tables or views, or change who sees a page. |
| `personal` | See fields flagged as personal data in clear, but only if its owner may see them too (section 4). |

- **Every call is checked at the base level again** by the same code the web app uses, as the person who owns the grant: a hidden table, a hidden field and a base outside the grant are as good as absent, in lists, search, filters, counts and history.
- **Changes are marked and can be taken back.** A change made over MCP carries the source `mcp` in a record's history and the token or app in the audit log. A write can be run as a dry run first. The agent can undo its own changes to records and pages, and so can you from the history. Deleting only moves to the trash. New tables and fields that an agent makes are not undone by the undo tool: remove them in the app.
- **SQL is a separate door.** It is off on the instance until an admin gives it a database role and off in every base until a workspace owner opens that base. An agent then reads views of that base, never the stored tables, and never writes. It is not offered at all to a token whose owner is narrowed in the base by table or field rules, because SQL cannot apply them. Personal fields are not in the views unless the owner chose "personal data in SQL" for that base (section 4). Statements are limited in time and rows and every one is in the audit log. What it can still see in PostgreSQL's catalog: the names of tables and fields of **other bases that are open to SQL**, how many tables and columns every base has (their storage names are generated ids), and approximate row counts. Open a base only if that is acceptable ([SQL.md](../SQL.md#what-an-agent-can-still-see)).

### What a page can and cannot do

A [page](../PAGES.md) is data, never code. It grants nothing: each block reads and writes with the rights of the person who looks, so a hidden table or field stays hidden on it. A button that creates or changes a record does so with those rights too.

One thing is different. A button that **runs an automation** starts it as the automation's **owner**, so the person who presses can cause what they could not do themselves. Whoever may see the page and change records of the button's table can press it. Use the button trigger only for steps that any of them may start ([AUTOMATIONS.md](../AUTOMATIONS.md#the-button-trigger)). API tokens and agents cannot press buttons.

Text and links in a page are seen by everybody who sees the page. Check a page that somebody else or an agent wrote before you follow its links.

### What an agent can never do

Over MCP the capability `manage` does not exist, whatever the grant says: no managing of members, sharing or tokens, no instance or workspace settings, no automations, webhooks or secrets, no share links, no restoring snapshots, no purging the trash and no fetching of a file from a URL. These stay with a person in the web app. OAuth tokens work on `/mcp` only and are refused by the REST API.

### What leaves your server, and to whom

- **To the agent's own provider.** Everything an agent reads is sent by the agent's program to the model it uses: a vendor's cloud for claude.ai and ChatGPT, the provider you configured in a local client, or a model on your machine. DeskDB cannot see or limit what happens there. Give an agent only the bases and capabilities whose content you may send to that provider. Personal data in clear reaches it only if the token or app has the capability `personal`, which is never on by default.
- **To DeskDB's AI provider, only by DeskDB's own features.** With no provider set, DeskDB makes no AI request. With one, a feature sends what it shows before its first use: field names and types and the sentence, no record values by default; optionally a few sample values (`ai.nl_samples`, off by default). It sends them when a person uses the feature, as that person, skipping fields they may not see. Redaction of e-mail addresses, phone numbers, IBAN-like strings and long digit runs is on by default; it is pattern based and does not find names. Values of personal fields are not sent unless the workspace allows it (section 4). A usage budget per workspace applies. See [AI.md](../AI.md#what-leaves-the-instance).
- **Nothing else.** DeskDB sends no telemetry. Connecting an agent does not make DeskDB call any vendor; the vendor's cloud calls DeskDB. The one outgoing request OAuth adds is the fetch of an app's client description document from a public address, with the same guard as webhooks (no private or loopback addresses, no redirects, size and time limits).

### The limits of the defences against prompt injection

Records, field descriptions and table names are text that people wrote, and a model that reads them can be talked into acting on them. This is the unsolved problem of the field, and DeskDB reduces it without removing it:

- Record content appears only inside the structured data of a result, never in sentences the server builds. The text of every result starts with a fixed sentence that says what follows is data, and the server's instructions say the same. A test checks that a record saying "ignore previous instructions" comes back only as data. A model can still ignore the sentence.
- The size of what an agent can do is the real defence. Read-only is the default; writing, deleting, schema changes and personal data are separate switches that stay off until a person turns them on; none of the actions under "never" exist for it. An injected instruction can therefore do at most what the grant allows, and a write can be undone.
- Per token there are request limits, a cap on answer size, a time limit per call and an alert (`mcp.token_refused`) when one token is refused unusually often. They slow a confused or hostile agent; they do not tell good requests from bad ones.
- DeskDB does not look inside an agent for secrets it was told, does not know what the agent will do with what it read, and cannot stop an agent that has read data from writing it into another tool it is connected to. Where private data, text from outsiders and a way to send data out meet in one agent, assume the data can leave. Do not give an agent that reads e-mail, web pages or form submissions a grant that can also write, or that reaches data those outsiders must not see.
- Agent evaluation tests run in CI check that the tools work and that a planted instruction in a record is not obeyed by the scripted calls. They do not prove that a model resists injection ([MCP.md](../MCP.md#how-the-tools-are-evaluated)).

### Hosted apps (OAuth)

- The app gets what the person approved on the consent screen: bases, capabilities (never `manage`) and a duration from 1 to 365 days, never more than the person has. DeskDB shows the name an app calls itself and the address it returns to, and cannot check who is behind either; a person must look at the address.
- Access tokens last an hour and refresh tokens 30 days, rotated on every use. A code or a refresh token used twice ends the connection. A person, an admin, the app itself or switching OAuth off ends a connection, and each ending is in the audit log.
- Setting up a public address brings its own exposure: [A public HTTPS address](public-address.md).

### Scorecard rows

The setup scorecard (Admin) checks: the agent endpoint is reached over HTTPS, it is in use (an idle one is advised off), no token with `manage` is used through it, tokens that change tables or delete are in use, tokens that may see personal data are in use, the SQL role can only read the SQL views, and bases open to SQL are read with SQL. A row that is green says the setting is as DeskDB expects; none of them can say what an agent will do.

## 6. Time series, summaries and search by meaning

M7 added tables that hold millions of readings and a search that sends text to an AI provider. This section says what that changes for protection. It is about what DeskDB does and where the data goes; the people's version is in [Retention and summary tables](../guide/retention-and-summaries.md), [Search by meaning](../guide/search-by-meaning.md) and [What DeskDB does by itself](../guide/automatic.md).

### Retention deletes for good

- **Removed readings are gone.** Retention drops whole partitions of a time series table. The readings do not go to the trash, history cannot bring them back, and undo does not know them. They stay in **backups, snapshots, point-in-time recovery** and the write-ahead log until those expire, so a reading that must be erased everywhere (a deletion request about personal data, for example) is also in every copy taken before the run. Plan how long backups are kept with that in mind ([BACKUP.md](../BACKUP.md)).
- **Only a person sets it, and only on one table.** Retention needs the right to delete for good (workspace owners and admins), the table's name typed to confirm, and a number of days. DeskDB never sets it, shortens it or turns it on by itself, and an AI agent cannot: it tells the person what it would suggest.
- **It is on the record.** Each setting is the audit event `table.retention.set`, and each run writes `table.retention.dropped` (count, range, partition names) **before** the drop, in the same transaction, so a run that removed more than intended is visible afterwards. A table with a conversion, a backfill or an index build is left alone that day, and so is a table whose summaries have not yet computed the range that would go.
- **Summaries outlive it, on purpose.** A summary table keeps its buckets after the raw readings are gone. If a summary holds a value derived from personal data, it holds it after retention too (see below).

### What leaves the instance with embeddings and search by meaning

- **When a field is made searchable by meaning**, the text of that field of every record goes to the workspace's AI provider, cut after `embeddings.max_chars` characters (8,000 by default), and again whenever a value changes. Only that text is sent, never other fields of the record. The dialog names the number of records and characters and the cost, and nothing is sent before a person with the schema right chose **Send and make searchable**. Redaction of e-mail addresses, phone numbers and similar patterns applies if the instance has it on ([AI.md](../AI.md#what-leaves-the-instance)); it does not find names.
- **When someone searches by meaning**, the text they typed goes to the provider once to be turned into a vector (the same text again within ten minutes is remembered). Nothing else leaves. Each member and each token has a limit per minute or hour, and every such search spends the workspace's AI budget. A search by text, and **Similar records** (which uses the vectors already stored), make no call.
- **The vectors stay in your database**, in side tables of the base (`<table>__emb_<n>`), and are never shown in lists, views, exports, SQL or MCP. They are part of backups and snapshots like any data of the base. A vector is made from the text and is not the text, but treat it as the text: whoever may read the database may read the vectors, and they are copied wherever the base is.
- **A provider is a third party.** Where the AI provider is a hosted service, every text made searchable and every query reaches it, and what it keeps is its own policy. A model on your own network (Ollama and similar) keeps it on your side. Pick the provider for what the field holds.
- **Agents.** `deskdb_search` with `mode` `meaning` or `hybrid` spends the same budget and is capped per token and hour. An agent cannot switch search by meaning on for a field.

### Personal data in summaries, charts and vectors

- **A field marked personal data can only be made searchable by meaning** if the workspace allows personal values to go to the AI provider (off by default) **and** the person confirms once more for that field. If the field is marked personal later, or the workspace stops allowing it, DeskDB switches search by meaning off for it and drops its vectors within the hour. Search by meaning ranks only by fields the person searching may read in full: a field hidden from the role, or personal data seen masked or as a pseudonym, never takes part, so the results are the same as if it had no vectors.
- **A summary table copies the flags of its source.** A summary column built from a hidden field is hidden for the same people, one built from a personal field is personal with the same handling, and a change of the source's flag reaches it within moments (eventually, not instantly). Deleting a source field deletes its summary columns. Summaries are read-only for everyone.
- **A summary does not answer a request that involves personal data.** An aggregate or a chart reads a summary only when no personal data is involved; otherwise the raw table answers, with the rules of [Personal data](../guide/personal-data.md).
- **Charts and aggregates follow the same rules as the grid.** A sum, average, minimum or maximum over a personal field is not given to someone without the permission to see personal data; a personal field in a reduced form is grouped as that form, and a group of fewer than five records is shown without its count. A hidden field gives a notice instead of numbers. A shared chart (a public link) shows its numbers as a table, for what the Viewer role sees.
- **Suggestions read values on the server and show none.** The advice that a field may hold personal data, or that a text is worth searching by meaning, comes from names, types and a small sample of values that the server reads itself, as the system and not as a person, so hidden and personal fields can be looked at. The values are used only to recognise a pattern: they are never shown to anyone, stored, or sent anywhere (no AI provider is called). Nothing is flagged or sent without a person.

### What a restore onto a server without pgvector loses

- **The vectors, nothing else.** A restore of an instance backup or a base onto a PostgreSQL without pgvector leaves the side tables out, says so in the restore's output, and **pauses** every field searchable by meaning. The records, their text, text search, summary tables, retention and everything else come back unchanged.
- **Search by meaning is off until pgvector is installed.** Searches by text keep working, and a search by meaning or both says why it cannot answer.
- **The recovery costs money.** When the extension is back, the fields resume (within the hour, or at once by hand), the side tables are made again, and **every text is sent to the AI provider again**, within that month's AI budget. For a large base, plan for it.
- A copy of a base made inside one instance keeps its vectors, so they need not be sent again.
