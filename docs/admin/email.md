# E-mail

DeskDB sends e-mail for invitations, password resets, notification digests, automations, and failed backups. It does not send mail by itself. You give it an SMTP server: your provider's, a relay such as Postfix, or a service such as Mailgun or Amazon SES.

Without an SMTP server everything else works. Each message is recorded as skipped ("SMTP is not configured"), and the server logs a warning at start. Messages skipped earlier are not sent later.

## Set it up in the admin panel

1. Open **Admin**, then **E-mail**.
2. Enter the **host**, the **port**, the **encryption**, the user, the password and the sender address.
3. Choose **Send a test message** to an address you can read. The panel shows what the SMTP server answered.

Changes apply to the next message, with no restart. The password is stored encrypted with the instance's secret key, so the server needs `DESKDB_SECRET_KEY` before you can save a password. See the [configuration reference](configuration.md#sessions-secrets-and-outbound-calls) for the key.

## Set it up with variables

```sh
DESKDB_SMTP_HOST=smtp.example.org
DESKDB_SMTP_PORT=587
DESKDB_SMTP_TLS=starttls
DESKDB_SMTP_USER=deskdb
DESKDB_SMTP_PASSWORD=...
DESKDB_SMTP_FROM="DeskDB <db@example.org>"
```

When `DESKDB_SMTP_HOST` is set, the environment describes the whole mail server, and the admin panel shows it read-only. All variables are in the [configuration reference](configuration.md#e-mail).

| Encryption | Port | Use |
|---|---|---|
| `starttls` | 587 | The default. The connection must upgrade to TLS. |
| `tls` | 465 | TLS from the first byte. |
| `none` | 25 | Plain text, only for a relay on your own network. Never the default and never implied: it must be chosen in so many words, and it is not allowed with a password. An empty or unknown value is an error, not plain text. |

## Make your mail arrive

- Use a sender address on a domain you control, and publish SPF and DKIM records for it. Otherwise many providers sort the mail into spam.
- Mail from DeskDB links to your public address (`DESKDB_PUBLIC_ORIGIN`). Check that it is right.
- Mail exists in English and German. An invitation uses the language the inviter chose. Notification mails are in English for now.

## When mail fails

Messages are sent by background jobs. A permanent refusal (a 5xx answer for the address) ends the job as dead at once. Anything else, such as an unreachable server, is retried for about a day and a half. Look at **Jobs** in the admin panel for failed and dead mail jobs, and at the log. `deskdb_mail_sent_total` and `deskdb_mail_failed_total` count in the [metrics](../OPERATIONS.md). The scorecard's **E-mail works** check stays red until a test message succeeded.

Why it matters: a password reset by mail is the recovery path for people who lose their password, and a failed-backup alert reaches admins only by mail. See [JOBS.md](../JOBS.md) for the mail queue.
