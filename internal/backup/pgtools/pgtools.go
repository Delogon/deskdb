// Package pgtools runs the PostgreSQL client programs pg_dump and pg_restore
// for the backup engine (docs/BACKUP.md). The programs must be of the same
// major version as the server or newer; Check says when they are not.
//
// Credentials never appear on a command line: the connection string passed to
// the programs carries no password, which goes in the PGPASSWORD environment
// variable of the child process only.
package pgtools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
)

// ErrNotFound means pg_dump or pg_restore could not be found.
var ErrNotFound = errors.New("pgtools: pg_dump or pg_restore not found")

// ErrTooOld means the client programs are older than the server's major
// version, which pg_dump refuses.
var ErrTooOld = errors.New("pgtools: pg_dump is older than the PostgreSQL server")

// Error carries a message for the operator and matches one of the sentinel
// errors with errors.Is.
type Error struct {
	Kind error
	Msg  string
}

func (e *Error) Error() string { return e.Msg }
func (e *Error) Unwrap() error { return e.Kind }

// Tools locates and runs the client programs.
type Tools struct {
	// PgDump and PgRestore are paths; empty means look them up in PATH
	// (DESKDB_PG_DUMP, DESKDB_PG_RESTORE).
	PgDump, PgRestore string
	// PgAmcheck is the path of pg_amcheck; empty means the directory of
	// pg_dump, then PATH (restore verification, M5-S06).
	PgAmcheck string
	// DatabaseURL is the server to talk to (DESKDB_DATABASE_URL).
	DatabaseURL string

	// serverMajor replaces the query of the server's version; tests set it.
	serverMajor func(ctx context.Context) (int, error)
}

// FromConfig is the programs of a configuration, talking to its database.
func FromConfig(cfg *kernel.Config) *Tools {
	return &Tools{PgDump: cfg.PgDump, PgRestore: cfg.PgRestore, DatabaseURL: cfg.DatabaseURL}
}

// Info describes the programs found.
type Info struct {
	PgDumpPath, PgRestorePath string
	// ClientMajor is the programs' major version (the lower of the two),
	// ServerMajor the server's.
	ClientMajor, ServerMajor int
}

// Check finds both programs and compares their major version with the
// server's. It returns ErrNotFound or ErrTooOld (wrapped, with a message an
// operator can act on) when they cannot be used. When the programs are too
// old the Info is returned as well, so that callers can show the versions.
func (t *Tools) Check(ctx context.Context) (*Info, error) {
	return t.CheckAgainst(ctx, 0)
}

// CheckAgainst is Check for a caller that knows the server's major version
// already; zero asks the server.
func (t *Tools) CheckAgainst(ctx context.Context, serverMajor int) (*Info, error) {
	dump, err := t.find("pg_dump", t.PgDump, "DESKDB_PG_DUMP")
	if err != nil {
		return nil, err
	}
	restore, err := t.find("pg_restore", t.PgRestore, "DESKDB_PG_RESTORE")
	if err != nil {
		return nil, err
	}
	dumpMajor, err := programMajor(ctx, dump)
	if err != nil {
		return nil, err
	}
	restoreMajor, err := programMajor(ctx, restore)
	if err != nil {
		return nil, err
	}
	server := serverMajor
	if server == 0 {
		if server, err = t.serverMajorVersion(ctx); err != nil {
			return nil, err
		}
	}
	info := &Info{PgDumpPath: dump, PgRestorePath: restore, ClientMajor: min(dumpMajor, restoreMajor), ServerMajor: server}
	for _, p := range []struct {
		name  string
		major int
	}{{"pg_dump", dumpMajor}, {"pg_restore", restoreMajor}} {
		if p.major < server {
			return info, &Error{
				Kind: ErrTooOld,
				Msg: fmt.Sprintf("%s is version %d but the PostgreSQL server is version %d; install the PostgreSQL %d client or point DESKDB_PG_DUMP and DESKDB_PG_RESTORE at it (see INSTALL.md)",
					p.name, p.major, server, server),
			}
		}
	}
	return info, nil
}

// find resolves a program: an explicit path must be an executable file,
// otherwise PATH is searched.
func (t *Tools) find(name, configured, envName string) (string, error) {
	if configured != "" {
		st, err := os.Stat(configured)
		if err != nil || st.IsDir() {
			return "", &Error{Kind: ErrNotFound, Msg: fmt.Sprintf("%s=%q is not a program (%s not found); fix the path or install the PostgreSQL client (see INSTALL.md)", envName, configured, name)}
		}
		if st.Mode().Perm()&0o111 == 0 {
			return "", &Error{Kind: ErrNotFound, Msg: fmt.Sprintf("%s=%q is not executable", envName, configured)}
		}
		return configured, nil
	}
	p, err := exec.LookPath(name)
	if err != nil {
		return "", &Error{Kind: ErrNotFound, Msg: fmt.Sprintf("%s not found in PATH; install the PostgreSQL client (postgresql-client-19) or set %s to its path (see INSTALL.md)", name, envName)}
	}
	return p, nil
}

var versionRE = regexp.MustCompile(`\(PostgreSQL\)\s+(\d+)`)

// parseMajor reads the major version from "pg_dump (PostgreSQL) 19.1 (...)".
// Development builds ("19devel", "19beta2") count as their major version.
func parseMajor(out string) (int, error) {
	m := versionRE.FindStringSubmatch(out)
	if m == nil {
		return 0, fmt.Errorf("pgtools: cannot read a version from %q", strings.TrimSpace(out))
	}
	return strconv.Atoi(m[1])
}

func programMajor(ctx context.Context, path string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Stdout = &out
	errBuf := &boundedBuffer{max: maxStderr}
	cmd.Stderr = errBuf
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("pgtools: %s --version: %w%s", path, err, errBuf.suffix())
	}
	major, err := parseMajor(out.String())
	if err != nil {
		return 0, fmt.Errorf("pgtools: %s: %w", path, err)
	}
	return major, nil
}

func (t *Tools) serverMajorVersion(ctx context.Context) (int, error) {
	if t.serverMajor != nil {
		return t.serverMajor(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, err := db.Connect(ctx, t.DatabaseURL)
	if err != nil {
		return 0, fmt.Errorf("pgtools: reading the server version: %w", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	var num string
	if err := conn.QueryRow(ctx, "SHOW server_version_num").Scan(&num); err != nil {
		return 0, fmt.Errorf("pgtools: reading the server version: %w", err)
	}
	n, err := strconv.Atoi(num)
	if err != nil {
		return 0, fmt.Errorf("pgtools: server_version_num %q: %w", num, err)
	}
	return n / 10000, nil
}

// libpqEnv maps connection parameters in a URL's query to the environment
// variables libpq reads. The child gets a URL without any query, so nothing
// that pgx alone understands (pool_max_conns and the like) reaches the
// programs. Parameters with no environment variable are dropped.
var libpqEnv = map[string]string{
	"host": "PGHOST", "port": "PGPORT", "user": "PGUSER", "dbname": "PGDATABASE", "password": "PGPASSWORD",
	"sslmode": "PGSSLMODE", "sslrootcert": "PGSSLROOTCERT", "sslcert": "PGSSLCERT", "sslkey": "PGSSLKEY",
	"sslcrl": "PGSSLCRL", "sslsni": "PGSSLSNI", "sslcompression": "PGSSLCOMPRESSION",
	"sslminprotocolversion": "PGSSLMINPROTOCOLVERSION", "sslmaxprotocolversion": "PGSSLMAXPROTOCOLVERSION",
	"connect_timeout": "PGCONNECT_TIMEOUT", "application_name": "PGAPPNAME", "options": "PGOPTIONS",
	"target_session_attrs": "PGTARGETSESSIONATTRS", "channel_binding": "PGCHANNELBINDING",
	"service": "PGSERVICE", "passfile": "PGPASSFILE", "gssencmode": "PGGSSENCMODE", "krbsrvname": "PGKRBSRVNAME",
}

// connection returns the connection string for the programs, which has no
// password and no query, and the environment entries that replace them.
func (t *Tools) connection() (string, []string, error) {
	u, err := url.Parse(t.DatabaseURL)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		// Never echo the URL: it carries the password.
		return "", nil, errors.New("pgtools: the database URL is not a postgres:// URL")
	}
	env := map[string]string{}
	if pw, ok := u.User.Password(); ok {
		env["PGPASSWORD"] = pw
	}
	for k, vs := range u.Query() {
		if name := libpqEnv[strings.ToLower(k)]; name != "" && len(vs) > 0 {
			env[name] = vs[len(vs)-1]
		}
	}
	if u.User != nil {
		u.User = url.User(u.User.Username())
	}
	u.RawQuery = ""
	u.ForceQuery = false
	var list []string
	for k, v := range env {
		list = append(list, k+"="+v)
	}
	return u.String(), list, nil
}

// Quote returns an identifier as pg_dump's pattern syntax wants it: in double
// quotes, so that neither case nor wildcards change its meaning.
func Quote(ident string) string { return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"` }

// maxStderr bounds the standard error kept for an error message.
const maxStderr = 8 << 10

// boundedBuffer keeps the first max bytes written and counts the rest.
type boundedBuffer struct {
	mu      sync.Mutex
	max     int
	buf     bytes.Buffer
	dropped int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	room := min(b.max-b.buf.Len(), len(p))
	if room > 0 {
		b.buf.Write(p[:room])
	}
	b.dropped += len(p) - max(room, 0)
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := strings.TrimSpace(b.buf.String())
	if b.dropped > 0 {
		s += fmt.Sprintf(" ... (%d more bytes)", b.dropped)
	}
	return s
}

// suffix is ": <stderr>" or empty.
func (b *boundedBuffer) suffix() string {
	if s := b.String(); s != "" {
		return ": " + s
	}
	return ""
}

// failWriter remembers the first error of the destination and stops the
// program, which would otherwise block on a pipe nobody reads.
type failWriter struct {
	w      io.Writer
	cancel context.CancelFunc
	mu     sync.Mutex
	err    error
}

func (f *failWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	if err != nil {
		f.mu.Lock()
		if f.err == nil {
			f.err = err
		}
		f.mu.Unlock()
		f.cancel()
	}
	return n, err
}

func (f *failWriter) failure() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.err
}

// run starts the program with the connection environment and waits for it.
func (t *Tools) run(ctx context.Context, name, path string, args, env []string, stdin io.Reader, stdout io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = stdin
	cmd.WaitDelay = 10 * time.Second
	var fw *failWriter
	if stdout != nil {
		fw = &failWriter{w: stdout, cancel: cancel}
		cmd.Stdout = fw
	}
	errBuf := &boundedBuffer{max: maxStderr}
	cmd.Stderr = errBuf
	err := cmd.Run()
	if fw != nil {
		if werr := fw.failure(); werr != nil {
			return fmt.Errorf("pgtools: writing the output of %s: %w", name, werr)
		}
	}
	if err == nil {
		return nil
	}
	if cerr := ctx.Err(); cerr != nil {
		return fmt.Errorf("pgtools: %s stopped: %w", name, cerr)
	}
	msg := errBuf.String()
	if strings.Contains(msg, "server version mismatch") {
		return &Error{Kind: ErrTooOld, Msg: fmt.Sprintf("%s failed: %s; install a PostgreSQL client at least as new as the server (see INSTALL.md)", name, msg)}
	}
	return fmt.Errorf("pgtools: %s failed: %w%s", name, err, errBuf.suffix())
}

// DumpOptions selects what Dump writes.
type DumpOptions struct {
	// Snapshot is the name returned by pg_export_snapshot() in a transaction
	// the caller keeps open until Dump returns (pg_dump --snapshot).
	Snapshot string
	// Schemas limits the dump to these schemas (pg_dump --schema, each
	// quoted exactly); empty dumps the whole database.
	Schemas []string
	// ExcludeTableData lists schema-qualified tables whose definition is
	// dumped but whose rows are not (--exclude-table-data). Each entry is a
	// pg_dump pattern passed as given: build it with Quote, as in
	// Quote(schema) + "." + Quote(table).
	ExcludeTableData []string
	// LockTimeout is passed as --lock-wait-timeout; zero means none.
	LockTimeoutMillis int
	// AppName, when set, is pg_dump's application_name, so that the caller
	// can find its session in pg_stat_activity.
	AppName string
}

// Dump runs pg_dump in custom format (-Fc, no compression: the archive is
// compressed already) and streams its output to w. A non-zero exit returns
// an error that includes pg_dump's standard error.
func (t *Tools) Dump(ctx context.Context, w io.Writer, opts DumpOptions) error {
	path, err := t.find("pg_dump", t.PgDump, "DESKDB_PG_DUMP")
	if err != nil {
		return err
	}
	conn, env, err := t.connection()
	if err != nil {
		return err
	}
	args := []string{"--format=custom", "--compress=0", "--dbname=" + conn}
	if opts.Snapshot != "" {
		args = append(args, "--snapshot="+opts.Snapshot)
	}
	for _, s := range opts.Schemas {
		args = append(args, "--schema="+Quote(s))
	}
	for _, e := range opts.ExcludeTableData {
		args = append(args, "--exclude-table-data="+e)
	}
	if opts.LockTimeoutMillis > 0 {
		args = append(args, "--lock-wait-timeout="+strconv.Itoa(opts.LockTimeoutMillis))
	}
	if opts.AppName != "" {
		env = append(env, "PGAPPNAME="+opts.AppName) // the last entry wins
	}
	return t.run(ctx, "pg_dump", path, args, env, nil, w)
}

// RestoreOptions tunes Restore and Script.
type RestoreOptions struct {
	// Section is "pre-data", "data" or "post-data"; empty means all.
	Section string
	// Schemas limits the restore to these schemas (--schema).
	Schemas []string
	// Untrusted leaves out what a restore of an archive that is only being
	// checked never needs: publications, subscriptions and security labels
	// (M5 review S1, the restore drill). What protects the database is the
	// role pg_restore connects as, not these flags.
	Untrusted bool
	// UseList restores only the entries of this list file (pg_restore
	// --use-list), the output of ListText with lines removed or commented.
	UseList string
	// Role is the role the objects are made as (--role): the connection's
	// role must be a member of it.
	Role string
}

func (o RestoreOptions) args() ([]string, error) {
	var args []string
	switch o.Section {
	case "":
	case "pre-data", "data", "post-data":
		args = append(args, "--section="+o.Section)
	default:
		return nil, fmt.Errorf("pgtools: unknown section %q", o.Section)
	}
	for _, s := range o.Schemas {
		args = append(args, "--schema="+Quote(s))
	}
	if o.UseList != "" {
		args = append(args, "--use-list="+o.UseList)
	}
	if o.Role != "" {
		args = append(args, "--role="+o.Role)
	}
	if o.Untrusted {
		args = append(args, "--no-publications", "--no-subscriptions", "--no-security-labels")
	}
	return args, nil
}

// Restore runs pg_restore against the database from a custom-format dump
// read from r, in one transaction (--single-transaction --exit-on-error
// --no-owner --no-privileges).
func (t *Tools) Restore(ctx context.Context, r io.Reader, opts RestoreOptions) error {
	path, err := t.find("pg_restore", t.PgRestore, "DESKDB_PG_RESTORE")
	if err != nil {
		return err
	}
	conn, env, err := t.connection()
	if err != nil {
		return err
	}
	extra, err := opts.args()
	if err != nil {
		return err
	}
	args := append([]string{"--single-transaction", "--exit-on-error", "--no-owner", "--no-privileges", "--dbname=" + conn}, extra...)
	return t.run(ctx, "pg_restore", path, args, env, r, nil)
}

// Script runs pg_restore with -f - and streams the SQL script it prints to w
// (--no-owner --no-privileges). The backup engine executes such scripts
// itself, inside its own restore transaction, when it must rename a schema
// or rewrite ids on the way. pg_restore does not connect to a database for
// this, so the child gets no connection environment.
func (t *Tools) Script(ctx context.Context, w io.Writer, r io.Reader, opts RestoreOptions) error {
	path, err := t.find("pg_restore", t.PgRestore, "DESKDB_PG_RESTORE")
	if err != nil {
		return err
	}
	extra, err := opts.args()
	if err != nil {
		return err
	}
	args := append([]string{"--file=-", "--no-owner", "--no-privileges"}, extra...)
	return t.run(ctx, "pg_restore", path, args, nil, r, w)
}
