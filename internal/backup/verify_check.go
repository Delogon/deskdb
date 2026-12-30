package backup

// Restore verification (M5-S06, docs/BACKUP.md "Verification and drills").
//
// A Checker reads an archive back and proves more than "it was written
// intact": every entry is checked against the trailer and, for an encrypted
// archive, every chunk is authenticated by decrypting it; the dump goes through
// `pg_restore --list`. A drill goes further and restores the dump into a
// scratch database, compares the row counts with the trailer and runs
// pg_amcheck on the copy.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fsinfo"
)

// ScratchPrefix starts the name of every scratch database a drill creates.
// The full name is ScratchPrefix + <name of the database that is verified> +
// "_" + eight hex digits, so that two DeskDB instances (or two test packages)
// on one server never touch each other's scratch databases.
const ScratchPrefix = "deskdb_verify_"

// DrillLockKey is the advisory lock a drill holds for as long as its scratch
// database exists. Cleanup runs only while holding it, so it never drops the
// database of a drill that is still running.
const DrillLockKey int64 = 0x6465736B76657231

// MinFreeFactor is how many times the database's size must be free on the
// PostgreSQL server's disk for a drill to run.
const MinFreeFactor = 2.5

// Checker verifies archives. The zero value is not usable; Tools is required.
type Checker struct {
	// Tools runs pg_restore and pg_amcheck. Its DatabaseURL is only used for
	// the version check; drills use OwnerURL.
	Tools *pgtools.Tools
	// OwnerURL is the connection a drill creates and drops the scratch
	// database with: the role must be allowed to CREATE DATABASE. Empty:
	// Tools.DatabaseURL.
	OwnerURL string
	// RestoreURL is the connection the archive is restored with (M5 review
	// S1): the runtime role, so that SQL in an archive, which the server
	// writes, runs with no more rights than the server has. The owner only
	// creates the scratch database, lets this role create objects in it, and
	// drops it; it never connects to it once the archive is in. The row
	// counts and pg_amcheck use this role too. Empty: OwnerURL, as in a
	// single-role setup.
	RestoreURL string
	Log        *slog.Logger
	// TrustedSigningKeys returns the ids of the signing keys an archive may be
	// signed by (M5-S15): an archive signed by another key fails the check.
	// nil: the signature is only checked for integrity.
	TrustedSigningKeys func(ctx context.Context) []string
	// RequireSignature fails an archive without a signature.
	RequireSignature bool
	// Template is the database the scratch database is created from. Empty:
	// template0, which has nothing in it but PostgreSQL's own objects. Tests
	// on a server older than 18 use template1, where they installed a stand-in
	// for uuidv7().
	Template string

	// Apps makes the scratch database of the app database that a drill
	// restores. nil: the drill leaves the app databases out.
	Apps Apps

	// free replaces freeOnServer in tests.
	free func(ctx context.Context, conn *pgx.Conn) (free int64, dir string)
	// afterCreate runs after the scratch database exists, in tests.
	afterCreate func(name string)
	// afterRestore runs on the restore role's connection to the scratch
	// database after the archive is in, in tests.
	afterRestore func(sc *pgx.Conn)
}

func (c *Checker) log() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.Default()
}

func (c *Checker) ownerURL() string {
	if c.OwnerURL != "" {
		return c.OwnerURL
	}
	return c.Tools.DatabaseURL
}

func (c *Checker) restoreURL() string {
	if c.RestoreURL != "" {
		return c.RestoreURL
	}
	return c.ownerURL()
}

// openScratch lets the restore role create objects in the new, empty scratch
// database: CONNECT, CREATE and TEMPORARY on it, and USAGE and CREATE on its
// schema public. The owner does this before any archive content is in the
// database. Nothing to do when the restore role is the owner.
func (c *Checker) openScratch(ctx context.Context, owner *pgx.Conn, name string) error {
	if c.restoreURL() == c.ownerURL() {
		return nil
	}
	rc, err := db.Connect(ctx, c.restoreURL())
	if err != nil {
		return fmt.Errorf("connect as the restore role: %w", err)
	}
	var role, ownerRole string
	err = rc.QueryRow(ctx, `SELECT current_user`).Scan(&role)
	_ = rc.Close(context.WithoutCancel(ctx))
	if err != nil {
		return err
	}
	if err := owner.QueryRow(ctx, `SELECT current_user`).Scan(&ownerRole); err != nil {
		return err
	}
	if role == ownerRole {
		return nil
	}
	if _, err := owner.Exec(ctx, "GRANT CONNECT, CREATE, TEMPORARY ON DATABASE "+sqlbuilder.Ident(name)+" TO "+sqlbuilder.Ident(role)); err != nil {
		return fmt.Errorf("let %s use the scratch database: %w", role, err)
	}
	ownerScratch, err := pgtools.DatabaseURLFor(c.ownerURL(), name)
	if err != nil {
		return err
	}
	oc, err := db.Connect(ctx, ownerScratch)
	if err != nil {
		return fmt.Errorf("connect to the scratch database: %w", err)
	}
	defer func() { _ = oc.Close(context.WithoutCancel(ctx)) }()
	if _, err := oc.Exec(ctx, "GRANT USAGE, CREATE ON SCHEMA public TO "+sqlbuilder.Ident(role)); err != nil {
		return fmt.Errorf("let %s create objects in the scratch database: %w", role, err)
	}
	c.prepareAmcheck(ctx, oc, role)
	return nil
}

// prepareAmcheck installs amcheck in the still empty scratch database as the
// owner, where the owner may, and lets the restore role run its functions, so
// pg_amcheck can run as that role after the restore. Best effort: when it
// fails, the amcheck step later says why it is skipped.
func (c *Checker) prepareAmcheck(ctx context.Context, oc *pgx.Conn, role string) {
	if _, err := c.Tools.FindAmcheck(); err != nil {
		return
	}
	if _, err := oc.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS amcheck`); err != nil {
		return
	}
	rows, err := oc.Query(ctx, `SELECT p.oid::regprocedure::text FROM pg_depend d
		JOIN pg_extension e ON e.oid = d.refobjid AND e.extname = 'amcheck'
		JOIN pg_proc p ON p.oid = d.objid
		WHERE d.classid = 'pg_proc'::regclass AND d.refclassid = 'pg_extension'::regclass AND d.deptype = 'e'`)
	if err != nil {
		return
	}
	fns, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return
	}
	for _, fn := range fns {
		if _, err := oc.Exec(ctx, "GRANT EXECUTE ON FUNCTION "+fn+" TO "+sqlbuilder.Ident(role)); err != nil {
			c.log().Warn("backup.drill.amcheck_grant", "function", fn, "error", err)
		}
	}
}

// ArchiveReport is what reading an archive back found.
type ArchiveReport struct {
	Manifest Manifest
	Trailer  Trailer
	// Encrypted is true when every chunk was decrypted and authenticated.
	Encrypted bool
	// Entries is the number of tar entries, DumpEntries the number of entries
	// of the dumps' tables of contents (pg_restore --list), Files the
	// attachment files.
	Entries     int
	DumpEntries int
	Files       int
	// Bytes is the size of the plain archive stream.
	Bytes int64
	// Signature is what the archive says about its signature (M5-S15); a
	// signature that is present has verified, both algorithms. Warnings are
	// things to show that do not fail the check, such as an unsigned archive.
	Signature crypt.SignatureStatus
	Warnings  []string
	// appErrors is what the readers of the dumps of app databases said.
	appErrors map[string]error
}

// countingReader counts what passes through.
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// dumpSink hands the dump to a function that reads it (pg_restore) while the
// archive is read. Whatever the function does not consume is discarded, and
// the writer never fails: the archive pass must go on to the end.
type dumpSink struct {
	pw   *io.PipeWriter
	done chan error
	once sync.Once
}

func startSink(read func(r io.Reader) error) *dumpSink {
	pr, pw := io.Pipe()
	s := &dumpSink{pw: pw, done: make(chan error, 1)}
	go func() {
		err := read(pr)
		// Anything still written is dropped, not blocked on.
		_ = pr.CloseWithError(errors.New("the dump reader has finished"))
		s.done <- err
	}()
	return s
}

func (s *dumpSink) Write(p []byte) (int, error) {
	_, _ = s.pw.Write(p) // an error means the reader is done; the pass goes on
	return len(p), nil
}

// finish ends the dump and returns what the reader said.
func (s *dumpSink) finish() error {
	s.once.Do(func() { _ = s.pw.Close() })
	return <-s.done
}

// appReader reads the dump of one app database. It is called in another
// goroutine than the pass, which waits for it before the next entry.
type appReader func(m Manifest, database string, r io.Reader) error

// dumpRouter hands each dump of an archive to its reader. The dumps come one
// after the other.
type dumpRouter struct {
	main      func(r io.Reader) error // DeskDB's own database
	app       appReader               // an app database
	current   string                  // the prefix of the open dump
	sink      *dumpSink
	mainSeen  bool
	mainErr   error
	appErrors map[string]error
}

func (d *dumpRouter) writer(m Manifest, entry string) io.Writer {
	prefix := ""
	database, isApp := appOfEntry(entry)
	switch {
	case strings.HasPrefix(entry, dumpDir):
		prefix = dumpDir
	case isApp:
		prefix = appPrefix(database)
	}
	if prefix != d.current {
		d.end()
		d.current = prefix
		switch {
		case prefix == dumpDir:
			d.mainSeen = true
			if d.main != nil {
				d.sink = startSink(d.main)
			}
		case prefix != "" && d.app != nil:
			d.sink = startSink(func(r io.Reader) error { return d.app(m, database, r) })
		}
	}
	if d.sink == nil {
		return nil
	}
	return d.sink
}

// end waits for the reader of the open dump.
func (d *dumpRouter) end() {
	if d.sink == nil {
		return
	}
	err := d.sink.finish()
	d.sink = nil
	if d.current == dumpDir {
		d.mainErr = err
	} else if database, ok := appOfEntry(d.current); ok && err != nil {
		d.appErrors[database] = err
	}
}

// pass reads the archive once: decrypting, checking every checksum against
// the trailer and feeding DeskDB's dump to read and those of app databases to
// app. What app says is in the report. Either may be nil.
func (c *Checker) pass(ctx context.Context, src io.Reader, keys crypt.KeySource, read func(r io.Reader) error, app appReader) (*ArchiveReport, error) {
	plain, encrypted, err := crypt.OpenPlain(src, keys)
	if err != nil {
		return nil, err
	}
	cr := &countingReader{r: plain}
	dumps := &dumpRouter{main: read, app: app, appErrors: map[string]error{}}
	sum, verr := verifyArchiveTee(cr, dumps.writer)
	// Whatever follows the archive's end (the encryption's last chunk) is read
	// too, so that a cut or extended stream is noticed.
	if verr == nil {
		_, verr = io.Copy(io.Discard, cr)
	}
	dumps.end()
	if verr != nil {
		return nil, verr
	}
	if !dumps.mainSeen && sum.manifest.Scope.Kind != ScopeAppDatabase {
		return nil, corrupt("the archive holds no database dump")
	}
	rep := &ArchiveReport{
		Manifest: sum.manifest, Trailer: sum.trailer, Encrypted: encrypted,
		Entries: len(sum.trailer.Entries) + 1, Files: sum.files, Bytes: cr.n, Signature: sum.signature,
		appErrors: dumps.appErrors,
	}
	if sum.manifest.Scope.Kind != "base" || sum.signature.Present {
		var trusted []string
		if c.TrustedSigningKeys != nil {
			trusted = c.TrustedSigningKeys(ctx)
		}
		warning, err := sum.signature.Assess(trusted, c.RequireSignature)
		if err != nil {
			return nil, err
		}
		if warning != "" {
			rep.Warnings = append(rep.Warnings, warning)
		}
	}
	if w := sum.trailer.AppDatabasesWarning(); w != "" {
		rep.Warnings = append(rep.Warnings, w)
	}
	return rep, dumps.mainErr
}

// CheckArchive reads an archive from src (plain, or encrypted with keys),
// checks it against its trailer and has pg_restore read the dump's table of
// contents. A returned report with an error means the archive itself is fine
// but pg_restore could not read the dump.
func (c *Checker) CheckArchive(ctx context.Context, src io.Reader, keys crypt.KeySource) (*ArchiveReport, error) {
	var entries, appEntries int
	rep, err := c.pass(ctx, src, keys, func(r io.Reader) error {
		n, err := c.Tools.List(ctx, r)
		entries = n
		return err
	}, func(_ Manifest, _ string, r io.Reader) error {
		n, err := c.Tools.List(ctx, r)
		appEntries += n
		return err
	})
	if rep != nil {
		rep.DumpEntries = entries + appEntries
	}
	if err != nil {
		if rep != nil {
			return rep, fmt.Errorf("pg_restore cannot read the dump: %w", err)
		}
		return nil, err
	}
	if rep.Manifest.Format != FormatVersion {
		return rep, fmt.Errorf("the archive has format %d, this build reads %d", rep.Manifest.Format, FormatVersion)
	}
	for _, database := range rep.Trailer.GoodAppDatabases() {
		if err := rep.appErrors[database]; err != nil {
			return rep, fmt.Errorf("pg_restore cannot read the dump of the app database %s: %w", database, err)
		}
	}
	return rep, nil
}

// ------------------------------------------------------------ drills

// SkipError says why a drill did not run. It is not a failure of the archive.
type SkipError struct{ Reason string }

func (e *SkipError) Error() string { return e.Reason }

// Amcheck outcomes.
const (
	AmcheckOK      = "ok"
	AmcheckFailed  = "failed"
	AmcheckSkipped = "skipped"
)

// DrillReport is what a drill found.
type DrillReport struct {
	ArchiveReport
	// Scratch is the name of the scratch database (dropped when the drill ends).
	Scratch string
	// Tables and Rows are what was compared with the trailer.
	Tables int
	Rows   int64
	// Mismatches describes every table whose rows differ from the trailer.
	Mismatches []string
	// AmcheckStatus is AmcheckOK, AmcheckFailed or AmcheckSkipped;
	// AmcheckDetail says why in the last two cases.
	AmcheckStatus string
	AmcheckDetail string
	// VectorsNotVerified lists the vector side tables ("schema.table") left
	// out because pgvector cannot be created in the scratch database: their
	// rows were not restored nor counted.
	VectorsNotVerified []string
	// AppDatabase is the app database that was restored too, or "";
	// AppSkipped is why none was, when there is one to restore.
	AppDatabase string
	AppSkipped  string
}

// scratchVector creates pgvector in the new scratch database as the owner,
// where the owner may, and lets every role of the scratch database use its
// schema (the restore role creates the side tables). It reports whether the
// extension is there.
func (c *Checker) scratchVector(ctx context.Context, name string) bool {
	ownerScratch, err := pgtools.DatabaseURLFor(c.ownerURL(), name)
	if err != nil {
		return false
	}
	oc, err := db.Connect(ctx, ownerScratch)
	if err != nil {
		return false
	}
	defer func() { _ = oc.Close(context.WithoutCancel(ctx)) }()
	if err := createVector(ctx, oc, "GRANT USAGE ON SCHEMA "+extensionSchema+" TO PUBLIC"); err != nil {
		c.log().Info("the restore drill leaves the vector side tables out: pgvector cannot be created in the scratch database", "err", err)
		return false
	}
	return true
}

var scratchRe = regexp.MustCompile(`^[0-9a-f]{8}$`)

// scratchTag is the part of a scratch database's name that belongs to the
// database being verified.
func scratchTag(db string) string {
	if len(db) > 40 {
		db = db[:40]
	}
	return db
}

// ownScratch reports whether name is a scratch database of database db.
func ownScratch(name, db string) bool {
	rest, ok := strings.CutPrefix(name, ScratchPrefix+scratchTag(db)+"_")
	return ok && scratchRe.MatchString(rest)
}

// leftovers lists the scratch databases of the connected database.
func leftovers(ctx context.Context, conn *pgx.Conn) (current string, names []string, err error) {
	if err := conn.QueryRow(ctx, `SELECT current_database()`).Scan(&current); err != nil {
		return "", nil, err
	}
	rows, err := conn.Query(ctx, `SELECT datname FROM pg_database WHERE starts_with(datname, $1) ORDER BY datname`, ScratchPrefix)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return "", nil, err
		}
		if ownScratch(n, current) {
			names = append(names, n)
		}
	}
	return current, names, rows.Err()
}

func dropAll(ctx context.Context, conn *pgx.Conn, names []string) (dropped []string, err error) {
	var errs []error
	for _, n := range names {
		if err := dropScratch(ctx, conn, n); err != nil {
			errs = append(errs, fmt.Errorf("drop %s: %w", n, err))
			continue
		}
		dropped = append(dropped, n)
	}
	return dropped, errors.Join(errs...)
}

// dropScratch drops a scratch database. WITH (FORCE) ends the sessions still
// connected to it, but a role that is not a superuser may not end an
// autovacuum worker, which a freshly restored database often has: then a plain
// DROP DATABASE, which asks autovacuum to stop by itself, is tried a few times.
func dropScratch(ctx context.Context, conn *pgx.Conn, name string) error {
	_, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+sqlbuilder.Ident(name)+" WITH (FORCE)")
	for try := 0; err != nil && try < 5; try++ {
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(try+1) * 200 * time.Millisecond):
		}
		_, err = conn.Exec(ctx, "DROP DATABASE IF EXISTS "+sqlbuilder.Ident(name))
	}
	return err
}

// CleanupLeftovers drops the scratch databases of this database that an
// earlier drill left behind (a crash, a killed process). It does nothing
// while a drill holds the lock. It returns the names it dropped.
func (c *Checker) CleanupLeftovers(ctx context.Context) ([]string, error) {
	conn, err := db.Connect(ctx, c.ownerURL())
	if err != nil {
		return nil, fmt.Errorf("connect to clean up scratch databases: %w", err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, DrillLockKey).Scan(&got); err != nil {
		return nil, err
	}
	if !got {
		return nil, nil
	}
	_, names, err := leftovers(ctx, conn)
	if err != nil {
		return nil, err
	}
	dropped, err := dropAll(ctx, conn, names)
	if len(dropped) > 0 {
		c.log().Warn("dropped scratch databases that an earlier restore drill left behind", "databases", dropped)
	}
	return dropped, err
}

// canCreateDatabase asks whether the connected role may create databases.
func canCreateDatabase(ctx context.Context, conn *pgx.Conn) (bool, string, error) {
	var ok bool
	var role string
	err := conn.QueryRow(ctx, `SELECT rolsuper OR rolcreatedb, rolname FROM pg_roles WHERE rolname = current_user`).Scan(&ok, &role)
	return ok, role, err
}

// scratchStatement is the CREATE DATABASE statement for a scratch database
// that has the encoding and locale of the connected one, so that the restored
// indexes sort as they did in the source.
func scratchStatement(ctx context.Context, conn *pgx.Conn, name, template string) (string, error) {
	if template == "" {
		template = "template0"
	}
	var enc, provider string
	var collate, ctype, locale, icu *string
	err := conn.QueryRow(ctx, `
		SELECT pg_encoding_to_char(encoding), datcollate, datctype, datlocprovider::text,
		       to_jsonb(d)->>'datlocale', to_jsonb(d)->>'daticulocale'
		FROM pg_database d WHERE datname = current_database()`).Scan(&enc, &collate, &ctype, &provider, &locale, &icu)
	if err != nil {
		return "", err
	}
	stmt := "CREATE DATABASE " + sqlbuilder.Ident(name) + " TEMPLATE " + sqlbuilder.Ident(template) + " ENCODING " + sqlbuilder.Literal(enc)
	if collate != nil {
		stmt += " LC_COLLATE " + sqlbuilder.Literal(*collate)
	}
	if ctype != nil {
		stmt += " LC_CTYPE " + sqlbuilder.Literal(*ctype)
	}
	pick := func(a, b *string) string {
		if a != nil && *a != "" {
			return *a
		}
		if b != nil {
			return *b
		}
		return ""
	}
	switch provider {
	case "i":
		stmt += " LOCALE_PROVIDER icu ICU_LOCALE " + sqlbuilder.Literal(pick(locale, icu))
	case "b":
		stmt += " LOCALE_PROVIDER builtin BUILTIN_LOCALE " + sqlbuilder.Literal(pick(locale, icu))
	}
	return stmt, nil
}

// freeOnServer returns the free bytes of the disk of the PostgreSQL data
// directory, or -1 when this process cannot see it (PostgreSQL runs in
// another container, or the role may not read the setting).
func (c *Checker) freeOnServer(ctx context.Context, conn *pgx.Conn) (free int64, dir string) {
	if c.free != nil {
		return c.free(ctx, conn)
	}
	pgdirName, err := db.DataDirectory(ctx, conn) // M5-S12
	if err != nil || pgdirName == "" {
		return -1, ""
	}
	pgdir := &pgdirName
	if _, err := os.Stat(*pgdir); err != nil {
		return -1, ""
	}
	f, _, _, _ := fsinfo.Usage(*pgdir)
	return f, *pgdir
}

// Drill restores the dump of the archive read from src into a scratch
// database on the server, compares every table's row count with the trailer,
// runs pg_amcheck on the copy and drops the database. It returns a *SkipError
// when it cannot run here (no right to create a database, too little free
// space, another drill running) and any other error when the archive does not
// restore, a count differs or amcheck finds corruption; the report then says
// what was found. src is read once.
func (c *Checker) Drill(ctx context.Context, src io.Reader, keys crypt.KeySource) (*DrillReport, error) {
	conn, err := db.Connect(ctx, c.ownerURL())
	if err != nil {
		return nil, fmt.Errorf("connect for the restore drill: %w", err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()

	if ok, role, err := canCreateDatabase(ctx, conn); err != nil {
		return nil, err
	} else if !ok {
		return nil, &SkipError{fmt.Sprintf("the database role %s may not create databases (CREATEDB); the restore drill needs a scratch database. Give the role CREATEDB or set DESKDB_OWNER_DATABASE_URL to the owner role", role)}
	}
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, DrillLockKey).Scan(&got); err != nil {
		return nil, err
	}
	if !got {
		return nil, &SkipError{"another restore drill is running"}
	}
	current, old, err := leftovers(ctx, conn)
	if err != nil {
		return nil, err
	}
	if dropped, err := dropAll(ctx, conn, old); err != nil {
		return nil, err
	} else if len(dropped) > 0 {
		c.log().Warn("dropped scratch databases that an earlier restore drill left behind", "databases", dropped)
	}

	var size int64
	if err := conn.QueryRow(ctx, `SELECT pg_database_size(current_database())`).Scan(&size); err != nil {
		return nil, err
	}
	if free, dir := c.freeOnServer(ctx, conn); free >= 0 && float64(free) < MinFreeFactor*float64(size) {
		return nil, &SkipError{fmt.Sprintf("only %d MiB are free on the disk of the PostgreSQL data directory (%s), and the restore drill wants %.1f times the database's size (%d MiB)",
			free>>20, dir, MinFreeFactor, int64(MinFreeFactor*float64(size))>>20)}
	}

	var id [4]byte
	if _, err := randRead(id[:]); err != nil {
		return nil, err
	}
	name := fmt.Sprintf("%s%s_%x", ScratchPrefix, scratchTag(current), id)
	stmt, err := scratchStatement(ctx, conn, name, c.Template)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Exec(ctx, stmt); err != nil {
		return nil, fmt.Errorf("create the scratch database %s: %w", name, err)
	}
	rep := &DrillReport{Scratch: name}
	defer func() {
		// The scratch database never survives the drill, not even a canceled one.
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dropTimeout)
		defer cancel()
		if derr := dropScratch(dctx, conn, name); derr != nil {
			c.log().Error("could not drop the scratch database of a restore drill; it is dropped at the next start", "database", name, "err", derr)
		}
	}()
	if c.afterCreate != nil {
		c.afterCreate(name)
	}
	if err := c.openScratch(ctx, conn, name); err != nil {
		return rep, err
	}

	// M5 review S1: the archive goes in as the restore role, never the owner.
	scratchURL, err := pgtools.DatabaseURLFor(c.restoreURL(), name)
	if err != nil {
		return rep, err
	}
	tools := *c.Tools
	tools.DatabaseURL = scratchURL
	scratch := &tools
	var skippedSide []string
	ar, err := c.pass(ctx, src, keys, func(r io.Reader) error {
		opts := pgtools.RestoreOptions{Untrusted: true}
		// M7-D06 (review C1): pgvector is created by the owner, where it
		// may, never from the dump; without it the side tables stay out.
		list, dump, err := scratch.PeekList(ctx, r)
		if err != nil {
			return err
		}
		if listUsesVector(list) {
			kept, changed, skipped := filterVectorList(list, !c.scratchVector(ctx, name))
			if changed {
				path, err := writeList(kept)
				if err != nil {
					return err
				}
				defer func() { _ = os.Remove(path) }()
				opts.UseList, skippedSide = path, skipped
			}
		}
		return scratch.Restore(ctx, dump, opts)
	}, func(m Manifest, database string, r io.Reader) error {
		if c.Apps == nil || database != drillApp(m) {
			return nil
		}
		return c.drillCopy(ctx, r)
	})
	if ar != nil {
		rep.ArchiveReport = *ar
	}
	if err != nil {
		if ar != nil {
			return rep, fmt.Errorf("the dump does not restore: %w", err)
		}
		return rep, err
	}
	if rep.Manifest.Scope.Kind != "instance" {
		return rep, &SkipError{"the restore drill needs a whole-instance archive, this one holds a single base"}
	}

	sc, err := db.Connect(ctx, scratch.DatabaseURL)
	if err != nil {
		return rep, fmt.Errorf("connect to the scratch database: %w", err)
	}
	defer func() { _ = sc.Close(context.WithoutCancel(ctx)) }()
	if c.afterRestore != nil {
		c.afterRestore(sc)
	}
	for _, t := range rep.Trailer.Tables {
		if slices.Contains(skippedSide, t.Schema+"."+t.Table) {
			continue
		}
		var n int64
		if err := sc.QueryRow(ctx, "SELECT count(*) FROM "+sqlbuilder.Ident(t.Schema, t.Table)).Scan(&n); err != nil {
			rep.Mismatches = append(rep.Mismatches, fmt.Sprintf("%s.%s: cannot be counted after the restore: %v", t.Schema, t.Table, err))
			continue
		}
		rep.Tables++
		rep.Rows += n
		if n != t.Rows {
			rep.Mismatches = append(rep.Mismatches, fmt.Sprintf("%s.%s: the archive says %d rows, the restore has %d", t.Schema, t.Table, t.Rows, n))
		}
	}
	if len(rep.Mismatches) > 0 {
		shown := rep.Mismatches[:min(len(rep.Mismatches), 5)]
		more := ""
		if len(rep.Mismatches) > len(shown) {
			more = fmt.Sprintf(" (and %d more)", len(rep.Mismatches)-len(shown))
		}
		return rep, fmt.Errorf("the restored row counts differ from the archive's: %s%s", strings.Join(shown, "; "), more)
	}

	if len(skippedSide) > 0 {
		rep.VectorsNotVerified = skippedSide
	}
	if err := c.judgeApp(rep); err != nil {
		return rep, err
	}
	c.amcheck(ctx, sc, scratch, rep)
	if rep.AmcheckStatus == AmcheckFailed {
		return rep, fmt.Errorf("pg_amcheck found corruption in the restored copy: %s", rep.AmcheckDetail)
	}
	return rep, nil
}

// amcheck runs pg_amcheck on the scratch database and records the outcome.
// Missing tools or rights skip it, with the reason; corruption fails it.
func (c *Checker) amcheck(ctx context.Context, sc *pgx.Conn, scratch *pgtools.Tools, rep *DrillReport) {
	if _, err := scratch.FindAmcheck(); err != nil {
		rep.AmcheckStatus, rep.AmcheckDetail = AmcheckSkipped, err.Error()
		return
	}
	if _, err := sc.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS amcheck`); err != nil {
		rep.AmcheckStatus, rep.AmcheckDetail = AmcheckSkipped, "the amcheck extension cannot be installed in the scratch database: "+err.Error()
		return
	}
	out, err := scratch.Amcheck(ctx)
	if err != nil {
		rep.AmcheckStatus = AmcheckFailed
		rep.AmcheckDetail = strings.TrimSpace(out + " " + err.Error())
		return
	}
	rep.AmcheckStatus = AmcheckOK
}

// dropTimeout bounds dropping the scratch database.
const dropTimeout = 2 * time.Minute

func randRead(p []byte) (int, error) { return rand.Read(p) }
