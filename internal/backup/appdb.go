package backup

// App databases in archives (PC05, docs/BACKUP.md "App databases"). An
// instance archive holds a pg_dump of each app database after DeskDB's own; an
// archive of the scope "app_database" holds one alone.
//
// Their owners are other programs, so their content is never read or restored
// with the rights of one of DeskDB's roles: every pg_dump and pg_restore signs
// in with a login made for it, which can do what the owner of that one
// database can do and nothing else (Apps, implemented by internal/pgconn). A
// dump is restored into a new database, which takes the place of the old one
// only when the archive was read to its end and everything in it was right.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Delogon/deskdb/internal/auditchain"
	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/kernel"
)

// ScopeAppDatabase is the scope of an archive that holds one app database.
const ScopeAppDatabase = "app_database"

// AppDatabase is an app database in a manifest.
type AppDatabase struct {
	// Database is the PostgreSQL database, app_<name>.
	Database string `json:"database"`
	// SizeBytes is its size on the server when the backup began.
	SizeBytes int64 `json:"sizeBytes"`
}

// AppDump is the dump of one app database in a trailer.
type AppDump struct {
	Database string `json:"database"`
	// Bytes and SHA256 are of the whole pg_dump output.
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256,omitempty"`
	// Error is why the database could not be dumped. What the archive holds
	// of it is then not complete and is never restored.
	Error string `json:"error,omitempty"`
}

// AppLogin is a login for one pg_dump or pg_restore.
type AppLogin struct{ Role, Password string }

// Apps are the app databases of an instance.
type Apps interface {
	// AppDatabases lists the ones that are on the server.
	AppDatabases(ctx context.Context) ([]AppDatabase, error)
	// DumpLogin makes a login that can read one of them; release drops it.
	// The error is ErrAppsUnavailable when none can be made at all.
	DumpLogin(ctx context.Context, database string) (login AppLogin, release func(), err error)
	// Copy makes an empty database that can take the place of an app
	// database, which has to be known to DeskDB but need not exist.
	Copy(ctx context.Context, database string) (AppCopy, error)
	// Scratch makes an empty database for a restore drill. It is never
	// committed.
	Scratch(ctx context.Context) (AppCopy, error)
}

// AppCopy is a database that a dump is restored into. Exactly one of Commit
// and Discard ends it; Discard after Commit does nothing.
type AppCopy interface {
	// Database is the name it has until Commit.
	Database() string
	// Login signs in to it. Owner is the role that has to own what is
	// restored, or "" for the login itself.
	Login() AppLogin
	Owner() string
	// Commit puts it in the place of the app database, whose sessions end.
	Commit(ctx context.Context) error
	Discard()
}

// ErrAppsUnavailable means that no login can be made for app databases here.
var ErrAppsUnavailable = errors.New("app databases cannot be reached")

var appDatabaseRE = regexp.MustCompile(`^app_[a-z][a-z0-9_]{0,40}$`)

func appPrefix(database string) string { return appDir + database + ".dump/" }

// appOfEntry returns the app database that an entry is part of the dump of.
func appOfEntry(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, appDir)
	if !ok {
		return "", false
	}
	database, _, ok := strings.Cut(rest, ".dump/")
	return database, ok && appDatabaseRE.MatchString(database)
}

// entryLabel names an entry in a complaint.
func entryLabel(name string) string {
	if database, ok := appOfEntry(name); ok {
		return fmt.Sprintf("%s (the dump of the app database %s)", name, database)
	}
	return name
}

// hashingWriter counts and hashes what passes through.
type hashingWriter struct {
	w   io.Writer
	n   int64
	sum interface {
		io.Writer
		Sum([]byte) []byte
	}
}

func (h *hashingWriter) Write(p []byte) (int, error) {
	n, err := h.w.Write(p)
	h.n += int64(n)
	_, _ = h.sum.Write(p[:n])
	return n, err
}

// dumpApps adds the dumps of the app databases to an archive. One that cannot
// be dumped does not stop the backup: its owner could make every backup of
// DeskDB fail otherwise, with a lock for example. The trailer names it. An
// error means that the archive cannot be written.
func (e *Engine) dumpApps(ctx context.Context, aw *archiveWriter, tools *pgtools.Tools, apps []AppDatabase) ([]AppDump, error) {
	var out []AppDump
	var unavailable error
	for _, a := range apps {
		d, err := AppDump{Database: a.Database}, unavailable
		if err == nil {
			var fatal error
			if d, err, fatal = e.dumpApp(ctx, aw, tools, a.Database); fatal != nil {
				return nil, fatal
			}
		}
		if errors.Is(err, ErrAppsUnavailable) {
			unavailable = err
		}
		if err != nil {
			d.Error = clipText(err.Error(), 1000)
			e.log().Error("backup: an app database could not be dumped", "database", a.Database, "err", err)
		}
		out = append(out, d)
	}
	return out, nil
}

// dumpApp dumps one app database. err is its own failure, fatal that of the
// archive.
func (e *Engine) dumpApp(ctx context.Context, aw *archiveWriter, tools *pgtools.Tools, database string) (d AppDump, err, fatal error) { //nolint:staticcheck // two kinds of failure
	d = AppDump{Database: database}
	if !appDatabaseRE.MatchString(database) {
		return d, fmt.Errorf("%q is not the name of an app database", database), nil
	}
	login, release, err := e.Apps.DumpLogin(ctx, database)
	if err != nil {
		return d, err, ctx.Err()
	}
	defer release()
	as, err := tools.As(database, login.Role, login.Password)
	if err != nil {
		return d, err, nil
	}
	cw := &chunkWriter{a: aw, prefix: appPrefix(database), dump: true}
	hw := &hashingWriter{w: cw, sum: sha256.New()}
	err = as.Dump(ctx, hw, pgtools.DumpOptions{LockTimeoutMillis: int(e.lockTimeout().Milliseconds()), AppName: "deskdb-backup"})
	if cw.err != nil {
		return d, nil, cw.err
	}
	if cerr := ctx.Err(); cerr != nil {
		return d, nil, cerr
	}
	if ferr := cw.flush(); ferr != nil {
		return d, nil, ferr
	}
	d.Bytes = hw.n
	if err != nil {
		return d, err, nil
	}
	if hw.n == 0 {
		return d, errors.New("pg_dump wrote nothing"), nil
	}
	d.SHA256 = hex.EncodeToString(hw.sum.Sum(nil))
	return d, nil, nil
}

// BackupApp writes an archive of one app database to w.
func (e *Engine) BackupApp(ctx context.Context, w io.Writer, database string) (*Result, error) {
	tools, err := e.tools()
	if err != nil {
		return nil, err
	}
	if e.Apps == nil {
		return nil, ErrAppsUnavailable
	}
	m := Manifest{Kind: Kind, Format: FormatVersion, DeskDBVersion: e.Version, CreatedAt: time.Now().UTC().Truncate(time.Second),
		Scope: ScopeInfo{Kind: ScopeAppDatabase}, AttachmentBackend: "none", Tables: []TableInfo{}, Schemas: []string{}}
	a := AppDatabase{Database: database}
	var version string
	if err := e.Pool.QueryRow(ctx, `SELECT current_setting('server_version_num')`).Scan(&version); err != nil {
		return nil, fmt.Errorf("backup: read server version: %w", err)
	}
	if _, err := fmt.Sscanf(version, "%d", &m.ServerVersionNum); err != nil {
		return nil, fmt.Errorf("backup: unexpected server version %q", version)
	}
	if m.Migrations, err = readMigrations(ctx, e.Pool); err != nil {
		return nil, err
	}
	m.MigrationVersion = m.Migrations[len(m.Migrations)-1].Version
	if head, ok, err := auditchain.ReadHead(ctx, e.Pool); err != nil {
		return nil, fmt.Errorf("backup: %w", err)
	} else if ok {
		m.AuditAnchor = &AuditAnchor{HeadSeq: head.Seq, HeadHash: auditchain.Hex(head.Hash), Rows: head.Rows, Pending: head.Pending, At: m.CreatedAt}
	}
	m.AppDatabases = []AppDatabase{a}
	aw := newArchiveWriter(w, m.CreatedAt)
	if err := aw.jsonEntry(manifestName, m); err != nil {
		return nil, err
	}
	d, err, fatal := e.dumpApp(ctx, aw, tools, database)
	if err = errors.Join(fatal, err); err != nil {
		return nil, fmt.Errorf("backup: dump the app database %s: %w", database, err)
	}
	trailer := Trailer{Entries: aw.entries, Tables: []TableRows{}, Sequences: []SequenceValue{}, AppDatabases: []AppDump{d}}
	if err := e.signTrailer(ctx, &trailer); err != nil {
		return nil, err
	}
	if err := aw.jsonEntry(trailerName, trailer); err != nil {
		return nil, err
	}
	if err := aw.close(); err != nil {
		return nil, fmt.Errorf("backup: finish archive: %w", err)
	}
	return &Result{Manifest: m, Trailer: trailer}, nil
}

// checkApps compares the app databases of the manifest, the trailer and the
// entries.
func (s *archiveSummary) checkApps() error {
	sizes := map[string]int64{}
	for _, e := range s.trailer.Entries {
		if !strings.HasPrefix(e.Name, appDir) {
			continue
		}
		database, ok := appOfEntry(e.Name)
		if !ok {
			return corrupt("entry %s is not the dump of an app database", e.Name)
		}
		sizes[database] += e.Size
	}
	seen := map[string]bool{}
	for _, d := range s.trailer.AppDatabases {
		if seen[d.Database] || !appDatabaseRE.MatchString(d.Database) {
			return corrupt("the trailer lists the app database %q twice or wrongly", d.Database)
		}
		seen[d.Database] = true
		if size := sizes[d.Database]; size != d.Bytes || d.Error == "" && size == 0 {
			return corrupt("the dump of the app database %s is not complete: %d of %d bytes", d.Database, size, d.Bytes)
		}
	}
	for _, a := range s.manifest.AppDatabases {
		if !seen[a.Database] {
			return corrupt("the app database %s of the manifest is not in the trailer", a.Database)
		}
	}
	for database := range sizes {
		if !seen[database] {
			return corrupt("the app database %s is not in the trailer", database)
		}
	}
	return nil
}

// GoodAppDatabases are the app databases whose dump is complete.
func (tr Trailer) GoodAppDatabases() []string {
	out := []string{}
	for _, d := range tr.AppDatabases {
		if d.Error == "" {
			out = append(out, d.Database)
		}
	}
	return out
}

// AppDatabasesWarning names the app databases that could not be dumped, or "".
func (tr Trailer) AppDatabasesWarning() string {
	var parts []string
	for _, d := range tr.AppDatabases {
		if d.Error != "" {
			parts = append(parts, d.Database+" ("+clipText(d.Error, 300)+")")
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return fmt.Sprintf("%d app database(s) could not be dumped and are not in the archive: %s.", len(parts), strings.Join(parts, "; "))
}

func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "..."
}

// restoreInto runs pg_restore on a dump, into an empty copy.
func restoreInto(ctx context.Context, tools *pgtools.Tools, c AppCopy, dump io.Reader) error {
	as, err := tools.As(c.Database(), c.Login().Role, c.Login().Password)
	if err != nil {
		return err
	}
	return as.Restore(ctx, dump, pgtools.RestoreOptions{Role: c.Owner(), Untrusted: true})
}

// RestoreApp restores one app database from an archive read from src, which
// may be an instance archive or one of the app database alone. The archive is
// read once; the copy takes the place of the database when the whole archive
// was read and is in order, so a failure leaves the database as it was.
func (c *Checker) RestoreApp(ctx context.Context, src io.Reader, keys crypt.KeySource, database string, apps Apps) (*ArchiveReport, error) {
	if !appDatabaseRE.MatchString(database) {
		return nil, fmt.Errorf("%q is not the name of an app database", database)
	}
	var into AppCopy
	defer func() {
		if into != nil {
			into.Discard()
		}
	}()
	rep, err := c.pass(ctx, src, keys, nil, func(_ Manifest, name string, r io.Reader) error {
		if name != database {
			return nil
		}
		var err error
		if into, err = apps.Copy(ctx, database); err != nil {
			return err
		}
		return restoreInto(ctx, c.Tools, into, r)
	})
	if err != nil {
		return rep, err
	}
	if rep.Manifest.Format != FormatVersion {
		return rep, fmt.Errorf("the archive has format %d, this build reads %d", rep.Manifest.Format, FormatVersion)
	}
	good := rep.Trailer.GoodAppDatabases()
	for _, d := range rep.Trailer.AppDatabases {
		if d.Database == database && d.Error != "" {
			return rep, fmt.Errorf("the archive has no complete dump of %s, because the backup could not read it: %s", database, d.Error)
		}
	}
	if !slices.Contains(good, database) {
		list := "no app database"
		if len(good) > 0 {
			list = strings.Join(good, ", ")
		}
		return rep, fmt.Errorf("the archive does not hold %s; it holds %s", database, list)
	}
	if err := rep.appErrors[database]; err != nil {
		return rep, fmt.Errorf("the dump of %s does not restore: %w", database, err)
	}
	if into == nil {
		return rep, fmt.Errorf("the dump of %s was not read", database)
	}
	if err := into.Commit(ctx); err != nil {
		return rep, fmt.Errorf("put the restored %s in place: %w", database, err)
	}
	return rep, nil
}

// AppRestore is what a restore of the instance did with one app database.
type AppRestore struct {
	Database string
	// Err is why it was not restored. The database that was there, if any, is
	// unchanged.
	Err error
}

// restoreApps restores the app databases of an instance archive, after
// DeskDB's own data. A failure concerns one database only.
func (e *Engine) restoreApps(ctx context.Context, src io.ReadSeeker, plan *Plan, tools *pgtools.Tools, sums map[string]EntryInfo) ([]AppRestore, error) {
	var out []AppRestore
	for _, d := range plan.Trailer.AppDatabases {
		if d.Error != "" {
			out = append(out, AppRestore{d.Database, errors.New("the archive has no complete dump of it: " + d.Error)})
			continue
		}
		err := e.restoreApp(ctx, src, d.Database, tools, sums)
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		out = append(out, AppRestore{d.Database, err})
	}
	return out, nil
}

func (e *Engine) restoreApp(ctx context.Context, src io.ReadSeeker, database string, tools *pgtools.Tools, sums map[string]EntryInfo) error {
	if e.Apps == nil {
		return ErrAppsUnavailable
	}
	into, err := e.Apps.Copy(ctx, database)
	if err != nil {
		return err
	}
	defer into.Discard()
	ar, err := openArchive(src, sums)
	if err != nil {
		return err
	}
	defer ar.close()
	dump, err := ar.dumpAt(appPrefix(database))
	if err != nil {
		return err
	}
	if err := restoreInto(ctx, tools, into, dump); err != nil {
		return err
	}
	return into.Commit(ctx)
}

// maxDrillApp is the size on the server up to which a restore drill restores
// an app database.
const maxDrillApp = 1 << 30

// drillApp chooses the app database that a drill restores: the largest under
// maxDrillApp.
func drillApp(m Manifest) string {
	var best AppDatabase
	for _, a := range m.AppDatabases {
		if a.SizeBytes < maxDrillApp && (best.Database == "" || a.SizeBytes > best.SizeBytes) {
			best = a
		}
	}
	return best.Database
}

// drillCopy restores a dump into a scratch database of its own and checks
// that the result can be opened and read.
func (c *Checker) drillCopy(ctx context.Context, dump io.Reader) error {
	scratch, err := c.Apps.Scratch(ctx)
	if err != nil {
		return &SkipError{err.Error()}
	}
	defer scratch.Discard()
	if err := restoreInto(ctx, c.Tools, scratch, dump); err != nil {
		return err
	}
	as, err := c.Tools.As(scratch.Database(), scratch.Login().Role, scratch.Login().Password)
	if err != nil {
		return err
	}
	conn, err := db.Connect(ctx, as.DatabaseURL)
	if err != nil {
		return fmt.Errorf("the restored copy does not open: %w", err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	var relations int
	err = conn.QueryRow(ctx, `
		SELECT count(*) FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'`).Scan(&relations)
	if err != nil {
		return fmt.Errorf("the restored copy cannot be read: %w", err)
	}
	return nil
}

// judgeApp says in the report what a drill did with an app database, and
// fails when its dump did not restore.
func (c *Checker) judgeApp(rep *DrillReport) error {
	if len(rep.Manifest.AppDatabases) == 0 {
		return nil
	}
	database := drillApp(rep.Manifest)
	err := rep.appErrors[database]
	var skip *SkipError
	switch {
	case c.Apps == nil:
		rep.AppSkipped = "this process cannot make databases for them"
	case database == "":
		rep.AppSkipped = "all of them are larger than " + kernel.HumanBytes(maxDrillApp)
	case !slices.Contains(rep.Trailer.GoodAppDatabases(), database):
		rep.AppSkipped = "the archive has no complete dump of " + database
	case errors.As(err, &skip):
		rep.AppSkipped = skip.Reason
	case err != nil:
		return fmt.Errorf("the dump of the app database %s does not restore: %w", database, err)
	default:
		rep.AppDatabase = database
	}
	return nil
}
