package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/backup/crypt"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/testutil"
)

// Restore verification (M5-S06). These tests need the test database and the
// PostgreSQL client programs, as the backup tests of internal/integration do.

type verifyEnv struct {
	pool *pgxpool.Pool
	url  string
	// admin is the bootstrap superuser URL, for creating a test role.
	admin string
	tg    *pgtools.Tools
	ch    *Checker
	db    string
}

func newVerifyEnv(t *testing.T) *verifyEnv {
	t.Helper()
	app := testutil.DB(t)
	// Backups and drills run as the owner role (M5-S09), like `deskdb backup verify`.
	pool := testutil.OwnerPool(t, app)
	raw := testutil.OwnerURL(t, app)
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	tools := &pgtools.Tools{DatabaseURL: raw}
	if _, err := tools.Check(context.Background()); err != nil {
		t.Skipf("the PostgreSQL client programs are not usable here: %v", err)
	}
	testutil.Reset(t, app)
	testutil.NewUser(t, app, "ada@example.org", "Ada")
	testutil.NewUser(t, app, "bob@example.org", "Bob")
	// The archive is restored as the runtime role (M5 review S1), as maintain does.
	ch := &Checker{Tools: tools, OwnerURL: raw, RestoreURL: app.Config().ConnString()}
	var num int
	if err := pool.QueryRow(context.Background(), `SELECT current_setting('server_version_num')::int`).Scan(&num); err == nil && num < 180000 {
		ch.Template = "template1" // where the tests' stand-in for uuidv7() lives
	}
	return &verifyEnv{pool: pool, url: raw, admin: testutil.AdminURL(t, app), tg: tools, ch: ch, db: strings.TrimPrefix(u.Path, "/")}
}

// archive writes a plain whole-instance archive of the test database.
func (v *verifyEnv) archive(t *testing.T) []byte {
	t.Helper()
	e := &Engine{Pool: v.pool, DataDir: t.TempDir(), Version: "test", Tools: v.tg}
	var buf bytes.Buffer
	if _, err := e.Backup(context.Background(), &buf, Instance()); err != nil {
		t.Fatalf("backup: %v", err)
	}
	return buf.Bytes()
}

func (v *verifyEnv) encrypted(t *testing.T, plain []byte, pass string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := crypt.NewEncryptWriter(&buf, crypt.KeySource{Passphrase: pass})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// repack rewrites an archive. edit may change the body of an entry (the
// trailer's checksum of it follows, so the archive stays consistent) and
// edit of the trailer changes what the trailer claims.
func repack(t *testing.T, archive []byte, edit func(name string, body []byte) []byte, trailer func(*Trailer)) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	type entry struct {
		name string
		body []byte
	}
	var entries []entry
	var tl Trailer
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		if h.Name == trailerName {
			if err := json.Unmarshal(body, &tl); err != nil {
				t.Fatal(err)
			}
			continue
		}
		entries = append(entries, entry{h.Name, body})
	}
	changed := map[string]EntryInfo{}
	for i := range entries {
		if edit == nil {
			break
		}
		nb := edit(entries[i].name, entries[i].body)
		if !bytes.Equal(nb, entries[i].body) {
			sum := sha256.Sum256(nb)
			changed[entries[i].name] = EntryInfo{Name: entries[i].name, Size: int64(len(nb)), SHA256: hex.EncodeToString(sum[:])}
			entries[i].body = nb
		}
	}
	for i, e := range tl.Entries {
		if c, ok := changed[e.Name]; ok {
			tl.Entries[i].Size, tl.Entries[i].SHA256 = c.Size, c.SHA256
		}
	}
	if trailer != nil {
		trailer(&tl)
	}
	tb, _ := json.Marshal(tl)
	entries = append(entries, entry{trailerName, tb})

	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o600, Size: int64(len(e.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), zw.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// rewriteDump returns an edit that replaces the dump: the first chunk holds
// f(dump) and the rest are emptied. It needs the whole dump up front.
func rewriteDump(t *testing.T, archive []byte, f func([]byte) []byte) func(string, []byte) []byte {
	t.Helper()
	zr, _ := gzip.NewReader(bytes.NewReader(archive))
	tr := tar.NewReader(zr)
	var dump []byte
	firstChunk := ""
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(tr)
		if strings.HasPrefix(h.Name, dumpDir) {
			if firstChunk == "" {
				firstChunk = h.Name
			}
			dump = append(dump, body...)
		}
	}
	nd := f(dump)
	return func(name string, body []byte) []byte {
		switch {
		case name == firstChunk:
			return nd
		case strings.HasPrefix(name, dumpDir):
			return nil
		}
		return body
	}
}

func scratchExists(t *testing.T, v *verifyEnv, name string) bool {
	t.Helper()
	var n int
	if err := v.pool.QueryRow(context.Background(), `SELECT count(*) FROM pg_database WHERE datname = $1`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

func ownScratchNames(t *testing.T, v *verifyEnv) []string {
	t.Helper()
	rows, err := v.pool.Query(context.Background(), `SELECT datname FROM pg_database WHERE starts_with(datname, $1)`, ScratchPrefix)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		if ownScratch(n, v.db) {
			out = append(out, n)
		}
	}
	return out
}

func TestCheckArchiveReadsPlainAndEncryptedArchives(t *testing.T) {
	v := newVerifyEnv(t)
	plain := v.archive(t)
	rep, err := v.ch.CheckArchive(context.Background(), bytes.NewReader(plain), crypt.KeySource{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Encrypted || rep.DumpEntries < 10 || rep.Entries < 3 || rep.Manifest.Kind != Kind || rep.Bytes != int64(len(plain)) {
		t.Fatalf("plain report: %+v", rep)
	}
	enc := v.encrypted(t, plain, "correct horse")
	rep, err = v.ch.CheckArchive(context.Background(), bytes.NewReader(enc), crypt.KeySource{Passphrase: "correct horse"})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Encrypted || rep.DumpEntries < 10 {
		t.Fatalf("encrypted report: %+v", rep)
	}
}

func TestCheckArchiveCatchesDamage(t *testing.T) {
	v := newVerifyEnv(t)
	plain := v.archive(t)
	enc := v.encrypted(t, plain, "pw")
	flip := func(b []byte, at int) []byte {
		c := bytes.Clone(b)
		c[at] ^= 0x40
		return c
	}
	check := func(what string, archive []byte, keys crypt.KeySource, want string) {
		t.Helper()
		_, err := v.ch.CheckArchive(context.Background(), bytes.NewReader(archive), keys)
		if err == nil {
			t.Errorf("%s: no error", what)
			return
		}
		if want != "" && !strings.Contains(err.Error(), want) && !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", what, err)
		}
	}
	check("a flipped byte in a plain archive", flip(plain, len(plain)/2), crypt.KeySource{}, "")
	check("a truncated plain archive", plain[:len(plain)-200], crypt.KeySource{}, "")
	check("a flipped byte in an encrypted archive", flip(enc, len(enc)/2), crypt.KeySource{Passphrase: "pw"}, "damaged")
	check("an encrypted archive cut short", enc[:len(enc)-300], crypt.KeySource{Passphrase: "pw"}, "incomplete")
	check("an encrypted archive with the wrong key", enc, crypt.KeySource{Passphrase: "nope"}, "wrong")
	// An entry whose checksum is not the trailer's.
	bad := repack(t, plain, nil, func(tl *Trailer) { tl.Entries[1].SHA256 = strings.Repeat("0", 64) })
	check("a trailer that disagrees with an entry", bad, crypt.KeySource{}, "checksum mismatch")
}

func TestCheckArchiveCatchesADumpThatPgRestoreCannotRead(t *testing.T) {
	v := newVerifyEnv(t)
	plain := v.archive(t)
	junk := repack(t, plain, rewriteDump(t, plain, func([]byte) []byte { return []byte("this is not a pg_dump archive at all") }), nil)
	// The archive itself is consistent: every checksum matches.
	if _, err := verifyArchive(bytes.NewReader(junk)); err != nil {
		t.Fatalf("the repacked archive should be consistent: %v", err)
	}
	_, err := v.ch.CheckArchive(context.Background(), bytes.NewReader(junk), crypt.KeySource{})
	if err == nil || !strings.Contains(err.Error(), "pg_restore cannot read the dump") {
		t.Fatalf("got %v", err)
	}
}

func TestDrillRestoresAndDropsTheScratchDatabase(t *testing.T) {
	v := newVerifyEnv(t)
	plain := v.archive(t)
	var scratch string
	v.ch.afterCreate = func(name string) {
		scratch = name
		if !ownScratch(name, v.db) || !strings.HasPrefix(name, ScratchPrefix+v.db+"_") {
			t.Errorf("scratch name %q is not made from the database name %q", name, v.db)
		}
	}
	rep, err := v.ch.Drill(context.Background(), bytes.NewReader(plain), crypt.KeySource{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Tables < 20 || rep.Rows < 2 || len(rep.Mismatches) != 0 || rep.Scratch != scratch {
		t.Fatalf("report: %+v", rep)
	}
	if rep.AmcheckStatus != AmcheckOK && rep.AmcheckStatus != AmcheckSkipped {
		t.Fatalf("amcheck: %q %s", rep.AmcheckStatus, rep.AmcheckDetail)
	}
	if scratchExists(t, v, scratch) {
		t.Fatalf("the scratch database %s survived", scratch)
	}
	// An encrypted archive restores through the same pass.
	enc := v.encrypted(t, plain, "pw")
	if _, err := v.ch.Drill(context.Background(), bytes.NewReader(enc), crypt.KeySource{Passphrase: "pw"}); err != nil {
		t.Fatalf("encrypted: %v", err)
	}
}

// M5 review S1: the archive's SQL runs as the runtime role, never as the
// owner. The restored objects belong to the runtime role and the connection
// the drill reads the copy with is that role's.
func TestDrillRestoresAsTheRuntimeRole(t *testing.T) {
	v := newVerifyEnv(t)
	ctx := context.Background()
	var appRole, ownerRole string
	if err := v.pool.QueryRow(ctx, `SELECT current_user`).Scan(&ownerRole); err != nil {
		t.Fatal(err)
	}
	ac, err := pgx.Connect(ctx, v.ch.RestoreURL)
	if err != nil {
		t.Fatal(err)
	}
	if err := ac.QueryRow(ctx, `SELECT current_user`).Scan(&appRole); err != nil {
		t.Fatal(err)
	}
	_ = ac.Close(ctx)
	if appRole == ownerRole {
		t.Skipf("the test database has one role (%s)", appRole)
	}
	var checked bool
	v.ch.afterRestore = func(sc *pgx.Conn) {
		checked = true
		var who string
		if err := sc.QueryRow(ctx, `SELECT current_user`).Scan(&who); err != nil || who != appRole {
			t.Errorf("the drill reads the copy as %q (%v), not as %q", who, err, appRole)
		}
		rows, err := sc.Query(ctx, `SELECT DISTINCT pg_get_userbyid(c.relowner)
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast')
			  AND n.nspname NOT LIKE 'pg_temp%' AND n.nspname NOT LIKE 'pg_toast_temp%'`)
		if err != nil {
			t.Error(err)
			return
		}
		owners, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Error(err)
		}
		if len(owners) != 1 || owners[0] != appRole {
			t.Errorf("the restored relations belong to %v, want only %s", owners, appRole)
		}
		var schemas int
		if err := sc.QueryRow(ctx, `SELECT count(*) FROM pg_namespace WHERE nspname = 'deskdb' AND pg_get_userbyid(nspowner) = $1`, appRole).Scan(&schemas); err != nil || schemas != 1 {
			t.Errorf("the schema deskdb in the copy does not belong to %s (%d, %v)", appRole, schemas, err)
		}
	}
	rep, err := v.ch.Drill(ctx, bytes.NewReader(v.archive(t)), crypt.KeySource{})
	if err != nil {
		t.Fatal(err)
	}
	if !checked || len(rep.Mismatches) != 0 {
		t.Fatalf("checked %v, report %+v", checked, rep)
	}
}

// A single-role setup (no separate runtime role) restores as the owner.
func TestDrillWithOneRole(t *testing.T) {
	v := newVerifyEnv(t)
	ch := &Checker{Tools: v.tg, OwnerURL: v.url, Template: v.ch.Template}
	var who string
	ch.afterRestore = func(sc *pgx.Conn) { _ = sc.QueryRow(context.Background(), `SELECT current_user`).Scan(&who) }
	rep, err := ch.Drill(context.Background(), bytes.NewReader(v.archive(t)), crypt.KeySource{})
	if err != nil {
		t.Fatal(err)
	}
	var owner string
	if err := v.pool.QueryRow(context.Background(), `SELECT current_user`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if who != owner || len(rep.Mismatches) != 0 {
		t.Fatalf("restored as %q, want %q; report %+v", who, owner, rep)
	}
}

func TestDrillCatchesADumpThatDoesNotRestore(t *testing.T) {
	v := newVerifyEnv(t)
	plain := v.archive(t)
	// A dump that was cut short: its table of contents reads, its data does not.
	cut := repack(t, plain, rewriteDump(t, plain, func(d []byte) []byte { return d[:len(d)*6/10] }), nil)
	var scratch string
	v.ch.afterCreate = func(name string) { scratch = name }
	rep, err := v.ch.Drill(context.Background(), bytes.NewReader(cut), crypt.KeySource{})
	if err == nil || !strings.Contains(err.Error(), "does not restore") {
		t.Fatalf("a truncated dump: %v", err)
	}
	if rep == nil || scratch == "" || scratchExists(t, v, scratch) {
		t.Fatalf("the scratch database %q survived a failed restore", scratch)
	}
	junk := repack(t, plain, rewriteDump(t, plain, func([]byte) []byte { return []byte("junk") }), nil)
	if _, err := v.ch.Drill(context.Background(), bytes.NewReader(junk), crypt.KeySource{}); err == nil {
		t.Fatal("a junk dump restored")
	}
}

func TestDrillCatchesARowCountMismatch(t *testing.T) {
	v := newVerifyEnv(t)
	plain := v.archive(t)
	wrong := repack(t, plain, nil, func(tl *Trailer) {
		for i, tb := range tl.Tables {
			if tb.Schema == "deskdb" && tb.Table == "users" {
				tl.Tables[i].Rows += 3
			}
		}
	})
	rep, err := v.ch.Drill(context.Background(), bytes.NewReader(wrong), crypt.KeySource{})
	if err == nil || !strings.Contains(err.Error(), "deskdb.users") || !strings.Contains(err.Error(), "differ") {
		t.Fatalf("got %v", err)
	}
	if len(rep.Mismatches) != 1 {
		t.Fatalf("mismatches: %v", rep.Mismatches)
	}
}

func TestDrillSkipsWithAReason(t *testing.T) {
	v := newVerifyEnv(t)
	plain := v.archive(t)

	v.ch.free = func(context.Context, *pgx.Conn) (int64, string) { return 1 << 20, "/var/lib/postgresql/data" }
	_, err := v.ch.Drill(context.Background(), bytes.NewReader(plain), crypt.KeySource{})
	var skip *SkipError
	if !errors.As(err, &skip) || !strings.Contains(skip.Reason, "free") || !strings.Contains(skip.Reason, "2.5") {
		t.Fatalf("too little free space: %v", err)
	}
	// Plenty of room, or none to measure: the drill runs.
	v.ch.free = func(context.Context, *pgx.Conn) (int64, string) { return 1 << 40, "/x" }
	if _, err := v.ch.Drill(context.Background(), bytes.NewReader(plain), crypt.KeySource{}); err != nil {
		t.Fatalf("with room: %v", err)
	}
	v.ch.free = nil

	// Another drill holds the lock.
	conn, err := v.pool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(context.Background(), `SELECT pg_advisory_lock($1)`, DrillLockKey); err != nil {
		t.Fatal(err)
	}
	_, err = v.ch.Drill(context.Background(), bytes.NewReader(plain), crypt.KeySource{})
	_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, DrillLockKey)
	conn.Release()
	if !errors.As(err, &skip) || !strings.Contains(skip.Reason, "another") {
		t.Fatalf("a running drill: %v", err)
	}
}

func TestDrillSkipsWhenTheRoleMayNotCreateDatabases(t *testing.T) {
	v := newVerifyEnv(t)
	role := "deskdb_verify_nocreate_" + strings.ReplaceAll(v.db, "-", "_")
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, v.admin)
	if err != nil {
		t.Skipf("cannot connect as the bootstrap role: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close(ctx) })
	if _, err := admin.Exec(ctx, "CREATE ROLE "+pgx.Identifier{role}.Sanitize()+" LOGIN PASSWORD 'pw' NOCREATEDB"); err != nil {
		t.Skipf("cannot create a role to test with: %v", err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(ctx, "DROP ROLE IF EXISTS "+pgx.Identifier{role}.Sanitize()) })
	u, _ := url.Parse(v.url)
	u.User = url.UserPassword(role, "pw")
	ch := &Checker{Tools: v.tg, OwnerURL: u.String(), Template: v.ch.Template}
	_, err = ch.Drill(ctx, bytes.NewReader(v.archive(t)), crypt.KeySource{})
	var skip *SkipError
	if errors.As(err, &skip) {
		if !strings.Contains(skip.Reason, "CREATEDB") {
			t.Fatalf("reason: %s", skip.Reason)
		}
		return
	}
	t.Skipf("the server does not let the test role connect with a password (%v)", err)
}

func TestLeftoverScratchDatabasesAreDroppedAtStartAndOnlyOurOwn(t *testing.T) {
	v := newVerifyEnv(t)
	ctx := context.Background()
	mk := func(name string) {
		if _, err := v.pool.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()+" TEMPLATE template0"); err != nil {
			t.Skipf("cannot create databases here: %v", err)
		}
		t.Cleanup(func() {
			_, _ = v.pool.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
		})
	}
	mine1 := ScratchPrefix + v.db + "_0badcafe"
	mine2 := ScratchPrefix + v.db + "_deadbeef"
	// Another database's scratch database, one with a name that is not ours,
	// and one for a database whose name merely starts like ours.
	other := ScratchPrefix + "some_other_db_0badcafe"
	notours := ScratchPrefix + v.db + "_keepme"
	longer := ScratchPrefix + v.db + "_x_0badcafe"
	for _, n := range []string{mine1, mine2, other, notours, longer} {
		mk(n)
	}
	// A crashed drill's process held no lock any more: cleanup at start.
	dropped, err := v.ch.CleanupLeftovers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(dropped) != 2 {
		t.Fatalf("dropped %v", dropped)
	}
	for _, n := range []string{mine1, mine2} {
		if scratchExists(t, v, n) {
			t.Errorf("%s survived the cleanup", n)
		}
	}
	for _, n := range []string{other, notours, longer} {
		if !scratchExists(t, v, n) {
			t.Errorf("%s belongs to somebody else and must stay", n)
		}
	}
	// A drill that starts also cleans up first.
	mk(mine1)
	if _, err := v.ch.Drill(ctx, bytes.NewReader(v.archive(t)), crypt.KeySource{}); err != nil {
		t.Fatal(err)
	}
	if scratchExists(t, v, mine1) {
		t.Errorf("a drill left %s", mine1)
	}
	if names := ownScratchNames(t, v); len(names) != 0 {
		t.Errorf("scratch databases left: %v", names)
	}
}

func TestACanceledDrillStillDropsItsScratchDatabase(t *testing.T) {
	v := newVerifyEnv(t)
	plain := v.archive(t)
	ctx, cancel := context.WithCancel(context.Background())
	var scratch string
	v.ch.afterCreate = func(name string) { scratch = name; cancel() } // as if the process were told to stop
	_, err := v.ch.Drill(ctx, bytes.NewReader(plain), crypt.KeySource{})
	if err == nil {
		t.Fatal("a canceled drill succeeded")
	}
	if scratch == "" || scratchExists(t, v, scratch) {
		t.Fatalf("scratch database %q survived", scratch)
	}
}

func TestAmcheckIsRunOnTheCopyAndCorruptionFailsTheDrill(t *testing.T) {
	v := newVerifyEnv(t)
	plain := v.archive(t)
	dir := t.TempDir()
	script := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// The script records its arguments, so the test sees that the checks are
	// heap and index checks with --heapallindexed on the scratch database.
	log := filepath.Join(dir, "args")
	ok := script("ok", `echo "$@" > `+log+`; exit 0`)
	bad := script("bad", `echo 'heap table "x", block 0: line pointer is corrupt'; exit 2`)

	tools := *v.tg
	tools.PgAmcheck = ok
	// The superuser stands in for an owner that may install amcheck: it
	// installs it in the empty scratch database and lets the runtime role,
	// which restores and checks the copy, run it (M5 review S1).
	ch := &Checker{Tools: &tools, OwnerURL: v.admin, RestoreURL: v.ch.RestoreURL, Template: v.ch.Template}
	rep, err := ch.Drill(context.Background(), bytes.NewReader(plain), crypt.KeySource{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.AmcheckStatus == AmcheckSkipped && strings.Contains(rep.AmcheckDetail, "extension") {
		t.Skipf("amcheck cannot be installed here: %s", rep.AmcheckDetail)
	}
	if rep.AmcheckStatus != AmcheckOK {
		t.Fatalf("amcheck: %q %s", rep.AmcheckStatus, rep.AmcheckDetail)
	}
	args, _ := os.ReadFile(log)
	if !strings.Contains(string(args), "--heapallindexed") || !strings.Contains(string(args), rep.Scratch) {
		t.Fatalf("pg_amcheck was run with %q", args)
	}
	if strings.Contains(string(args), "PGPASSWORD") {
		t.Fatalf("a password on the command line: %q", args)
	}

	tools.PgAmcheck = bad
	if rep, err = ch.Drill(context.Background(), bytes.NewReader(plain), crypt.KeySource{}); err == nil || rep.AmcheckStatus != AmcheckFailed ||
		!strings.Contains(err.Error(), "line pointer is corrupt") {
		t.Fatalf("corruption: %v / %+v", err, rep)
	}
	tools.PgAmcheck = filepath.Join(dir, "missing")
	rep, err = ch.Drill(context.Background(), bytes.NewReader(plain), crypt.KeySource{})
	if err != nil || rep.AmcheckStatus != AmcheckSkipped || rep.AmcheckDetail == "" {
		t.Fatalf("no pg_amcheck: %v / %+v", err, rep)
	}
}

// The real pg_amcheck, run as the runtime role on a copy where an owner that
// may install amcheck prepared it (M5 review S1). Skipped where no
// pg_amcheck is installed.
func TestRealAmcheckRunsAsTheRuntimeRole(t *testing.T) {
	v := newVerifyEnv(t)
	tools := *v.tg
	if _, err := tools.FindAmcheck(); err != nil {
		found, _ := filepath.Glob("/usr/lib/postgresql/*/bin/pg_amcheck")
		if len(found) == 0 {
			t.Skip("no pg_amcheck here")
		}
		tools.PgAmcheck = found[len(found)-1]
	}
	ch := &Checker{Tools: &tools, OwnerURL: v.admin, RestoreURL: v.ch.RestoreURL, Template: v.ch.Template}
	rep, err := ch.Drill(context.Background(), bytes.NewReader(v.archive(t)), crypt.KeySource{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.AmcheckStatus != AmcheckOK {
		t.Fatalf("amcheck: %q %s", rep.AmcheckStatus, rep.AmcheckDetail)
	}
}
