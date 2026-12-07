package admin

import (
	"context"
	"fmt"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
)

// masked stands in for the value of a secret.
const masked = "REDACTED"

// ConfigEntry is one line of the effective configuration.
type ConfigEntry struct {
	Key   string `json:"key"`
	Value string `json:"value" doc:"The value in effect. A secret shows only whether it is set."`
	// Secret marks a value that is masked.
	Secret bool `json:"secret"`
}

// BackupToolsInfo says whether pg_dump and pg_restore can be used.
type BackupToolsInfo struct {
	OK          bool   `json:"ok"`
	ClientMajor int    `json:"clientMajor,omitempty" doc:"Major version of the pg_dump and pg_restore found (the lower of the two)."`
	ServerMajor int    `json:"serverMajor,omitempty"`
	PgDump      string `json:"pgDump,omitempty" doc:"Path of the pg_dump program."`
	PgRestore   string `json:"pgRestore,omitempty" doc:"Path of the pg_restore program."`
	Problem     string `json:"problem,omitempty" doc:"Why backups cannot run, when OK is false."`
}

// SystemInfo is the System section.
type SystemInfo struct {
	Version         string          `json:"version"`
	Commit          string          `json:"commit,omitempty" doc:"The source revision the binary was built from, when known."`
	GoVersion       string          `json:"goVersion"`
	PostgresVersion string          `json:"postgresVersion"`
	BackupTools     BackupToolsInfo `json:"backupTools"`
	Profile         string          `json:"profile"`
	StartedAt       time.Time       `json:"startedAt"`
	UptimeSeconds   int64           `json:"uptimeSeconds"`
	Config          []ConfigEntry   `json:"config" doc:"The effective configuration, secrets masked."`
}

type systemOutput struct{ Body SystemInfo }

func (o *Ops) getSystem(ctx context.Context, _ *auth.Empty, _ auth.Actor) (*systemOutput, error) {
	var pg string
	if err := o.pool.QueryRow(ctx, `SHOW server_version`).Scan(&pg); err != nil {
		return nil, httpx.Err(fmt.Errorf("admin: postgres version: %w", err))
	}
	smtp, err := o.SMTPConfig(ctx)
	if err != nil {
		return nil, httpx.Err(err)
	}
	var serverNum int
	if err := o.pool.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&serverNum); err != nil {
		return nil, httpx.Err(fmt.Errorf("admin: postgres version: %w", err))
	}
	return &systemOutput{Body: SystemInfo{
		BackupTools:     describeBackupTools(ctx, o.cfg, serverNum/10000),
		Version:         o.version,
		Commit:          buildCommit(),
		GoVersion:       runtime.Version(),
		PostgresVersion: pg,
		Profile:         string(o.cfg.Profile),
		StartedAt:       o.started.UTC(),
		UptimeSeconds:   int64(time.Since(o.started).Seconds()),
		Config:          describeConfig(o.cfg, smtp, kernel.LogLevelName(o.levels.Global())),
	}}, nil
}

// describeBackupTools runs the check of the client programs for the System
// section: their versions, or the problem.
func describeBackupTools(ctx context.Context, cfg *kernel.Config, serverMajor int) BackupToolsInfo {
	info, err := pgtools.FromConfig(cfg).CheckAgainst(ctx, serverMajor)
	out := BackupToolsInfo{OK: err == nil}
	if info != nil {
		out.ClientMajor, out.ServerMajor = info.ClientMajor, info.ServerMajor
		out.PgDump, out.PgRestore = info.PgDumpPath, info.PgRestorePath
	}
	if err != nil {
		out.Problem = err.Error()
	}
	return out
}

// buildCommit is the VCS revision stamped into the binary by the Go tool.
func buildCommit() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" {
			return s.Value
		}
	}
	return ""
}

// describeConfig lists the effective configuration. Secrets are never
// included: only whether they are set.
func describeConfig(cfg *kernel.Config, smtp kernel.SMTPConfig, logLevel string) []ConfigEntry {
	var out []ConfigEntry
	add := func(key string, value any) {
		out = append(out, ConfigEntry{Key: key, Value: fmt.Sprint(value)})
	}
	secret := func(key, value string) {
		shown := ""
		if value != "" {
			shown = masked
		}
		out = append(out, ConfigEntry{Key: key, Value: shown, Secret: true})
	}
	add("env", cfg.Env)
	add("addr", cfg.Addr)
	add("profile", cfg.Profile)
	add("publicOrigin", cfg.PublicOrigin)
	add("extraOrigins", strings.Join(cfg.ExtraOrigins, ", "))
	var proxies []string
	for _, p := range cfg.TrustedProxies {
		proxies = append(proxies, p.String())
	}
	add("trustedProxies", strings.Join(proxies, ", "))
	add("dataDir", cfg.DataDir)
	add("databaseUrl", kernel.MaskDatabaseURL(cfg.DatabaseURL))
	secret("secretKey", cfg.SecretKey)
	add("secretKeyFile", cfg.SecretKeyFile)
	add("sessionIdle", cfg.SessionIdle)
	add("sessionAbsolute", cfg.SessionAbsolute)
	add("invitationTtl", cfg.InvitationTTL)
	add("logLevel", logLevel)
	add("logLevelAtStart", cfg.LogLevel)
	add("logFormat", cfg.LogFormat)
	add("metricsAddr", cfg.MetricsAddr)
	secret("metricsToken", cfg.MetricsToken)
	add("secureCookies", cfg.SecureCookies)
	add("shutdownTimeout", cfg.ShutdownTimeout)
	add("historyRetention", retention(cfg.HistoryRetention))
	add("auditRetention", retention(cfg.AuditRetention))
	add("attachments.backend", cfg.Attachments.Backend)
	add("attachments.maxBytes", cfg.Attachments.MaxBytes)
	add("attachments.s3Bucket", cfg.Attachments.S3Bucket)
	add("attachments.s3Endpoint", cfg.Attachments.S3Endpoint)
	add("attachments.s3Region", cfg.Attachments.S3Region)
	add("limits.dbPoolSize", cfg.Limits.DBPoolSize)
	add("limits.jobWorkers", cfg.Limits.JobWorkers)
	add("limits.realtimeConnections", cfg.Limits.Connections)
	add("limits.argonConcurrency", cfg.Limits.ArgonConcurrency)
	add("limits.importBatchSize", cfg.Limits.ImportBatchSize)
	add("limits.requestsPerMinute", cfg.Limits.RequestsPerMinute)
	add("smtp.host", smtp.Host)
	add("smtp.port", portText(smtp.Port))
	add("smtp.tls", smtp.TLS)
	add("smtp.user", smtp.User)
	secret("smtp.password", smtp.Password)
	add("smtp.from", smtp.From)
	for _, p := range cfg.SSO.Providers {
		add("signInProvider."+p.ID, p.Issuer)
	}
	return out
}

func retention(d time.Duration) string {
	if d <= 0 {
		return "forever"
	}
	return d.String()
}

func portText(p int) string {
	if p == 0 {
		return ""
	}
	return strconv.Itoa(p)
}
