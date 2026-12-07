//go:build dev

package main

// The development commands of the scale rig (M7-D04, docs/SCALE.md). They
// exist only in a build made with `-tags dev`: the release binary has neither
// the generator nor the harness.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/app"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/testutil/bigdata"
)

func init() {
	// The restore drill makes its scratch database from template0, which has no
	// uuidv7() on a PostgreSQL older than 18: the rig may name a template that
	// has the polyfill (scripts/scale/run.sh). A development build only.
	if t := os.Getenv("SCALE_RIG_SCRATCH_TEMPLATE"); t != "" {
		scratchTemplate = t
	}
}

const usageDev = "  deskdb dev          Development build only: deskdb dev seed-large | scale-run (docs/SCALE.md)\n"

func devCommand(ctx context.Context, args, environ []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: deskdb dev seed-large --shape orders --records N --out manifest.json | deskdb dev scale-run --manifest manifest.json --url URL")
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch args[0] {
	case "seed-large":
		return seedLarge(ctx, args[1:], environ, stdout, stderr)
	case "scale-run":
		return scaleRun(ctx, args[1:], environ, stdout, stderr)
	}
	return fmt.Errorf("unknown dev command %q", args[0])
}

// seedLarge makes the first account, a base and a large table in an empty,
// migrated database, and writes the manifest the harness reads.
func seedLarge(ctx context.Context, args, environ []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("dev seed-large", flag.ContinueOnError)
	fs.SetOutput(stderr)
	shape := fs.String("shape", "orders", "readings, orders, organisation, articles, telemetry or events")
	records := fs.Int64("records", 100_000, "records in the main table")
	seed := fs.Int64("seed", 1, "seed: the same seed makes the same data")
	out := fs.String("out", "scale-manifest.json", "file the manifest is written to (mode 0600: it holds an access token)")
	parallel := fs.Int("parallel", 0, "connections that COPY at once (default: the processors, at most 4)")
	noVacuum := fs.Bool("no-vacuum", false, "skip VACUUM ANALYZE after loading")
	width := fs.String("partition-width", "month", "telemetry: the partition width of the time series (day, week, month or year)")
	rest, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("seed-large takes no arguments, got %q", rest[0])
	}
	sh, err := bigdata.ParseShape(*shape)
	if err != nil {
		return err
	}

	cfg, log, err := load(environ)
	if err != nil {
		return err
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL, max(cfg.Limits.DBPoolSize, 8))
	if err != nil {
		return err
	}
	defer pool.Close()
	var maintenance *pgxpool.Pool
	if cfg.OwnerDatabaseURL != "" {
		if maintenance, err = db.Open(ctx, cfg.OwnerDatabaseURL, 2); err != nil {
			return err
		}
		defer maintenance.Close()
	}
	keyring, _, err := secrets.LoadOrCreate(cfg.SecretKey, cfg.SecretKeyFile, cfg.DataDir)
	if err != nil {
		return fmt.Errorf("configuration:\n  %w", err)
	}
	role, err := db.InspectRole(ctx, pool)
	if err != nil {
		return err
	}
	a, err := app.New(app.Options{Cfg: cfg, Log: log, Pool: pool, Secrets: keyring, Version: version, Process: app.ServeProcess(role)})
	if err != nil {
		return err
	}
	defer a.Close()

	logf := func(format string, args ...any) {
		_, _ = fmt.Fprintf(stderr, time.Now().Format("15:04:05 ")+format+"\n", args...)
	}
	acc, err := bigdata.Bootstrap(ctx, a, pool, "", "")
	if err != nil {
		return err
	}
	m, err := bigdata.Seed(ctx, a, acc, bigdata.Options{
		Pool: pool, Shape: sh, Records: *records, Seed: *seed, Parallel: *parallel, NoVacuum: *noVacuum, PartitionWidth: *width,
		Maintenance: maintenance, Log: logf,
	})
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, raw, 0o600); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "%s: %d %s records, loaded in %.1f s, the COPY at %.0f records per second; manifest %s\n",
		sh, *records, m.Main, m.LoadSeconds, m.RecordsPerSecond, *out)
	return nil
}

// scaleRun runs the harness against a running server.
func scaleRun(ctx context.Context, args, environ []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("dev scale-run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	manifest := fs.String("manifest", "scale-manifest.json", "the manifest of seed-large")
	url := fs.String("url", "http://127.0.0.1:8080", "address of the running server")
	origin := fs.String("origin", "", "the server's public origin (default: --url)")
	pid := fs.Int("pid", 0, "process id of the server, whose memory is sampled")
	pidFile := fs.String("pid-file", "", "a file holding the server's process id, read before every operation (a supervisor that restarts the server writes it)")
	repeats := fs.Int("repeats", 7, "runs of a fast operation")
	page := fs.Int("page", 100, "page size of the lists")
	only := fs.String("only", "", "run only the operations starting with one of these (comma separated)")
	skip := fs.String("skip", "", "skip the operations starting with one of these (comma separated)")
	jsonOut := fs.String("json", "", "write the report as JSON to this file")
	mdOut := fs.String("md", "", "write the report as a Markdown table to this file (default: standard output)")
	info := fs.String("info", "", "free text for the report, key=value pairs separated by semicolons (profile=pi;postgres=16)")
	limitsFile := fs.String("limits", "", "a file of limits (lines \"operation-prefix milliseconds\"): exit non-zero when a median is above its limit or an operation failed")
	restoreBin := fs.String("restore-bin", "", "deskdb binary that measures restore (needs --restore-url)")
	restoreURL := fs.String("restore-url", "", "owner URL of an empty database to restore the backup into")
	restoreAdmin := fs.String("restore-admin-url", "", "URL of a superuser's maintenance database, to empty the restore database between runs")
	profile := fs.String("profile", "standard", "standard or pi: the pace of the requests that run next to a heavy job")
	ingestRecords := fs.Int64("ingest-records", 200_000, "telemetry: readings the ingest operation sends")
	embedDims := fs.Int("embed-dims", 256, "articles: dimensions of the fake embedding model")
	meaningMax := fs.Int64("meaning-max", 1_000_000, "articles: search by meaning is measured up to this many records")
	largeRows := fs.Int64("large-rows", 0, "set storage.large_rows to this before the run (0: leave it), for sizes below the default")
	meaning := fs.Bool("meaning", false, "articles: measure search by meaning (the database has pgvector in the schema deskdb_ext)")
	heavyTimeout := fs.Duration("heavy-timeout", 3*time.Hour, "the longest wait for one heavy job")
	rest, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("scale-run takes no arguments, got %q", rest[0])
	}
	raw, err := os.ReadFile(*manifest)
	if err != nil {
		return err
	}
	var m bigdata.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("read %s: %w", *manifest, err)
	}
	opt := bigdata.HarnessOptions{
		URL: strings.TrimRight(*url, "/"), Origin: *origin, PID: *pid, PIDFile: *pidFile, Repeats: *repeats, PageSize: *page,
		Only: splitList(*only), Skip: splitList(*skip), Info: map[string]string{},
		Log: func(format string, args ...any) {
			_, _ = fmt.Fprintf(stderr, time.Now().Format("15:04:05 ")+format+"\n", args...)
		},
	}
	for _, kv := range strings.Split(*info, ";") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			opt.Info[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	if *restoreBin != "" {
		if *restoreURL == "" {
			return errors.New("--restore-bin needs --restore-url")
		}
		opt.Restore = &bigdata.RestoreOptions{
			Bin:     *restoreBin,
			Environ: append(filterEnv(environ), "DESKDB_OWNER_DATABASE_URL="+*restoreURL, "DESKDB_DATABASE_URL="+*restoreURL),
			Reset: func(ctx context.Context) error {
				return bigdata.EmptyDatabase(ctx, *restoreAdmin, *restoreURL)
			},
		}
	}
	opt.M7 = bigdata.M7Options{
		Profile: *profile, IngestRecords: *ingestRecords, EmbedDims: *embedDims, MeaningMaxRecords: *meaningMax, HeavyTimeout: *heavyTimeout, Meaning: *meaning,
	}
	// The M7 operations read job states and queue the jobs that DeskDB queues
	// on a timer: they need the application's database.
	if url := envValue(environ, "DESKDB_DATABASE_URL"); url != "" {
		pool, err := db.Open(ctx, url, 4)
		if err != nil {
			return err
		}
		defer pool.Close()
		opt.M7.DB = pool
		if *restoreBin != "" {
			opt.M7.Drill = &bigdata.DrillOptions{Bin: *restoreBin, Environ: environ}
		}
	}
	h, err := bigdata.NewHarness(&m, opt)
	if err != nil {
		return err
	}
	if *largeRows > 0 {
		if err := h.SetInstanceSetting(ctx, "storage.large_rows", *largeRows); err != nil {
			return err
		}
	}
	rep, runErr := h.Run(ctx)
	if rep != nil {
		if *jsonOut != "" {
			data, _ := json.MarshalIndent(rep, "", "  ")
			if err := os.WriteFile(*jsonOut, data, 0o644); err != nil {
				return err
			}
		}
		md := rep.Markdown()
		if *mdOut != "" {
			if err := os.WriteFile(*mdOut, []byte(md), 0o644); err != nil {
				return err
			}
		} else {
			_, _ = fmt.Fprint(stdout, md)
		}
	}
	if runErr != nil {
		return runErr
	}
	var limits []bigdata.Limit
	if *limitsFile != "" {
		text, err := os.ReadFile(*limitsFile)
		if err != nil {
			return err
		}
		if limits, err = bigdata.ParseLimits(string(text)); err != nil {
			return fmt.Errorf("%s: %w", *limitsFile, err)
		}
	}
	if bad := rep.Check(limits); len(bad) > 0 && *limitsFile != "" {
		return fmt.Errorf("the scale guard failed:\n  %s", strings.Join(bad, "\n  "))
	}
	return nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// filterEnv drops the database settings of the environment: the restore
// command gets its own.
func filterEnv(environ []string) []string {
	var out []string
	for _, kv := range environ {
		if strings.HasPrefix(kv, "DESKDB_DATABASE_URL=") || strings.HasPrefix(kv, "DESKDB_OWNER_DATABASE_URL=") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// envValue is the value of a variable of an environment list.
func envValue(environ []string, key string) string {
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return ""
}
