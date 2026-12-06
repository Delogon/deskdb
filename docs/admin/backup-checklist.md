# Backup checklist for operators

A backup you have never restored is a hope, not a backup. This page is the list to set backups up and to prove they work. [BACKUP.md](../BACKUP.md) describes the commands, the archive and the scheduled runs in detail.

## What you need to save

Everything below must be recoverable, or the restored instance is incomplete.

| What | Where it lives | Saved by |
|---|---|---|
| The database: users, workspaces, bases, records, history | PostgreSQL | `deskdb backup` and scheduled backups |
| Attachments, local backend | `DESKDB_DATA_DIR/attachments` | The same archive |
| Attachments, S3 backend | Your bucket | **Not in the archive.** Use the bucket's versioning or replication. The archive stores only which objects belong to which record. |
| Base snapshots | With the attachments | The same archive |
| **The recovery kit** | A text file you download once from the admin panel, or from `deskdb kit show` | **You.** Not in the archive. It holds the secret key and the recovery key. |
| **The secret key** | `DESKDB_SECRET_KEY`, or the file in `DESKDB_SECRET_KEY_FILE`, or `secret.key` in `DESKDB_DATA_DIR` (made on the first start when you set neither) | **You,** in the kit. Not in the archive. |
| **The backup passphrase**, if you encrypt | Your head or password manager | **You.** |
| Your configuration | The env file or compose file | **You.** Keep it in a private repository or a vault. |

Without the secret key a restored instance cannot read webhook signing secrets, authenticator-app secrets, SMTP and backup credentials. People then set up their authenticator apps again. Without the backup passphrase an encrypted archive cannot be opened at all.

## The recovery kit

The server's disk is the first thing that fails. If the secret key lived only on that disk, every encrypted backup would be useless after it. The **recovery kit** is how you avoid that.

Every instance has a **recovery key** (256 random bits). It protects the keys that encrypt backup archives, and the server stores it sealed with the secret key. The kit is one text file with the instance address, the creation date, the **secret key**, the **recovery key**, a short **check code** and the restore steps. With the kit and an archive you can restore on a new machine: nothing else is needed from the old one.

- **First setup.** The last step of the setup page shows the kit. Download it (or print it), then type its check code. Setup is not finished before you do; the check code shows that the file you saved is readable.
- **Existing installs.** After an upgrade the scorecard row **Recovery kit saved** fails until an admin opens it, downloads the kit and types the check code. `deskdb doctor` fails the same row.
- **Seeing it again.** The panel shows the keys only until the kit is confirmed. Afterwards run `deskdb kit show` on the server (as the user that runs the server, with the same `DESKDB_DATA_DIR`). It talks to the running server over the local control socket and prints the kit. Each showing is an audit event, without the keys.
- **Replacing the recovery key.** `deskdb kit rotate` makes a new recovery key and a new kit, and the row fails again until the new kit is confirmed. The old recovery key is kept (sealed) on the instance, so it can still restore older archives; but an archive made before the rotation needs the kit that was current then, if the instance is gone. Keep old kits until those archives are deleted. Rotate when a kit may have been seen by someone it should not have been.

Keep the kit offline and apart from the backups: a password manager entry, or a printout in a safe. Whoever holds the kit and an archive can read the archive. Do not mail it, and do not put it in the bucket that holds the backups.

## Set it up

- [ ] **Schedule.** Backups run daily at about 03:00 server time without any setup. To change it, set a schedule in **Admin**, **Backups**, such as `0 2 * * *`, or set `DESKDB_BACKUP_SCHEDULE`. Times are UTC. An empty schedule (or `DESKDB_BACKUP_SCHEDULE=off`) switches backups off, and the scorecard fails.
- [ ] **Off the machine.** The target is an S3 bucket (`DESKDB_BACKUP_TARGET=s3`), or a local directory that is itself copied elsewhere (another disk, another host, a cloud sync). A backup on the same disk as the data does not survive a failed disk.
- [ ] **A separate bucket and credentials** for backups, not the attachment bucket. The credentials allow writing and listing in that bucket, and nothing else. Turn on object lock or versioning there if you can, so a mistake or an attacker cannot delete the history.
- [ ] **Encryption.** The default, `recovery_key`, needs nothing but the recovery kit to restore. Choose `passphrase` instead if you want a secret that is not on the server at all; keep it apart from the backups. Use `instance_key` only if you also keep the secret key safe. `none` fails the scorecard.
- [ ] **Retention.** Keep enough history to notice a slow problem: for example `DESKDB_BACKUP_KEEP_LAST=7`, `KEEP_WEEKLY=4`, `KEEP_MONTHLY=6`. All four at zero keeps everything.
- [ ] **A secret key** exists, so backup credentials can be stored in the panel. If you set neither `DESKDB_SECRET_KEY` nor `DESKDB_SECRET_KEY_FILE`, the server makes one in `DESKDB_DATA_DIR/secret.key` at the first start and logs the path. Otherwise give the credentials as environment variables.
- [ ] **The recovery kit** is saved and confirmed (see below).
- [ ] **Alerts.** SMTP works, so failed backups reach admins by mail. Also alert on a stale `deskdb_backup_last_success_timestamp_seconds` and on `deskdb_backup_failures_total`. See [Monitoring](README.md#monitoring).
- [ ] **Scorecard.** The checks **Backups are scheduled and recent**, **Backups are encrypted**, **Backups are not on the same disk as the data** and **Recovery kit saved** are green.
- [ ] **Point-in-time recovery** (compose and all-in-one). The scorecard row **Point-in-time recovery** is green: archiving works, a verified base backup exists and an off-site target holds the chain. In compose that needs `DESKDB_REPLICATION_PASSWORD` and the replication role ([PITR.md](../PITR.md#turning-it-on)).
- [ ] **Free disk.** There is room for a temporary decrypted archive of the same size as the plain archive when you restore an encrypted backup, and for the pre-upgrade backup that `deskdb migrate` takes.

## Prove it works: a restore drill

Do this when you set up, after big changes, and at least twice a year. Use a spare machine or a scratch database. Never practice on production.

1. Fetch the newest archive from the target as if the server were gone. Use only what you saved off the machine: archive, the recovery kit (or the passphrase), configuration.
2. Start an empty PostgreSQL 18 or later, and set `DESKDB_DATABASE_URL`, `DESKDB_PUBLIC_ORIGIN`, `DESKDB_DATA_DIR` and the secret key from the kit (`DESKDB_SECRET_KEY`, or save it as `secret.key` in the data directory).
3. Restore. For an encrypted archive give the kit (`--kit`, for the default `recovery_key` mode; it needs nothing else) or `--passphrase-file`.

   ```sh
   deskdb restore --kit ./deskdb-recovery-kit.txt deskdb-backup-20261201T030000Z-01a24256.tar.gz.enc
   deskdb restore --passphrase-file ./passphrase.txt deskdb-backup-20261201T030000Z-01a24256.tar.gz.enc   # passphrase mode
   ```

   It checks the archive and the target first and asks you to confirm. The server must not run against the target database.
4. Start the server (`deskdb serve`, after `deskdb migrate` if the binary is newer than the archive).
5. Sign in. Open a base and check a recent record. Open an attachment. Check that a webhook or a two-factor login still works, which proves the secret key.
6. Note how long it took and what was missing. Fix the gaps in your notes and in the list above.

7. Once a year, or after changing targets, also restore to a moment: `deskdb restore --list-points`, then `deskdb restore --to '<time>' --kit …` on the spare machine ([PITR.md](../PITR.md#restoring-to-a-moment)), and check that a change made just before that time is there and one made just after is not.

- [ ] Last successful restore drill: ______ (date). Time it took: ______.

## Before an upgrade

- [ ] `deskdb migrate` offers a backup first (encrypted: with the recovery key, or, when upgrading from a release that has none yet, with the instance's secret key). Accept it, or take one yourself. If the migration fails, the message names the file to restore. See [UPGRADING.md](../UPGRADING.md).
- [ ] For a risky change in one base, ask its owners to take a [snapshot](../guide/snapshots.md) as well.

## What a backup does not do

- It does not make the S3 attachment bucket safe. Protect that bucket yourself.
- A restore replaces the whole instance. For one base, use a [snapshot](../SNAPSHOTS.md), which can be restored or forked on its own.
- Snapshots and the trash are not backups. They live in the same system.
