package kernel

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Env distinguishes local development from real deployments.
type Env string

const (
	EnvDevelopment Env = "development"
	EnvProduction  Env = "production"
)

// Profile tunes resource use to the size of the host.
type Profile string

const (
	ProfilePi       Profile = "pi"
	ProfileMini     Profile = "mini"
	ProfileStandard Profile = "standard"
)

// DefaultAuditRetention is how long audit events are kept unless
// DESKDB_AUDIT_RETENTION says otherwise: one year.
const DefaultAuditRetention = 365 * 24 * time.Hour

// DefaultBackfillThreshold is the table size above which a field type change
// runs in the background.
const DefaultBackfillThreshold = 10000

// Limits holds the knobs a Profile sets.
type Limits struct {
	DBPoolSize       int32
	ArgonConcurrency int
	// RequestsPerMinute bounds all requests per client address.
	RequestsPerMinute int
	// UserRequestsPerMinute bounds the API requests of one signed-in user,
	// whether they come with a session or an API token.
	UserRequestsPerMinute int
	// TokenRequestsPerMinute bounds the API requests made with one API token.
	TokenRequestsPerMinute int
	// SignInPerMinute bounds sign-in attempts per address and email.
	SignInPerMinute int
	// Connections is how many realtime WebSocket connections may be open at
	// once. Each costs a few kilobytes and three small goroutines.
	Connections int
	// JobWorkers is how many background jobs run at once.
	JobWorkers int
	// ImportBatchSize is how many rows a bulk import writes per batch (#81).
	ImportBatchSize int
}

type AttachmentConfig struct {
	Backend    string
	MaxBytes   int64
	AllowTypes []string
	BlockTypes []string
	S3Bucket   string
	S3Endpoint string
	S3Region   string
}

// OutboundConfig bounds the server's calls to other servers.
type OutboundConfig struct {
	// AllowedNetworks admits private, loopback and other special addresses
	// that outbound calls otherwise refuse, for home labs.
	AllowedNetworks []netip.Prefix
	Timeout         time.Duration
	MaxBytes        int64
}

// Config is the complete runtime configuration. It is read once at start.
type Config struct {
	Env         Env
	Addr        string
	DatabaseURL string
	// OwnerDatabaseURL is DESKDB_OWNER_DATABASE_URL (M5-S09); see roles_config.go.
	OwnerDatabaseURL string
	// AppPassword and OwnerPassword are DESKDB_APP_PASSWORD and DESKDB_OWNER_PASSWORD (M5-S09).
	AppPassword, OwnerPassword string
	Profile                    Profile
	PublicOrigin               string
	ExtraOrigins               []string
	TrustedProxies             []netip.Prefix
	DataDir                    string
	Attachments                AttachmentConfig
	SSO                        SSOConfig
	SMTP                       SMTPConfig
	SessionIdle                time.Duration
	SessionAbsolute            time.Duration
	SetupTokenTTL              time.Duration
	// InvitationTTL is how long an invitation stays valid when nobody chose
	// another expiry.
	InvitationTTL time.Duration
	LogLevel      string
	LogFormat     string
	MetricsAddr   string
	MetricsToken  string
	Limits        Limits
	// BackfillThreshold is the row count above which a field type change
	// runs as expand, backfill and contract in the background instead of in
	// one transaction (#79). Default DefaultBackfillThreshold.
	BackfillThreshold int
	// HistoryRetention is how long record history is kept. Zero keeps it
	// forever.
	HistoryRetention time.Duration
	// AuditRetention is how long audit events are kept. Zero keeps them
	// forever. The default is DefaultAuditRetention.
	AuditRetention time.Duration
	// AuditRetentionSet is true when DESKDB_AUDIT_RETENTION was given, so
	// an upgraded instance knows the operator has chosen.
	AuditRetentionSet bool
	// RegistrationMode is DESKDB_REGISTRATION (closed, open or domains) when
	// given. It takes precedence over the admin panel's setting (#77).
	RegistrationMode string
	// AutoMigrate is DESKDB_AUTO_MIGRATE (#85): the server applies pending
	// migrations at start-up, after a backup, instead of refusing to start.
	// It is off unless set; the all-in-one image sets it.
	AutoMigrate bool

	// SecretKey and SecretKeyFile hold the key that encrypts secrets at
	// rest; at most one is set. internal/secrets parses it.
	SecretKey     string
	SecretKeyFile string
	Outbound      OutboundConfig
	// Automations bounds what automations may start and send.
	Automations AutomationConfig
	// ShutdownTimeout is how long a stopping server lets running requests
	// and jobs finish before it cuts them off (#86).
	ShutdownTimeout time.Duration
	// ShutdownDelay is how long /readyz fails before the listeners close, so
	// that a load balancer can see the 503 and move traffic away. It is part
	// of ShutdownTimeout, not on top of it. 0 closes the listeners at once.
	ShutdownDelay time.Duration
	// Backup holds the DESKDB_BACKUP_* variables that were given (#83).
	Backup map[string]string
	// PgDump and PgRestore are DESKDB_PG_DUMP and DESKDB_PG_RESTORE: paths of
	// the PostgreSQL client programs backups use. Empty means PATH lookup.
	PgDump, PgRestore string

	// SecureCookies is derived from the public origin: cookies are Secure
	// only when the origin is https.
	SecureCookies bool
	// CookieName carries the __Host- prefix whenever cookies are Secure.
	CookieName string
	// AllowedOrigins lists every origin allowed for cross-origin requests.
	AllowedOrigins []string

	// DiskGuard is the disk-full guard's settings (M5-S08).
	DiskGuard DiskGuardConfig

	// TLS is the built-in HTTPS setting (M5-S16).
	TLS TLSConfig

	// Transport relaxes the transport-security defaults (M5-S14).
	Transport TransportConfig

	// PostQuantum is the policy of the database link (M5-S15).
	PostQuantum PostQuantumConfig
	// PITR is WAL archiving and base backups (M5-S12).
	PITR PITRConfig
	// SQLDatabaseURL is DESKDB_SQL_DATABASE_URL (M6-A15); see sql_config.go.
	SQLDatabaseURL string

	// PostgresPort is DESKDB_POSTGRES_PORT, the port other programs reach
	// PostgreSQL at (0: not given), and PGHBAFile DESKDB_PGCONN_HBA_FILE; see
	// pgconn_config.go.
	PostgresPort int
	PGHBAFile    string
	// PostgresCAFile is DESKDB_POSTGRES_CA_FILE, the CA certificate of that
	// port, which the app offers for download. Empty: DeskDB made none.
	PostgresCAFile string
}

// MaxInvitationTTL is the longest an invitation may stay valid.
const MaxInvitationTTL = 90 * 24 * time.Hour

// Defaults returns the configuration values used when a variable is unset.
func Defaults() Config {
	return Config{
		Env:     EnvProduction,
		Addr:    "127.0.0.1:8080",
		Profile: ProfileStandard,
		DataDir: "data",
		Attachments: AttachmentConfig{
			Backend: "local", MaxBytes: 25 << 20,
			AllowTypes: []string{
				"image/jpeg", "image/png", "image/gif", "image/webp", "application/pdf", "application/zip",
				"text/plain", "text/csv", "application/octet-stream", "audio/*", "video/*",
			},
			BlockTypes: []string{"text/html", "application/xhtml+xml", "image/svg+xml", "text/javascript", "application/javascript"},
		},
		SessionIdle:     14 * 24 * time.Hour,
		SessionAbsolute: 90 * 24 * time.Hour,
		SetupTokenTTL:   24 * time.Hour,
		InvitationTTL:   7 * 24 * time.Hour,
		AuditRetention:  DefaultAuditRetention,
		LogLevel:        "info",
		LogFormat:       "json",
		ShutdownTimeout: 15 * time.Second,
		ShutdownDelay:   5 * time.Second,
		Outbound:        OutboundConfig{Timeout: 15 * time.Second, MaxBytes: 5 << 20},
	}
}

var profileLimits = map[Profile]Limits{
	ProfilePi: {DBPoolSize: 5, ArgonConcurrency: 1, RequestsPerMinute: 240,
		UserRequestsPerMinute: 240, TokenRequestsPerMinute: 120, SignInPerMinute: 5, Connections: 200,
		JobWorkers: 1, ImportBatchSize: 500},
	ProfileMini: {DBPoolSize: 10, ArgonConcurrency: 2, RequestsPerMinute: 600,
		UserRequestsPerMinute: 600, TokenRequestsPerMinute: 300, SignInPerMinute: 10, Connections: 500,
		JobWorkers: 2, ImportBatchSize: 1000},
	ProfileStandard: {DBPoolSize: 20, ArgonConcurrency: 4, RequestsPerMinute: 1200,
		UserRequestsPerMinute: 1200, TokenRequestsPerMinute: 600, SignInPerMinute: 20, Connections: 1000,
		JobWorkers: 4, ImportBatchSize: 5000},
}

// FromEnviron builds the configuration from "KEY=value" strings, usually
// os.Environ(). All problems are collected, so a misconfigured start reports
// every invalid value at once instead of one per attempt.
func FromEnviron(environ []string) (*Config, error) {
	values := make(map[string]string, len(environ))
	for _, kv := range environ {
		k, v, _ := strings.Cut(kv, "=")
		values[k] = v
	}

	cfg := Defaults()
	var errs []error

	get := func(key string) (string, bool) {
		v, ok := values[key]
		return strings.TrimSpace(v), ok && strings.TrimSpace(v) != ""
	}
	bad := func(key, reason string) {
		errs = append(errs, fmt.Errorf("%s %s", key, reason))
	}

	if v, ok := get("DESKDB_ENV"); ok {
		switch Env(v) {
		case EnvDevelopment, EnvProduction:
			cfg.Env = Env(v)
		default:
			bad("DESKDB_ENV", `must be "development" or "production"`)
		}
	}
	if cfg.Env == EnvDevelopment {
		cfg.LogFormat = "text"
	}

	if v, ok := get("DESKDB_ADDR"); ok {
		if validAddr(v) {
			cfg.Addr = v
		} else {
			bad("DESKDB_ADDR", "must be host:port, for example 127.0.0.1:8080")
		}
	}

	if v, ok := get("DESKDB_DATABASE_URL"); ok {
		cfg.DatabaseURL = v
	} else {
		bad("DESKDB_DATABASE_URL", "is required")
	}
	if ok := strings.HasPrefix(cfg.DatabaseURL, "postgres://") || strings.HasPrefix(cfg.DatabaseURL, "postgresql://"); cfg.DatabaseURL != "" && !ok {
		bad("DESKDB_DATABASE_URL", "must start with postgres://")
	}

	if v, ok := get("DESKDB_PROFILE"); ok {
		limits, known := profileLimits[Profile(v)]
		if !known {
			bad("DESKDB_PROFILE", `must be "pi", "mini" or "standard"`)
		} else {
			cfg.Profile = Profile(v)
			cfg.Limits = limits
		}
	}
	if cfg.Limits == (Limits{}) {
		cfg.Limits = profileLimits[cfg.Profile]
	}

	if v, ok := get("DESKDB_PUBLIC_ORIGIN"); ok {
		if validOrigin(v) {
			cfg.PublicOrigin = strings.TrimRight(v, "/")
		} else {
			bad("DESKDB_PUBLIC_ORIGIN", "must be an absolute origin such as https://db.example.org, without a path")
		}
	} else {
		switch cfg.Env {
		case EnvProduction:
			bad("DESKDB_PUBLIC_ORIGIN", "is required in production")
		case EnvDevelopment:
			cfg.PublicOrigin = "http://localhost:5173"
		}
	}

	if v, ok := get("DESKDB_EXTRA_ORIGINS"); ok {
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if !validOrigin(part) {
				bad("DESKDB_EXTRA_ORIGINS", "entries must be absolute origins such as https://db.example.org")
				continue
			}
			cfg.ExtraOrigins = append(cfg.ExtraOrigins, strings.TrimRight(part, "/"))
		}
	}

	if v, ok := get("DESKDB_TRUSTED_PROXIES"); ok {
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			prefix, err := parsePrefix(part)
			if err != nil {
				bad("DESKDB_TRUSTED_PROXIES", "entries must be IP addresses or CIDR ranges such as 10.0.0.0/8")
				continue
			}
			cfg.TrustedProxies = append(cfg.TrustedProxies, prefix)
		}
	}

	if v, ok := get("DESKDB_DATA_DIR"); ok {
		cfg.DataDir = v
	}
	readAttachmentConfig(&cfg.Attachments, get, bad)
	readSSOConfig(&cfg.SSO, cfg.Env, get, bad)
	readSMTPConfig(&cfg.SMTP, get, bad)
	readBackupConfig(&cfg, get, bad) // #83 backups

	// M5-S08 disk-full guard
	readDiskGuardConfig(&cfg.DiskGuard, get, bad)
	readPGConnConfig(&cfg, get, bad)

	if v, ok := get("DESKDB_JOB_WORKERS"); ok {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 64 {
			bad("DESKDB_JOB_WORKERS", "must be a number between 1 and 64")
		} else {
			cfg.Limits.JobWorkers = n
		}
	}
	// A worker holds a database connection while its job writes; leave most
	// of the pool to requests.
	if cfg.Limits.JobWorkers >= int(cfg.Limits.DBPoolSize) {
		bad("DESKDB_JOB_WORKERS", fmt.Sprintf("must be smaller than the database pool of the %s profile (%d)", cfg.Profile, cfg.Limits.DBPoolSize))
	}

	cfg.SessionIdle = duration(get, bad, "DESKDB_SESSION_IDLE", cfg.SessionIdle)
	cfg.SessionAbsolute = duration(get, bad, "DESKDB_SESSION_ABSOLUTE", cfg.SessionAbsolute)
	cfg.SetupTokenTTL = duration(get, bad, "DESKDB_SETUP_TOKEN_TTL", cfg.SetupTokenTTL)
	cfg.InvitationTTL = duration(get, bad, "DESKDB_INVITATION_TTL", cfg.InvitationTTL)
	cfg.ShutdownTimeout = duration(get, bad, "DESKDB_SHUTDOWN_TIMEOUT", cfg.ShutdownTimeout) // #86 operations
	if v, ok := get("DESKDB_SHUTDOWN_DELAY"); ok {                                           // P5: zero is allowed
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			bad("DESKDB_SHUTDOWN_DELAY", "must be a duration such as 5s, or 0 for none")
		} else {
			cfg.ShutdownDelay = d
		}
	}
	if cfg.InvitationTTL < time.Hour || cfg.InvitationTTL > MaxInvitationTTL {
		bad("DESKDB_INVITATION_TTL", "must be a duration between 1h and 2160h (90 days), such as 168h")
	}
	cfg.BackfillThreshold = DefaultBackfillThreshold
	if v, ok := get("DESKDB_BACKFILL_THRESHOLD"); ok {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			bad("DESKDB_BACKFILL_THRESHOLD", "must be a number of rows, 1 or more")
		} else {
			cfg.BackfillThreshold = n
		}
	}
	if v, ok := get("DESKDB_HISTORY_RETENTION"); ok {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 || (d > 0 && d < time.Hour) {
			bad("DESKDB_HISTORY_RETENTION", "must be 0 (keep forever) or a duration of at least 1h, such as 8760h")
		} else {
			cfg.HistoryRetention = d
		}
	}
	if v, ok := get("DESKDB_AUDIT_RETENTION"); ok {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 || (d > 0 && d < 24*time.Hour) {
			bad("DESKDB_AUDIT_RETENTION", "must be 0 (keep forever) or a duration of at least 24h, such as 8760h")
		} else {
			cfg.AuditRetention = d
			cfg.AuditRetentionSet = true
		}
	}
	if v, ok := get("DESKDB_REGISTRATION"); ok { // #77 admin
		switch v {
		case "closed", "open", "domains":
			cfg.RegistrationMode = v
		default:
			bad("DESKDB_REGISTRATION", `must be "closed", "open" or "domains"`)
		}
	}
	if v, ok := get("DESKDB_AUTO_MIGRATE"); ok { // #85 upgrades
		b, err := strconv.ParseBool(v)
		if err != nil {
			bad("DESKDB_AUTO_MIGRATE", `must be "true" or "false"`)
		}
		cfg.AutoMigrate = b
	}
	if v, ok := get("DESKDB_PG_DUMP"); ok {
		cfg.PgDump = v
	}
	if v, ok := get("DESKDB_PG_RESTORE"); ok {
		cfg.PgRestore = v
	}
	if cfg.SessionIdle > cfg.SessionAbsolute {
		bad("DESKDB_SESSION_IDLE", "must not be longer than DESKDB_SESSION_ABSOLUTE")
	}

	if v, ok := get("DESKDB_LOG_LEVEL"); ok {
		switch v {
		case "debug", "info", "warn", "error":
			cfg.LogLevel = v
		default:
			bad("DESKDB_LOG_LEVEL", `must be "debug", "info", "warn" or "error"`)
		}
	}
	if v, ok := get("DESKDB_LOG_FORMAT"); ok {
		switch v {
		case "json", "text":
			cfg.LogFormat = v
		default:
			bad("DESKDB_LOG_FORMAT", `must be "json" or "text"`)
		}
	}

	if v, ok := get("DESKDB_METRICS_ADDR"); ok {
		if validAddr(v) {
			cfg.MetricsAddr = v
		} else {
			bad("DESKDB_METRICS_ADDR", "must be host:port, for example 127.0.0.1:9090")
		}
	}
	if v, ok := get("DESKDB_METRICS_TOKEN"); ok {
		cfg.MetricsToken = v
	}

	readSecretAndOutboundConfig(&cfg, get, bad)
	readAutomationConfig(&cfg, get, bad)
	readRolesConfig(&cfg, get, bad)       // M5-S09
	readTLSConfig(&cfg, get, bad)         // M5-S16
	readTransportConfig(&cfg, get, bad)   // M5-S14
	readPostQuantumConfig(&cfg, get, bad) // M5-S15
	readPITRConfig(&cfg, get, bad)        // M5-S12, after the transport settings
	readSQLConfig(&cfg, get, bad)         // M6-A15, after the transport settings

	// An unknown variable is almost always a typo in a required setting.
	known := make(map[string]bool)
	for _, k := range KnownKeys() {
		known[k] = true
	}
	for k := range values {
		if strings.HasPrefix(k, "DESKDB_") && !known[k] && k != "DESKDB_TEST_DATABASE_URL" && k != "DESKDB_TEST_SHARD" && !clientKeys[k] {
			bad(k, "is not a recognised setting")
		}
	}

	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	cfg.derive()
	return &cfg, nil
}

func duration(get func(string) (string, bool), bad func(string, string), key string, def time.Duration) time.Duration {
	v, ok := get(key)
	if !ok {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		bad(key, "must be a positive duration such as 15m or 336h")
		return def
	}
	return d
}

func (c *Config) derive() {
	c.SecureCookies = strings.HasPrefix(c.PublicOrigin, "https://")
	if c.SecureCookies {
		c.CookieName = "__Host-deskdb_session"
	} else {
		c.CookieName = "deskdb_session"
	}
	origins := append([]string{c.PublicOrigin}, c.ExtraOrigins...)
	slices.Sort(origins)
	c.AllowedOrigins = slices.Compact(origins)
}

// InsecureOrigin reports that sessions travel without TLS. It is allowed for
// home labs, and the admin interface points it out.
func (c *Config) InsecureOrigin() bool { return !c.SecureCookies }

// MetricsOnMain reports whether /metrics should be mounted on the primary HTTP
// listener. When DESKDB_METRICS_ADDR is set, /metrics is served on that
// dedicated listener instead so public reverse proxies cannot expose it. In
// production without a dedicated address, /metrics is only mounted on the main
// listener when protected by DESKDB_METRICS_TOKEN.
func (c *Config) MetricsOnMain() bool {
	if c.MetricsAddr != "" {
		return false
	}
	return c.Env == EnvDevelopment || c.MetricsToken != ""
}

func validAddr(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

func validOrigin(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == "" && u.User == nil
}

func parsePrefix(s string) (netip.Prefix, error) {
	if strings.Contains(s, "/") {
		return netip.ParsePrefix(s)
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}

// coreKeys are the settings read directly by FromEnviron and the attachment,
// secret and outbound readers. The generated configuration reference
// (scripts/configdoc) is built from KnownKeys, so a key added here appears in
// docs/admin/configuration.md once it has a description there.
var coreKeys = []string{
	"DESKDB_ENV", "DESKDB_ADDR", "DESKDB_DATABASE_URL",
	"DESKDB_PROFILE", "DESKDB_PUBLIC_ORIGIN", "DESKDB_EXTRA_ORIGINS",
	"DESKDB_TRUSTED_PROXIES", "DESKDB_DATA_DIR", "DESKDB_SESSION_IDLE",
	"DESKDB_SESSION_ABSOLUTE", "DESKDB_SETUP_TOKEN_TTL", "DESKDB_INVITATION_TTL", "DESKDB_LOG_LEVEL",
	"DESKDB_LOG_FORMAT", "DESKDB_METRICS_ADDR", "DESKDB_METRICS_TOKEN",
	"DESKDB_ATTACHMENT_BACKEND", "DESKDB_ATTACHMENT_MAX_BYTES",
	"DESKDB_ATTACHMENT_ALLOWED_TYPES", "DESKDB_ATTACHMENT_BLOCKED_TYPES",
	"DESKDB_S3_BUCKET", "DESKDB_S3_ENDPOINT", "DESKDB_S3_REGION",
	"DESKDB_SECRET_KEY", "DESKDB_SECRET_KEY_FILE",
	"DESKDB_OUTBOUND_ALLOWED_NETWORKS", "DESKDB_OUTBOUND_TIMEOUT", "DESKDB_OUTBOUND_MAX_BYTES",
	"DESKDB_HISTORY_RETENTION", "DESKDB_AUDIT_RETENTION", "DESKDB_JOB_WORKERS",
	"DESKDB_REGISTRATION", "DESKDB_SHUTDOWN_TIMEOUT", "DESKDB_SHUTDOWN_DELAY", "DESKDB_AUTO_MIGRATE",
	"DESKDB_BACKFILL_THRESHOLD", "DESKDB_PG_DUMP", "DESKDB_PG_RESTORE",
}

// clientKeys are read by the command-line client (internal/cli), not by the
// server, which must still start when they are set in the same environment.
var clientKeys = map[string]bool{"DESKDB_URL": true, "DESKDB_TOKEN": true, "DESKDB_TOKEN_FILE": true}

// KnownKeys returns every DESKDB_* setting the server recognises, sorted.
func KnownKeys() []string {
	var keys []string
	keys = append(keys, coreKeys...)
	keys = append(keys, smtpKeys...)
	keys = append(keys, BackupKeys...)
	keys = append(keys, diskGuardKeys...) // M5-S08
	keys = append(keys, automationKeys...)
	keys = append(keys, ssoSettings...)
	keys = append(keys, rolesKeys...)       // M5-S09
	keys = append(keys, tlsKeys...)         // M5-S16
	keys = append(keys, transportKeys...)   // M5-S14
	keys = append(keys, postQuantumKeys...) // M5-S15
	keys = append(keys, pitrKeys...)        // M5-S12
	keys = append(keys, sqlKeys...)         // M6-A15
	slices.Sort(keys)
	return slices.Compact(keys)
}
