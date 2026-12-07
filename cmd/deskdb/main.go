// Command deskdb is the complete server in one binary: it serves the web
// app and the JSON API, and holds the operational commands.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/app"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/cli"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/httpx"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/tlsseen"
	"github.com/Delogon/deskdb/internal/upgrade"
)

// version is replaced at release time with -ldflags "-X main.version=...".
var version = "0.0.0-dev"

var usageText = `DeskDB: a database with a spreadsheet-style grid.

Usage:
  deskdb serve        Run the server. Migrations must be applied first.
  deskdb maintain     Run the jobs that need the database owner role (restore drill, audit
                      retention and anchor, collation rebuild), next to serve. Needs
                      DESKDB_OWNER_DATABASE_URL, which serve refuses (docs/OPERATIONS.md)
  deskdb migrate      Apply pending database migrations, after checks and a backup
                      [--backup=PATH | --no-backup] [--yes] [--dry-run] (docs/UPGRADING.md)
  deskdb setup        Show the first-run setup token, if no user exists yet
  deskdb healthcheck  Exit 0 when the local server answers its health check
  deskdb loglevel     Show or change the log levels of the running server:
                      deskdb loglevel [LEVEL] [MODULE=LEVEL ...]  (LEVEL: debug, info, warn, error,
                      or default for a module)
  deskdb config       Print the effective configuration with secrets masked
                      --postgres [--format=conf|flags] prints suggested PostgreSQL settings
  deskdb secret-key   Print a new random key for DESKDB_SECRET_KEY
  deskdb openapi      Write the OpenAPI document to api/openapi.json
  deskdb backup       Write a backup archive (see docs/BACKUP.md)
                      deskdb backup verify [--restore] <archive>  checks an archive, optionally by restoring it
  deskdb restore      Restore a backup archive into an empty database
  deskdb kit          Show or rotate the recovery kit: deskdb kit show | deskdb kit rotate
  deskdb doctor       Print the setup scorecard of the admin panel; exits non-zero when a check fails
  deskdb admin        Account rescue on the running server: deskdb admin reset-2fa <email>
  deskdb audit        Check the audit log's hash chain: deskdb audit verify [--json] [--anchor SEQ:HASH]
  deskdb ballast      Disk-full emergency room: deskdb ballast status | deskdb ballast release
  deskdb pg-tls-init  Make the PostgreSQL certificate of compose.yml (CA and server certificate)
` + usageM6 + usageM7 + `  deskdb version      Print the version

Configuration is read from DESKDB_* environment variables.
`

// usageM7 holds the usage lines of the M7 subcommands: one slot per item, add
// lines only under your own marker.
var usageM7 = strings.Join([]string{
	// M7-D04
	usageDev,

	// M7-D13
	ingestUsage,

	// M7-D15

	// M7-D18
	// (the usage line of "deskdb health" comes with clientUsage: the command is part of internal/cli)

	// M7-D20
}, "")

// usageM6 holds the usage lines of the M6 subcommands: one slot per item, add
// lines only under your own marker.
var usageM6 = strings.Join([]string{
	// M6-A03
	"  deskdb mcp-tools    Write the reference of the MCP tools: deskdb mcp-tools --markdown [-o file]\n",

	// M6-A04
	clientUsage,

	// M6-A12
	// (the usage line comes with clientUsage: the command is part of internal/cli)

	// M6-A17
}, "")

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "deskdb:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usageText)
		return errors.New("missing command")
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "serve":
		return serve(ctx, os.Environ(), stderr)
	case "maintain": // M5 review S1
		return maintain(ctx, os.Environ(), stderr)
	case "migrate":
		return migrate(ctx, rest, os.Environ(), os.Stdin, stdout, stderr)
	case "setup":
		return setup(os.Environ(), stdout)
	case "healthcheck":
		return healthcheck(os.Environ(), stdout)
	case "loglevel":
		return logLevel(rest, os.Environ(), stdout)
	case "config":
		return printConfigArgs(rest, os.Environ(), stdout)
	case "secret-key":
		_, _ = fmt.Fprintln(stdout, secrets.GenerateKey())
		return nil
	case "openapi":
		return writeOpenAPI(rest, os.Environ())
	case "backup": // #78
		return backupCommand(ctx, rest, os.Environ(), stdout, stderr)
	case "restore": // #78
		return restoreCommand(ctx, rest, os.Environ(), os.Stdin, stdout, stderr)
	case "kit": // M5-S03
		return kitCommand(ctx, rest, os.Environ(), stdout)
	case "doctor": // #88
		return doctor(ctx, os.Environ(), stdout)
	case "ballast": // M5-S08
		return ballastCommand(ctx, rest, os.Environ(), stdout)
	case "pg-tls-init": // M5-S14
		return pgTLSInit(rest, stdout)
	case "audit": // M5-S13
		return auditCommand(ctx, rest, os.Environ(), stdout)
	case "admin": // M5-S11
		return adminCommand(ctx, rest, os.Environ(), stdout)
	// M7 subcommands: one slot per item, add cases only under your own marker.
	// M7-D04
	// (dev_seed_large.go has the tag dev: without it devCommand answers as for an unknown command)
	case "dev":
		return devCommand(ctx, rest, os.Environ(), stdout, stderr)

	// M7-D13
	case "ingest":
		return ingestCommand(ctx, rest, stdout, stderr)

	// M7-D15

	// M7-D18
	case "health":
		return clientCommand(ctx, cmd, rest, stdout, stderr)

	// M7-D20

	// M6 subcommands: one slot per item, add cases only under your own marker.
	// M6-A03
	case "mcp-tools":
		return mcpToolsCommand(rest, stdout)

	// M6-A04
	case "login", "logout", "whoami", "bases", "schema", "query", "export", "import":
		return clientCommand(ctx, cmd, rest, stdout, stderr)

	// M6-A12
	case "mcp":
		return clientCommand(ctx, cmd, rest, stdout, stderr)

	// M6-A17
	case "version", "--version", "-v":
		_, _ = fmt.Fprintln(stdout, "deskdb", version)
		return nil
	case "help", "--help", "-h":
		if len(rest) > 0 { // M6-A04: deskdb help <client command>
			if _, ok := cli.HelpText(rest[0]); ok {
				return clientCommand(ctx, "help", rest, stdout, stderr)
			}
		}
		_, _ = fmt.Fprint(stdout, usageText)
		return nil
	default:
		_, _ = fmt.Fprint(stderr, usageText)
		return fmt.Errorf("unknown command %q", cmd)
	}
}

// load reads the configuration and prepares the logger.
func load(environ []string) (*kernel.Config, *slog.Logger, error) {
	cfg, err := kernel.FromEnviron(environ)
	if err != nil {
		return nil, nil, fmt.Errorf("configuration:\n  %w", err)
	}
	log, err := kernel.NewLogger(cfg.LogFormat, cfg.LogLevel)
	if err != nil {
		return nil, nil, err
	}
	slog.SetDefault(log)
	// M5 review S1: a process with the owner role's URL keeps it from other
	// processes of its user.
	if cfg.OwnerDatabaseURL != "" {
		if err := hideFromSameUser(); err != nil {
			log.Warn("could not make the process non-dumpable; processes of the same user can read its environment", "error", err)
		}
	}
	// M5-S15: DESKDB_DATABASE_REQUIRE_HYBRID makes the handshake with the database fail unless it
	// is hybrid, for every command and every connection made through db.Open or db.Connect.
	if cfg.PostQuantum.DatabaseRequireHybrid {
		tlsseen.Default.SetRequire(tlsseen.ClassDatabase, func() bool { return true })
	}
	return cfg, log, nil
}

func serve(ctx context.Context, environ []string, stderr io.Writer) error {
	cfg, _, err := load(environ)
	if err != nil {
		return err
	}
	// M5 review S1: the server holds the runtime role's credentials only.
	if cfg.OwnerDatabaseURL != "" {
		return errOwnerURLInServe
	}
	// Log levels can be changed while the server runs (docs/OPERATIONS.md).
	log, levels, err := kernel.NewControlledLogger(cfg.LogFormat, cfg.LogLevel)
	if err != nil {
		return err
	}
	slog.SetDefault(log)
	preferAppForOOMKiller(log)
	if cfg.InsecureOrigin() {
		log.Warn("the public origin is not https; sessions travel unencrypted. " +
			"Put a TLS reverse proxy in front for anything beyond a trusted network.")
	}

	pool, err := db.Open(ctx, cfg.DatabaseURL, cfg.Limits.DBPoolSize)
	if err != nil {
		return err
	}
	defer pool.Close()
	// Tell `deskdb restore` that a server runs against this database (#85).
	releaseLock, err := backup.HoldServerLock(ctx, pool)
	if err != nil {
		return err
	}
	defer releaseLock()
	log.Info("resource profile", "profile", cfg.Profile, "db_pool", cfg.Limits.DBPoolSize,
		"argon_concurrency", cfg.Limits.ArgonConcurrency, "realtime_connections", cfg.Limits.Connections,
		"job_workers", cfg.Limits.JobWorkers, "import_batch_size", cfg.Limits.ImportBatchSize)
	warnMaxConnections(ctx, pool, log, cfg)

	if err := ensureMigrated(ctx, cfg, log, pool, stderr); err != nil {
		return err
	}

	keyring, _, err := secrets.LoadOrCreate(cfg.SecretKey, cfg.SecretKeyFile, cfg.DataDir) // M5-S03
	if err != nil {
		return fmt.Errorf("configuration:\n  %w", err)
	}
	if cfg.SecretKey == "" && cfg.SecretKeyFile == "" {
		log.Info("the secret key is read from the data directory; keep a copy: `deskdb kit show` prints it with the recovery key",
			"path", secrets.DefaultKeyPath(cfg.DataDir)) // the file's path, never the key
	}
	if err := secrets.Verify(ctx, pool, keyring); err != nil {
		return err
	}
	if keyring != nil {
		if _, err := recovery.Ensure(ctx, pool, keyring); err != nil { // M5-S03
			return fmt.Errorf("recovery key: %w", err)
		}
	}

	// M5 review S1: a role that may do what the owner does runs every job;
	// the runtime role of the split leaves the owner's jobs to `deskdb maintain`.
	role, err := db.InspectRole(ctx, pool)
	if err != nil {
		return err
	}
	process := app.ServeProcess(role)
	if process == app.ProcessServe {
		log.Info("the jobs that need the owner role (restore drill, audit retention and anchor, collation rebuild) run in `deskdb maintain`")
	}

	a, err := app.New(app.Options{Cfg: cfg, Log: log, Pool: pool, Secrets: keyring, Version: version, Levels: levels, Process: process})
	if err != nil {
		return err
	}
	defer a.Close()

	server := httpx.NewServer(cfg, log, version)
	a.Routes(server)
	handler := server.Build(a.SessionMiddleware())

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Background work starts before the first request can arrive, because a
	// realtime connection needs the hub to be running.
	if err := a.Start(ctx); err != nil {
		return err
	}

	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Addr, err)
	}

	var metricsSrv *http.Server
	var metricsLn net.Listener
	if cfg.MetricsAddr != "" {
		metricsMux := http.NewServeMux()
		metricsMux.Handle("/metrics", a.Metrics.Handler(cfg.MetricsToken))
		metricsSrv = &http.Server{
			Handler:           metricsMux,
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       60 * time.Second,
			MaxHeaderBytes:    16 << 10,
			ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		}
		metricsLn, err = net.Listen("tcp", cfg.MetricsAddr)
		if err != nil {
			_ = ln.Close()
			return fmt.Errorf("listen metrics on %s: %w", cfg.MetricsAddr, err)
		}
	}

	logAttrs := []any{
		"addr", ln.Addr().String(), "public_origin", cfg.PublicOrigin,
		"env", cfg.Env, "profile", cfg.Profile, "version", version,
	}
	if metricsLn != nil {
		logAttrs = append(logAttrs, "metrics_addr", metricsLn.Addr().String())
	}
	log.Info("server listening", logAttrs...)
	if _, err := fmt.Fprintln(stderr, ""); err != nil {
		return err
	}

	// `deskdb loglevel` reaches the running server through a socket in the
	// data directory, which only the server's own user can open.
	controlSrv := startControl(cfg, a.Ops, log)

	serveErr := make(chan error, 3)
	// M5-S16: built-in HTTPS (cmd/deskdb/serve_tls.go)
	tlsSrv, err := startTLS(ctx, cfg, log, keyring, a.Alerts, srv, handler, serveErr)
	if err != nil {
		return err
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
	}()
	if metricsSrv != nil {
		go func() {
			if err := metricsSrv.Serve(metricsLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
				serveErr <- fmt.Errorf("metrics: %w", err)
			}
		}()
	}

	// Until the first account exists, the way in is a token in the log.
	if token, err := a.Auth.EnsureSetupToken(ctx); err != nil {
		log.Error("could not prepare the setup token", "err", err)
	} else if token.Token != "" {
		log.Warn("no admin account yet: open the setup page with this token",
			"setup_url", cfg.PublicOrigin+"/setup",
			"token", token.Token,
			"expires", token.Expires)
	}

	select {
	case <-ctx.Done():
		// Stop catching signals: a second Ctrl-C or SIGTERM during a slow
		// shutdown then ends the process at once.
		stop()
		log.Info("shutting down")
	case err := <-serveErr:
		if err != nil {
			return fmt.Errorf("serve: %w", err)
		}
	}

	// Stop in order within the configured time: not ready, drain requests,
	// tell realtime clients to reconnect, let jobs finish, then the deferred
	// closes release the pool (internal/app Shutdown).
	servers := []*http.Server{srv}
	if metricsSrv != nil {
		servers = append(servers, metricsSrv)
	}
	if controlSrv != nil {
		servers = append(servers, controlSrv)
	}
	if tlsSrv != nil { // M5-S16
		servers = append(servers, tlsSrv)
	}
	return a.Shutdown(cfg.ShutdownTimeout, server.Drain, servers...)
}

// migrate applies pending migrations the safe way: it lists them, runs the
// pre-flight checks and offers a backup first (docs/UPGRADING.md).
// ensureMigrated refuses to start the server with pending migrations, unless
// DESKDB_AUTO_MIGRATE is on: then it upgrades the database first, after a
// backup. It also refuses a database that is newer than this build.
func ensureMigrated(ctx context.Context, cfg *kernel.Config, log *slog.Logger, pool *pgxpool.Pool, stderr io.Writer) error {
	migrations, err := db.LoadMigrations()
	if err != nil {
		return err
	}
	var pending []db.Migration
	if started, err := migrationsStarted(ctx, pool); err != nil {
		return err
	} else if started {
		pending, err = migrations.Status(ctx, pool)
		if err != nil {
			return fmt.Errorf("%w\nDo not downgrade: run a DeskDB version that is at least as new as the database, or restore a backup (docs/UPGRADING.md)", err)
		}
	} else {
		pending = migrations.All()
	}
	if len(pending) == 0 {
		return nil
	}
	if !cfg.AutoMigrate {
		names := make([]string, len(pending))
		for i, m := range pending {
			names[i] = fmt.Sprintf("%d (%s)", m.Version, m.Name)
		}
		return fmt.Errorf("%d database migration(s) not applied: %s\n"+
			"Run `deskdb migrate` (it lists the changes, checks the database and offers a backup), "+
			"or set DESKDB_AUTO_MIGRATE=true to let the server migrate itself, after a backup, at start-up",
			len(pending), strings.Join(names, ", "))
	}
	// M5 review S1: serve connects as the runtime role, which may not change
	// the schema. `deskdb maintain` (as the owner) applies them instead.
	if role, err := db.InspectRole(ctx, pool); err == nil && !role.Superuser && !role.OwnsSchema {
		return fmt.Errorf("%d database migration(s) not applied, and %s may not apply them: "+
			"`deskdb maintain` applies them at its start when DESKDB_AUTO_MIGRATE=true is in its environment, "+
			"or run `deskdb migrate` with DESKDB_OWNER_DATABASE_URL (docs/UPGRADING.md)", len(pending), role.User)
	}
	log.Info("DESKDB_AUTO_MIGRATE is on: upgrading the database before start", "pending", len(pending))
	eng := engineOn(pool, cfg)
	eng.Log = log
	_, err = upgrade.Run(ctx, upgrade.Options{
		Pool: pool, Engine: eng, DataDir: cfg.DataDir, Log: log, Out: stderr, Yes: true,
		KeySource: upgradeKeys(cfg, pool), // M5-S04
	})
	return err
}

// migrationsStarted reports whether the migration log exists at all: a new
// database has no deskdb schema yet.
func migrationsStarted(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	var present bool
	err := pool.QueryRow(ctx, `SELECT to_regclass('deskdb.schema_migrations') IS NOT NULL`).Scan(&present)
	return present, err
}

func migrate(ctx context.Context, args []string, environ []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	backupPath := fs.String("backup", "", "write the pre-upgrade backup to this file")
	noBackup := fs.Bool("no-backup", false, "do not take a backup first")
	yes := fs.Bool("yes", false, "do not ask; take a backup to the default directory unless --backup or --no-backup is given")
	dryRun := fs.Bool("dry-run", false, "run the migrations in a transaction and roll it back")
	credentials := fs.String("credentials-file", "", "when a superuser connection is converted to the database roles, write the new connection URLs to this file (mode 0600) instead of printing them")
	rest, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("migrate takes no arguments, got %q", rest[0])
	}
	if *backupPath != "" && *noBackup {
		return errors.New("--backup and --no-backup contradict each other")
	}

	// The owner's URL is all `migrate` needs (D2 of the M5 drill).
	cfg, log, err := load(withOwnerURL(environ))
	if err != nil {
		return err
	}
	// M5-S09: a superuser connection is converted to the database roles first.
	if cfg, err = convertSuperuser(ctx, cfg, *dryRun, *credentials, stdout); err != nil {
		return err
	}
	pool, err := db.Open(ctx, cfg.AdminDatabaseURL(), 2)
	if err != nil {
		return err
	}
	defer pool.Close()

	in := bufio.NewReader(stdin)
	eng := engineOn(pool, cfg)
	eng.Log = log
	_, err = upgrade.Run(ctx, upgrade.Options{
		Pool: pool, Engine: eng, DataDir: cfg.DataDir, Log: log, Out: stdout,
		BackupPath: *backupPath, NoBackup: *noBackup, Yes: *yes, DryRun: *dryRun,
		KeySource: upgradeKeys(cfg, pool), // M5-S04
		Confirm: func(question string, defaultYes bool) (bool, error) {
			hint := " [y/N] "
			if defaultYes {
				hint = " [Y/n] "
			}
			_, _ = fmt.Fprint(stdout, question+hint)
			line, rerr := in.ReadString('\n')
			if rerr != nil && line == "" {
				return false, errors.New("no answer on standard input: pass --yes to answer yes to everything")
			}
			switch strings.ToLower(strings.TrimSpace(line)) {
			case "":
				return defaultYes, nil
			case "y", "yes":
				return true, nil
			default:
				return false, nil
			}
		},
	})
	return err
}

// setup prints the first-run token, or says that setup is already complete.
func setup(environ []string, stdout io.Writer) error {
	cfg, _, err := load(environ)
	if err != nil {
		return err
	}
	pool, err := db.Open(context.Background(), cfg.DatabaseURL, 1)
	if err != nil {
		return err
	}
	defer pool.Close()

	svc, err := auth.New(cfg, pool)
	if err != nil {
		return err
	}
	needs, err := svc.NeedsSetup(context.Background())
	if err != nil {
		return err
	}
	if !needs {
		_, _ = fmt.Fprintln(stdout, "Setup is complete: an admin account already exists.")
		return nil
	}
	token, err := svc.EnsureSetupToken(context.Background())
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "No admin account exists yet.\n\n"+
		"Open %s/setup and enter this token:\n\n    %s\n\n"+
		"It expires at %s. Run `deskdb setup` again to get a new one.\n",
		cfg.PublicOrigin, token.Token, token.Expires.Format(time.RFC3339))
	return nil
}

// warnMaxConnections logs a warning when the connected Postgres cannot serve
// the pool plus headroom (#81). It never stops the start.
func warnMaxConnections(ctx context.Context, pool interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, log *slog.Logger, cfg *kernel.Config) {
	var maxConns, reserved int
	err := pool.QueryRow(ctx, `SELECT current_setting('max_connections')::int,
		current_setting('superuser_reserved_connections')::int`).Scan(&maxConns, &reserved)
	if err != nil {
		log.Debug("could not read max_connections", "error", err)
		return
	}
	if msg := maxConnectionsWarning(cfg, maxConns, reserved); msg != "" {
		log.Warn(msg, "max_connections", maxConns, "profile", cfg.Profile, "db_pool", cfg.Limits.DBPoolSize,
			"suggested", kernel.PostgresMaxConnections(cfg.Profile),
			"hint", "run `deskdb config --postgres` for suggested settings")
	}
}

// maxConnectionsWarning returns the warning for a Postgres whose usable
// connections do not cover the pool plus headroom, or "".
func maxConnectionsWarning(cfg *kernel.Config, maxConns, reserved int) string {
	need := int(cfg.Limits.DBPoolSize) + kernel.ConnectionHeadroom
	if maxConns-reserved >= need {
		return ""
	}
	return fmt.Sprintf("PostgreSQL max_connections (%d, %d reserved) is below the database pool (%d) plus headroom (%d); connections may be refused under load",
		maxConns, reserved, cfg.Limits.DBPoolSize, kernel.ConnectionHeadroom)
}

// maskedConfig is the configuration as shown by `deskdb config`.
type maskedConfig struct {
	Env             string   `json:"env"`
	Addr            string   `json:"addr"`
	Profile         string   `json:"profile"`
	PublicOrigin    string   `json:"publicOrigin"`
	ExtraOrigins    []string `json:"extraOrigins,omitempty"`
	TrustedProxies  []string `json:"trustedProxies,omitempty"`
	DataDir         string   `json:"dataDir"`
	SessionIdle     string   `json:"sessionIdle"`
	SessionAbsolute string   `json:"sessionAbsolute"`
	InvitationTTL   string   `json:"invitationTtl"`
	// HistoryRetention is "forever" when record history is never pruned.
	HistoryRetention string `json:"historyRetention"`
	// AuditRetention is "forever" when audit events are never pruned.
	AuditRetention string `json:"auditRetention"`
	LogLevel       string `json:"logLevel"`
	LogFormat      string `json:"logFormat"`
	MetricsAddr    string `json:"metricsAddr,omitempty"`
	MetricsToken   string `json:"metricsToken,omitempty"`
	SecureCookies  bool   `json:"secureCookies"`
	DatabaseURL    string `json:"databaseUrl"`
	SecretKey      string `json:"secretKey,omitempty"`
	SecretKeyFile  string `json:"secretKeyFile,omitempty"`
	Outbound       struct {
		AllowedNetworks []string `json:"allowedNetworks,omitempty"`
		Timeout         string   `json:"timeout"`
		MaxBytes        int64    `json:"maxBytes"`
	} `json:"outbound"`
	// Single sign-on: which providers are on, never their secrets.
	SignInProviders   []string `json:"signInProviders,omitempty"`
	SSOAllowedDomains []string `json:"ssoAllowedDomains,omitempty"`
	SSOLinkByEmail    bool     `json:"ssoLinkByEmail,omitempty"`
	ProxyAuthNetworks []string `json:"proxyAuthNetworks,omitempty"`
	JobWorkers        int      `json:"jobWorkers"`
	// Limits is what the profile sets (#81).
	Limits map[string]int `json:"limits"`
	SMTP   *maskedSMTP    `json:"smtp"`
}

// maskedSMTP is the mail configuration as shown by `deskdb config`. It is
// null when no SMTP server is configured.
type maskedSMTP struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	TLS      string `json:"tls"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	From     string `json:"from"`
}

func describe(cfg *kernel.Config) maskedConfig {
	out := maskedConfig{
		Env:              string(cfg.Env),
		Addr:             cfg.Addr,
		Profile:          string(cfg.Profile),
		PublicOrigin:     cfg.PublicOrigin,
		ExtraOrigins:     cfg.ExtraOrigins,
		DataDir:          cfg.DataDir,
		SessionIdle:      cfg.SessionIdle.String(),
		SessionAbsolute:  cfg.SessionAbsolute.String(),
		InvitationTTL:    cfg.InvitationTTL.String(),
		HistoryRetention: "forever",
		AuditRetention:   "forever",
		LogLevel:         cfg.LogLevel,
		LogFormat:        cfg.LogFormat,
		MetricsAddr:      cfg.MetricsAddr,
		SecureCookies:    cfg.SecureCookies,
		DatabaseURL:      kernel.MaskDatabaseURL(cfg.DatabaseURL),
		JobWorkers:       cfg.Limits.JobWorkers,
		Limits: map[string]int{
			"dbPoolSize": int(cfg.Limits.DBPoolSize), "argonConcurrency": cfg.Limits.ArgonConcurrency,
			"realtimeConnections": cfg.Limits.Connections, "importBatchSize": cfg.Limits.ImportBatchSize,
		},
	}
	if cfg.HistoryRetention > 0 {
		out.HistoryRetention = cfg.HistoryRetention.String()
	}
	if cfg.AuditRetention > 0 {
		out.AuditRetention = cfg.AuditRetention.String()
	}
	if cfg.SMTP.Configured() {
		out.SMTP = &maskedSMTP{
			Host: cfg.SMTP.Host, Port: cfg.SMTP.Port, TLS: cfg.SMTP.TLS,
			User: cfg.SMTP.User, From: cfg.SMTP.From,
		}
		if cfg.SMTP.Password != "" {
			out.SMTP.Password = "REDACTED"
		}
	}
	if cfg.MetricsToken != "" {
		out.MetricsToken = "REDACTED"
	}
	for _, p := range cfg.TrustedProxies {
		out.TrustedProxies = append(out.TrustedProxies, p.String())
	}
	if cfg.SecretKey != "" {
		out.SecretKey = "REDACTED"
	}
	out.SecretKeyFile = cfg.SecretKeyFile
	for _, p := range cfg.Outbound.AllowedNetworks {
		out.Outbound.AllowedNetworks = append(out.Outbound.AllowedNetworks, p.String())
	}
	out.Outbound.Timeout = cfg.Outbound.Timeout.String()
	out.Outbound.MaxBytes = cfg.Outbound.MaxBytes
	for _, p := range cfg.SSO.Providers {
		out.SignInProviders = append(out.SignInProviders, p.ID+" ("+p.Issuer+")")
	}
	out.SSOAllowedDomains = cfg.SSO.AllowedDomains
	out.SSOLinkByEmail = cfg.SSO.LinkByEmail
	for _, p := range cfg.SSO.Proxy.Networks {
		out.ProxyAuthNetworks = append(out.ProxyAuthNetworks, p.String())
	}
	return out
}

func printConfig(environ []string, stdout io.Writer) error {
	return printConfigArgs(nil, environ, stdout)
}

// printConfigArgs is printConfig with the flags of `deskdb config`.
func printConfigArgs(args []string, environ []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("config", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	postgres := fs.Bool("postgres", false, "print suggested PostgreSQL settings for the active profile")
	format := fs.String("format", "conf", "output format of --postgres: conf or flags")
	walMode := fs.String("wal-compression", "auto", "wal_compression of --postgres: auto (best the server supports), on, off, pglz, lz4 or zstd")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	cfg, _, err := load(environ)
	if err != nil {
		return err
	}
	if *postgres {
		wal, werr := walCompressionFor(context.Background(), *walMode, cfg.DatabaseURL, os.Stderr)
		if werr != nil {
			return werr
		}
		switch *format {
		case "conf":
			_, err = io.WriteString(stdout, kernel.PostgresConf(cfg.Profile, wal))
		case "flags":
			_, err = io.WriteString(stdout, kernel.PostgresFlags(cfg.Profile, wal))
		default:
			err = fmt.Errorf("config: --format must be conf or flags, not %q", *format)
		}
		return err
	}
	if _, err := secrets.Load(cfg.SecretKey, cfg.SecretKeyFile); err != nil {
		return fmt.Errorf("configuration:\n  %w", err)
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(describe(cfg))
}

func writeOpenAPI(args []string, environ []string) error {
	fs := flag.NewFlagSet("openapi", flag.ContinueOnError)
	out := fs.String("o", "api/openapi.json", "output file")
	if err := fs.Parse(args); err != nil {
		return err
	}

	// The document depends on the configuration only for the public origin
	// and the cookie name, so a missing database is not an error here.
	cfg, _, err := load(environ)
	if err != nil {
		fallback := kernel.Defaults()
		fallback.Env = kernel.EnvDevelopment
		fallback.PublicOrigin = "http://localhost"
		fallback.SecureCookies = false
		fallback.CookieName = "deskdb_session"
		cfg = &fallback
	}

	server := httpx.NewServer(cfg, slog.Default(), version)
	if err := buildDocument(server, cfg); err != nil {
		return err
	}
	doc, err := server.API().OpenAPI().MarshalJSON()
	if err != nil {
		return fmt.Errorf("marshal OpenAPI document: %w", err)
	}
	var pretty map[string]any
	if err := json.Unmarshal(doc, &pretty); err != nil {
		return fmt.Errorf("decode OpenAPI document: %w", err)
	}
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(pretty); err != nil {
		return fmt.Errorf("encode OpenAPI document: %w", err)
	}
	if err := os.WriteFile(*out, []byte(buf.String()), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", *out, err)
	}
	return nil
}

// buildDocument registers the routes without a database.
func buildDocument(server *httpx.Server, cfg *kernel.Config) error {
	a, err := app.New(app.Options{Cfg: cfg, Log: slog.Default()})
	if err != nil {
		return err
	}
	a.Routes(server)
	return nil
}

func healthcheck(environ []string, stdout io.Writer) error {
	addr := "127.0.0.1:8080"
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, "DESKDB_ADDR="); ok && strings.TrimSpace(v) != "" {
			addr = strings.TrimSpace(v)
		}
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("DESKDB_ADDR must be host:port")
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		return fmt.Errorf("server at %s does not answer: %w", net.JoinHostPort(host, port), err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("server at %s answered %s", net.JoinHostPort(host, port), resp.Status)
	}
	_, _ = fmt.Fprintln(stdout, "healthy")
	return nil
}
