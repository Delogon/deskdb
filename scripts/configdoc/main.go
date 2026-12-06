// Command configdoc writes the configuration reference, docs/admin/configuration.md,
// from the settings the server recognises (kernel.KnownKeys) and its defaults
// (kernel.Defaults). The prose for each setting lives in the table below; a
// test fails when a key has no entry, so the reference cannot drift.
//
//	go run ./scripts/configdoc            write docs/admin/configuration.md
//	go run ./scripts/configdoc -check     fail when the committed file is stale
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/kernel"
)

const outputPath = "docs/admin/configuration.md"

// setting describes one variable. An empty Default is filled from
// kernel.Defaults through defaults().
type setting struct {
	Group   string
	Default string
	Secret  bool
	Desc    string
}

const (
	gCore     = "Core"
	gSecurity = "Sessions, secrets and outbound calls"
	gStorage  = "Attachments"
	gLimits   = "Limits and retention"
	gLogs     = "Logging and metrics"
	gMail     = "E-mail"
	gSSO      = "Single sign-on"
	gBackup   = "Backups"
	gAuto     = "Automations"
)

var groupOrder = []string{gCore, gSecurity, gStorage, gLimits, gLogs, gMail, gSSO, gBackup, gAuto}

var groupIntro = map[string]string{
	gCore:     "What every installation sets or may set.",
	gSecurity: "Session lifetimes, the key that seals stored secrets, and what the server may call. See [SECURITY.md](../SECURITY.md).",
	gStorage:  "Where attachment files live and what may be uploaded.",
	gLimits:   "Sizing and how long history is kept. The profile sets most limits, see [PROFILES.md](../PROFILES.md).",
	gLogs:     "Logs and the Prometheus endpoint, see [OPERATIONS.md](../OPERATIONS.md).",
	gMail:     "Outgoing mail. Set `DESKDB_SMTP_HOST` to turn it on; the sender is then required. When the host is set here, the admin panel shows the mail settings read-only. See [JOBS.md](../JOBS.md).",
	gSSO:      "Sign-in with an identity provider or a trusted reverse proxy. A provider appears when its client ID and secret are both set. See [SSO.md](../SSO.md).",
	gBackup:   "Scheduled backups. Each can also be set in the admin panel; a variable wins and locks the setting there. See [BACKUP.md](../BACKUP.md).",
	gAuto:     "Limits that keep an automation from running away. See [AUTOMATIONS.md](../AUTOMATIONS.md).",
}

// defaults returns the default of every key whose value the code defines.
func defaults() map[string]string {
	d := kernel.Defaults()
	return map[string]string{
		"DESKDB_ENV":                      string(d.Env),
		"DESKDB_ADDR":                     d.Addr,
		"DESKDB_PROFILE":                  string(d.Profile),
		"DESKDB_DATA_DIR":                 d.DataDir,
		"DESKDB_SESSION_IDLE":             dur(d.SessionIdle),
		"DESKDB_SESSION_ABSOLUTE":         dur(d.SessionAbsolute),
		"DESKDB_SETUP_TOKEN_TTL":          dur(d.SetupTokenTTL),
		"DESKDB_INVITATION_TTL":           dur(d.InvitationTTL),
		"DESKDB_AUDIT_RETENTION":          dur(d.AuditRetention),
		"DESKDB_LOG_LEVEL":                d.LogLevel,
		"DESKDB_LOG_FORMAT":               d.LogFormat,
		"DESKDB_SHUTDOWN_TIMEOUT":         dur(d.ShutdownTimeout),
		"DESKDB_SHUTDOWN_DELAY":           dur(d.ShutdownDelay),
		"DESKDB_OUTBOUND_TIMEOUT":         dur(d.Outbound.Timeout),
		"DESKDB_OUTBOUND_MAX_BYTES":       fmt.Sprint(d.Outbound.MaxBytes),
		"DESKDB_ATTACHMENT_BACKEND":       d.Attachments.Backend,
		"DESKDB_ATTACHMENT_MAX_BYTES":     fmt.Sprintf("%d (%d MiB)", d.Attachments.MaxBytes, d.Attachments.MaxBytes>>20),
		"DESKDB_ATTACHMENT_ALLOWED_TYPES": strings.Join(d.Attachments.AllowTypes, ", "),
		"DESKDB_ATTACHMENT_BLOCKED_TYPES": strings.Join(d.Attachments.BlockTypes, ", "),
		"DESKDB_BACKFILL_THRESHOLD":       fmt.Sprint(kernel.DefaultBackfillThreshold),
	}
}

func dur(d time.Duration) string {
	if d%time.Hour != 0 {
		return d.String()
	}
	if d%(24*time.Hour) == 0 && d >= 48*time.Hour {
		return fmt.Sprintf("%dh (%d days)", d/time.Hour, d/(24*time.Hour))
	}
	return fmt.Sprintf("%dh", d/time.Hour)
}

// settings holds the description of every key. Keep entries short and true to
// the validation in internal/kernel.
var settings = map[string]setting{
	"DESKDB_ENV":                         {gCore, "", false, "`production` or `development`. Development relaxes the public origin check, allows `http` identity providers and logs as text."},
	"DESKDB_ADDR":                        {gCore, "", false, "Address the HTTP server listens on, as `host:port`."},
	"DESKDB_DATABASE_URL":                {gCore, "required", true, "PostgreSQL connection URL, starting with `postgres://` or `postgresql://`. It contains the password."},
	"DESKDB_OWNER_DATABASE_URL":          {gCore, "`DESKDB_DATABASE_URL`", true, "Connection URL of the database owner role (`deskdb_owner`), used by `deskdb maintain` (the jobs that need the owner: restore drill, audit retention and anchor, collation rebuild) and by `deskdb migrate`, `backup`, `restore` and `kit`, which change the schema or read the whole database. `DESKDB_DATABASE_URL` is then the runtime role (`deskdb_app`) that `serve` uses. **`deskdb serve` refuses to start when this is set**: give it to `deskdb maintain` only ([OPERATIONS.md](../OPERATIONS.md#the-maintenance-process)). Unset, those commands use `DESKDB_DATABASE_URL`, the server runs the owner's jobs itself, and `deskdb doctor` warns that one role does both. See [INSTALL.md](../INSTALL.md), \"Database roles\"."},
	"DESKDB_APP_PASSWORD":                {gCore, "random", true, "Password that `deskdb migrate` gives `deskdb_app` when it converts a superuser connection to the database roles. Without it a random one is generated and printed once. The compose file uses it so that the URLs it builds match. See [INSTALL.md](../INSTALL.md), \"Database roles\"."},
	"DESKDB_OWNER_PASSWORD":              {gCore, "random", true, "The same for `deskdb_owner`."},
	"DESKDB_PUBLIC_ORIGIN":               {gCore, "required in production", false, "The address people type, such as `https://db.example.org`, without a path. Cookies are `Secure` when it is `https`. In development it defaults to `http://localhost:5173`."},
	"DESKDB_EXTRA_ORIGINS":               {gCore, "none", false, "Comma-separated further origins allowed to call the API from a browser."},
	"DESKDB_TRUSTED_PROXIES":             {gCore, "none", false, "Comma-separated IP addresses or CIDR ranges of reverse proxies. `X-Forwarded-*` headers are believed only from these."},
	"DESKDB_PROFILE":                     {gCore, "", false, "`pi`, `mini` or `standard`. Sizes the database pool, job workers, rate limits and more. See [PROFILES.md](../PROFILES.md)."},
	"DESKDB_DATA_DIR":                    {gCore, "", false, "Directory for local attachments, snapshots, local backups and the control socket."},
	"DESKDB_REGISTRATION":                {gCore, "closed (admin panel setting)", false, "`closed`, `open` or `domains`. When set, it wins over the admin panel and locks the setting there."},
	"DESKDB_AUTO_MIGRATE":                {gCore, "false", false, "`true` makes the server apply pending migrations at start, after a backup, instead of refusing to start. The all-in-one image sets it. See [UPGRADING.md](../UPGRADING.md)."},
	"DESKDB_PG_DUMP":                     {gStorage, "`pg_dump` from PATH", false, "Path of the PostgreSQL 19 `pg_dump` program that backups and snapshots use. Its major version must be at least the server's. See [INSTALL.md](../INSTALL.md)."},
	"DESKDB_PG_RESTORE":                  {gStorage, "`pg_restore` from PATH", false, "Path of the PostgreSQL 19 `pg_restore` program that restores and forks use. Same version rule as `DESKDB_PG_DUMP`."},
	"DESKDB_SESSION_IDLE":                {gSecurity, "", false, "How long a session may be unused before it ends. A positive duration such as `336h`. Must not exceed `DESKDB_SESSION_ABSOLUTE`."},
	"DESKDB_SESSION_ABSOLUTE":            {gSecurity, "", false, "The longest a session lasts, however often it is used."},
	"DESKDB_SETUP_TOKEN_TTL":             {gSecurity, "", false, "How long the first-run setup token is valid."},
	"DESKDB_INVITATION_TTL":              {gSecurity, "", false, "How long an invitation stays valid when nobody chose another expiry. Between `1h` and `2160h` (90 days)."},
	"DESKDB_SECRET_KEY":                  {gSecurity, "none", true, "The key that seals secrets stored in the database: webhook signing secrets, TOTP secrets, SMTP and backup credentials. Create one with `deskdb secret-key`. Not together with `DESKDB_SECRET_KEY_FILE`. Back it up: without it those secrets cannot be read."},
	"DESKDB_SECRET_KEY_FILE":             {gSecurity, "none", false, "Path of a file that holds the secret key, for Docker or systemd secrets."},
	"DESKDB_OUTBOUND_ALLOWED_NETWORKS":   {gSecurity, "none", false, "Comma-separated IP addresses or CIDR ranges that outbound calls (webhooks, automations, identity providers) may reach although they are private or loopback. For home labs. Public addresses are always allowed."},
	"DESKDB_OUTBOUND_TIMEOUT":            {gSecurity, "", false, "How long an outbound call may take, at most `5m`."},
	"DESKDB_OUTBOUND_MAX_BYTES":          {gSecurity, "", false, "How many bytes of a response an outbound call reads, between 1 and 1 GiB."},
	"DESKDB_ATTACHMENT_BACKEND":          {gStorage, "", false, "`local` (files under `DESKDB_DATA_DIR`) or `s3`."},
	"DESKDB_ATTACHMENT_MAX_BYTES":        {gStorage, "", false, "Largest attachment in bytes, between 1 and 1 GiB."},
	"DESKDB_ATTACHMENT_ALLOWED_TYPES":    {gStorage, "", false, "Comma-separated MIME types that may be uploaded. Wildcards such as `audio/*` work."},
	"DESKDB_ATTACHMENT_BLOCKED_TYPES":    {gStorage, "", false, "Comma-separated MIME types that are refused. The defaults stay blocked because browsers would run them."},
	"DESKDB_S3_BUCKET":                   {gStorage, "none", false, "Bucket for attachments. Required when the backend is `s3`."},
	"DESKDB_S3_ENDPOINT":                 {gStorage, "AWS", false, "Endpoint URL of an S3-compatible service (MinIO, Garage). Without it, AWS is used."},
	"DESKDB_S3_REGION":                   {gStorage, "none", false, "Region of the bucket."},
	"DESKDB_HISTORY_RETENTION":           {gLimits, "0 (keep forever)", false, "How long record history is kept: `0` or a duration of at least `1h`, such as `8760h`."},
	"DESKDB_AUDIT_RETENTION":             {gLimits, "", false, "How long audit events are kept: `0` keeps them forever, otherwise at least `24h`."},
	"DESKDB_JOB_WORKERS":                 {gLimits, "by profile (1, 2 or 4)", false, "Background jobs that run at once, 1 to 64, and fewer than the profile's database pool."},
	"DESKDB_BACKFILL_THRESHOLD":          {gLimits, "", false, "Table size, in rows, above which a field type change runs in the background."},
	"DESKDB_SHUTDOWN_TIMEOUT":            {gLimits, "", false, "How long a stopping server lets requests and jobs finish. Set the orchestrator's stop timeout above this."},
	"DESKDB_SHUTDOWN_DELAY":              {gLimits, "", false, "How long `/readyz` fails before a stopping server closes its listeners, so that a load balancer moves traffic away. Part of the shutdown timeout, not on top of it; `0` closes at once."},
	"DESKDB_LOG_LEVEL":                   {gLogs, "", false, "`debug`, `info`, `warn` or `error`. `deskdb loglevel` changes it on a running server."},
	"DESKDB_LOG_FORMAT":                  {gLogs, "", false, "`json` or `text`. The default is `text` when `DESKDB_ENV=development`."},
	"DESKDB_METRICS_ADDR":                {gLogs, "off", false, "Serve `/metrics` on this separate `host:port`, so a public proxy cannot expose it."},
	"DESKDB_METRICS_TOKEN":               {gLogs, "none", true, "Require `Authorization: Bearer <token>` for `/metrics`. In production without `DESKDB_METRICS_ADDR`, `/metrics` is served on the main port only with a token."},
	"DESKDB_SMTP_HOST":                   {gMail, "off", false, "Host name or IP address of the SMTP server, without port or scheme."},
	"DESKDB_SMTP_PORT":                   {gMail, "587 (`starttls`), 465 (`tls`), 25 (`none`)", false, "SMTP port. Needs `DESKDB_SMTP_HOST`."},
	"DESKDB_SMTP_TLS":                    {gMail, "starttls", false, "`starttls`, `tls` (implicit) or `none`. `none` is refused when a password is set."},
	"DESKDB_SMTP_USER":                   {gMail, "none", false, "SMTP user. Needs `DESKDB_SMTP_PASSWORD`."},
	"DESKDB_SMTP_PASSWORD":               {gMail, "none", true, "SMTP password. Needs `DESKDB_SMTP_USER`."},
	"DESKDB_SMTP_FROM":                   {gMail, "required with the host", false, "Sender address, such as `db@example.org` or `\"DeskDB <db@example.org>\"`."},
	"DESKDB_OIDC_ISSUER":                 {gSSO, "none", false, "Issuer URL of a generic OpenID Connect provider (`https`). Needs the client ID and secret."},
	"DESKDB_OIDC_CLIENT_ID":              {gSSO, "none", false, "Client ID at the generic provider."},
	"DESKDB_OIDC_CLIENT_SECRET":          {gSSO, "none", true, "Client secret at the generic provider."},
	"DESKDB_OIDC_SCOPES":                 {gSSO, "openid email profile", false, "Space or comma separated scopes. `openid` is always added."},
	"DESKDB_OIDC_NAME":                   {gSSO, "Single sign-on", false, "Label of the sign-in button, at most 40 characters."},
	"DESKDB_GOOGLE_CLIENT_ID":            {gSSO, "none", false, "Client ID for Google sign-in."},
	"DESKDB_GOOGLE_CLIENT_SECRET":        {gSSO, "none", true, "Client secret for Google sign-in."},
	"DESKDB_MICROSOFT_CLIENT_ID":         {gSSO, "none", false, "Client ID for Microsoft sign-in."},
	"DESKDB_MICROSOFT_CLIENT_SECRET":     {gSSO, "none", true, "Client secret for Microsoft sign-in."},
	"DESKDB_MICROSOFT_TENANT":            {gSSO, "organizations", false, "A tenant ID, or `organizations`, `consumers` or `common`."},
	"DESKDB_MICROSOFT_AUTHORITY":         {gSSO, "https://login.microsoftonline.com", false, "Another authority URL, for sovereign clouds."},
	"DESKDB_GITHUB_CLIENT_ID":            {gSSO, "none", false, "Client ID for GitHub sign-in."},
	"DESKDB_GITHUB_CLIENT_SECRET":        {gSSO, "none", true, "Client secret for GitHub sign-in."},
	"DESKDB_GITHUB_URL":                  {gSSO, "https://github.com", false, "Web address of a GitHub Enterprise server."},
	"DESKDB_SSO_ALLOWED_DOMAINS":         {gSSO, "none", false, "Comma-separated e-mail domains that may register through a provider. Setting it also selects the `domains` registration mode."},
	"DESKDB_SSO_LINK_BY_EMAIL":           {gSSO, "false", false, "Link a first sign-in to an existing account with the same verified e-mail address. Read [SSO.md](../SSO.md) before turning it on."},
	"DESKDB_PROXY_AUTH_NETWORKS":         {gSSO, "off", false, "Comma-separated addresses or CIDR ranges of a reverse proxy that signs people in with headers. Turns proxy sign-in on."},
	"DESKDB_PROXY_AUTH_USER_HEADER":      {gSSO, "Remote-User", false, "Header that carries the user's unique name."},
	"DESKDB_PROXY_AUTH_EMAIL_HEADER":     {gSSO, "Remote-Email", false, "Header that carries the user's e-mail address."},
	"DESKDB_PROXY_AUTH_NAME_HEADER":      {gSSO, "Remote-Name", false, "Header that carries the user's display name."},
	"DESKDB_BACKUP_SCHEDULE":             {gBackup, "daily, about 03:00 server time", false, "Five-field cron in UTC, `@daily`, `@weekly` or `@every 6h`. `off` switches scheduled backups off; not set means the daily default."},
	"DESKDB_BACKUP_TARGET":               {gBackup, "local", false, "`local` or `s3`."},
	"DESKDB_BACKUP_DIR":                  {gBackup, "`DESKDB_DATA_DIR`/backups", false, "Absolute path for local archives."},
	"DESKDB_BACKUP_S3_BUCKET":            {gBackup, "none", false, "Bucket for backups. Use one of its own, not the attachment bucket."},
	"DESKDB_BACKUP_S3_ENDPOINT":          {gBackup, "AWS", false, "Endpoint URL of an S3-compatible service."},
	"DESKDB_BACKUP_S3_REGION":            {gBackup, "none", false, "Region of the backup bucket."},
	"DESKDB_BACKUP_S3_PREFIX":            {gBackup, "none", false, "Folder inside the bucket."},
	"DESKDB_BACKUP_S3_ACCESS_KEY_ID":     {gBackup, "none", true, "Access key ID. With the secret key both empty, the AWS default credential chain is used."},
	"DESKDB_BACKUP_S3_SECRET_ACCESS_KEY": {gBackup, "none", true, "Secret access key."},
	"DESKDB_BACKUP_KEEP_LAST":            {gBackup, "7", false, "Keep the newest N archives, 0 to 10000."},
	"DESKDB_BACKUP_KEEP_DAILY":           {gBackup, "7", false, "Also keep the newest archive of each of the last N days."},
	"DESKDB_BACKUP_KEEP_WEEKLY":          {gBackup, "4", false, "Also keep the newest archive of each of the last N weeks."},
	"DESKDB_BACKUP_KEEP_MONTHLY":         {gBackup, "0", false, "Also keep the newest archive of each of the last N months."},
	"DESKDB_BACKUP_ENCRYPTION":           {gBackup, "recovery_key", false, "`recovery_key`, `passphrase`, `instance_key` or `none`."},
	"DESKDB_BACKUP_PASSPHRASE":           {gBackup, "none", true, "Passphrase for `passphrase` encryption. Keep it apart from the backups."},
	// M5-S08 disk-full guard
	"DESKDB_DISK_GUARD":            {gLimits, "true", false, "The disk-full guard: warns when free space runs low, makes the instance read-only below the critical line, and keeps a ballast file. See [OPERATIONS.md](../OPERATIONS.md#disk-full)."},
	"DESKDB_DISK_WARN_PERCENT":     {gLimits, "10", false, "Warning line as a share of the volume. A volume is below the line when its free space is under the SMALLER of this share and `DESKDB_DISK_WARN_BYTES`. 0 to 50."},
	"DESKDB_DISK_WARN_BYTES":       {gLimits, "2147483648 (2 GiB)", false, "Warning line in bytes (see `DESKDB_DISK_WARN_PERCENT`). An alert is raised below it."},
	"DESKDB_DISK_CRITICAL_PERCENT": {gLimits, "5", false, "Critical line as a share of the volume, not above the warning share. Below the smaller of this and `DESKDB_DISK_CRITICAL_BYTES` the instance is read-only."},
	"DESKDB_DISK_CRITICAL_BYTES":   {gLimits, "524288000 (500 MiB)", false, "Critical line in bytes, not above `DESKDB_DISK_WARN_BYTES`."},
	"DESKDB_DISK_BALLAST_BYTES":    {gLimits, "by profile (256 MiB on pi, 1 GiB otherwise)", false, "Size of the ballast file in `DESKDB_DATA_DIR` that an admin can release in an emergency. Never more than 5% of the volume. `0` switches the ballast off."},
	// M5-S14 transport security
	"DESKDB_DATABASE_INSECURE_TLS": {gCore, "unset", false, "Set to `allow` to start with a database on another machine that is not reached with `sslmode=verify-full`. Without it such a URL (`DESKDB_DATABASE_URL` or `DESKDB_OWNER_DATABASE_URL`) is refused at start. A Unix socket, `localhost` and loopback addresses count as local and need nothing. The scorecard row \"Database connection is verified\" keeps warning or failing. See [INSTALL.md](../INSTALL.md), \"Database connection security\"."},
	// M5-S15 post-quantum policy
	"DESKDB_DATABASE_REQUIRE_HYBRID": {gCore, "off", false, "Set to `on` to refuse a database connection whose TLS handshake did not use a post-quantum hybrid key exchange (`X25519MLKEM768`). The shipped compose file sets it, because its PostgreSQL offers only that group. Leave it off for a managed or older PostgreSQL that does not offer a hybrid group. A Unix socket is not affected. It covers every connection DeskDB itself makes (the server, its owner connections and every command), but not `pg_dump`, `pg_restore` and `pg_basebackup`, which are libpq programs: for them only the server's `ssl_groups` decides. See [SECURITY.md](../SECURITY.md)."},
	// M5-S16 built-in HTTPS
	"DESKDB_TLS":           {gCore, "off", false, "Built-in HTTPS: `off` (plain HTTP, for a reverse proxy), `auto` (certificate from ACME, TLS-ALPN-01, for the host in `DESKDB_PUBLIC_ORIGIN`; using it accepts the CA's terms of service) or `file` (certificate and key from files, reloaded on change). Both need an `https` public origin. See [reverse-proxy.md](reverse-proxy.md#without-a-reverse-proxy)."},
	"DESKDB_TLS_ADDR":      {gCore, ":8443", false, "Where the HTTPS listener binds when `DESKDB_TLS` is on. The container maps port 443 to it; `DESKDB_ADDR` then answers plain HTTP with a redirect to HTTPS, except the health endpoints."},
	"DESKDB_TLS_CERT_FILE": {gCore, "none", false, "PEM certificate chain for `DESKDB_TLS=file`."},
	"DESKDB_TLS_KEY_FILE":  {gCore, "none", false, "PEM private key for `DESKDB_TLS=file`."},
	"DESKDB_TLS_EMAIL":     {gCore, "none", false, "Contact address sent to the ACME CA (expiry warnings) for `DESKDB_TLS=auto`. Optional."},
	"DESKDB_TLS_ACME_URL":  {gCore, "Let's Encrypt production", false, "ACME directory URL for `DESKDB_TLS=auto`, for example the staging directory while testing."},
	// M5-S12 point-in-time recovery
	"DESKDB_PITR_SPOOL":               {gBackup, "none (no WAL shipping)", false, "Directory that PostgreSQL's `archive_command` copies finished WAL files into. When set, the server ships them (compressed, encrypted with the recovery key) to the backup targets and takes a weekly base backup. The compose file and the all-in-one image set it; for a server of your own see [PITR.md](../PITR.md)."},
	"DESKDB_REPLICATION_DATABASE_URL": {gBackup, "none (no base backups)", true, "Connection URL of the `deskdb_replication` role, used only by `pg_basebackup`. A URL without a password counts as not set. Held to the same TLS rule as `DESKDB_DATABASE_URL`. See [PITR.md](../PITR.md)."},
	"DESKDB_REPLICATION_PASSWORD":     {gBackup, "none", true, "Password of the `deskdb_replication` role in the compose file: the PostgreSQL init script gives it to the role, and the file builds `DESKDB_REPLICATION_DATABASE_URL` from it. The server itself does not read it. An existing install sets it once, see [UPGRADING.md](../UPGRADING.md)."},
	"DESKDB_PITR_SPOOL_CAP_BYTES":     {gBackup, "by profile (512 MiB on pi, 2 GiB otherwise)", false, "Size limit of the spool. At 75% the server pauses archiving and breaks the chain on purpose (an alert names the window that cannot be restored). Keep it equal to the cap in the `archive_command`: with the compose file, set `POSTGRES_WAL_SPOOL_CAP_KIB` (KiB) and this setting (bytes, KiB × 1024) together in `.env`."},
	"DESKDB_PITR_LOCAL_CAP_BYTES":     {gBackup, "by profile (2 GiB on pi, 10 GiB otherwise)", false, "Without another backup target, WAL and base backups are kept on this server within this size, never more than 10% of the volume. The oldest chain is pruned first."},
	// M6-A15 read-only SQL for agents
	"DESKDB_SQL_DATABASE_URL":        {gCore, "none (no SQL access)", true, "Connection URL of the `deskdb_sql` role, which the statements of `deskdb_run_sql` run as. Unset, no base can be opened to SQL. The server checks the role at startup and refuses SQL when it can do more than read the SQL views. Held to the same TLS rule as `DESKDB_DATABASE_URL`. See [SQL.md](../SQL.md)."},
	"DESKDB_AUTOMATION_CHAIN_BUDGET": {gAuto, "1000", false, "How many automation runs one change may trigger in a chain, 1 to 10000000."},
	"DESKDB_AUTOMATION_EMAIL_HOURLY": {gAuto, "200", false, "How many e-mails automations may send per hour, 1 to 10000000."},
}

// generate renders the reference.
func generate() ([]byte, error) {
	def := defaults()
	var missing []string
	byGroup := map[string][]string{}
	for _, key := range kernel.KnownKeys() {
		s, ok := settings[key]
		if !ok {
			missing = append(missing, key)
			continue
		}
		byGroup[s.Group] = append(byGroup[s.Group], key)
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("no description in scripts/configdoc for: %s", strings.Join(missing, ", "))
	}

	var b bytes.Buffer
	b.WriteString("<!-- Generated by `go run ./scripts/configdoc`. Do not edit by hand: change the code or scripts/configdoc/main.go. -->\n\n")
	b.WriteString("# Configuration reference\n\n")
	b.WriteString("DeskDB reads its configuration from environment variables once, at start. Only `DESKDB_DATABASE_URL` is always required, and `DESKDB_PUBLIC_ORIGIN` in production. An unknown `DESKDB_*` variable stops the server, because it is nearly always a typo, and all problems are reported together. `deskdb config` prints the effective values with secrets masked, and `deskdb doctor` checks the result.\n\n")
	b.WriteString("Durations use Go notation: `15m`, `336h`. Settings marked **Secret** hold credentials. Put them in a secrets file or your orchestrator's secret store, never in a repository.\n\n")
	b.WriteString("A few settings can also be changed in the admin panel (registration, mail, backups). A variable always wins and locks the setting there.\n\n")
	b.WriteString("Profiles set many limits at once; see [PROFILES.md](../PROFILES.md) for the numbers.\n\n")
	for _, g := range groupOrder {
		keys := byGroup[g]
		if len(keys) == 0 {
			continue
		}
		fmt.Fprintf(&b, "## %s\n\n%s\n\n", g, groupIntro[g])
		b.WriteString("| Variable | Default | Description |\n|---|---|---|\n")
		for _, k := range keys {
			s := settings[k]
			d := s.Default
			if v, ok := def[k]; ok && d == "" {
				d = v
			}
			if d == "" {
				d = "none"
			}
			if !strings.Contains(d, "`") && !strings.Contains(d, " ") || strings.Contains(d, ", ") && strings.Contains(k, "ATTACHMENT") {
				d = "`" + d + "`"
			}
			desc := s.Desc
			if s.Secret {
				desc = "**Secret.** " + desc
			}
			fmt.Fprintf(&b, "| `%s` | %s | %s |\n", k, strings.ReplaceAll(d, "|", "\\|"), strings.ReplaceAll(desc, "|", "\\|"))
		}
		b.WriteString("\n")
	}
	b.WriteString("## Variables for tests\n\n`DESKDB_TEST_DATABASE_URL` points the Go integration tests at a PostgreSQL database. `DESKDB_TEST_SHARD` (for example `2/4`) runs only that share of the database tests. The server ignores both. See [CONTRIBUTING.md](../../CONTRIBUTING.md).\n")
	return b.Bytes(), nil
}

func main() {
	check := flag.Bool("check", false, "fail when "+outputPath+" is not up to date")
	flag.Parse()
	out, err := generate()
	if err != nil {
		fmt.Fprintln(os.Stderr, "configdoc:", err)
		os.Exit(1)
	}
	if *check {
		have, err := os.ReadFile(outputPath)
		if err != nil || !bytes.Equal(have, out) {
			fmt.Fprintf(os.Stderr, "configdoc: %s is stale; run `go run ./scripts/configdoc` and commit the result\n", outputPath)
			os.Exit(1)
		}
		return
	}
	if err := os.WriteFile(outputPath, out, 0o644); err != nil { //nolint:gosec // a public document
		fmt.Fprintln(os.Stderr, "configdoc:", err)
		os.Exit(1)
	}
}
