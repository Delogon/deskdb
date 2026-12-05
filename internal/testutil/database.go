package testutil

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	neturl "net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Delogon/deskdb/internal/db"
)

// Every test binary gets a database of its own, so that `go test ./...` runs
// the packages that need PostgreSQL side by side instead of one after the
// other. The databases live next to the one DESKDB_TEST_DATABASE_URL names
// (called <test> below), on the same server:
//
//   - <test>_tpl is a template with every migration applied. It is brought up
//     to date by whichever binary comes first, and rebuilt when its migrations
//     no longer match the code (a migration changed on a branch, say).
//   - <test>_p_<pid> is a copy of the template for one test binary. The binary
//     holds ownerLockKey in it for as long as it runs.
//
// <test> itself is only used to create and drop the others. A binary drops
// the copies, and the scratch databases named after them, that no running
// binary holds any more, so they do not pile up.
const (
	// adminLockKey serialises template upkeep, copies and clean-up between
	// test binaries. It is taken in <test>.
	adminLockKey int64 = 0x7465737461646d
	// ownerLockKey marks a database copy as in use. It is taken in the copy.
	ownerLockKey int64 = 0x746573746f776e
)

var processDB struct {
	once sync.Once
	url  string
	err  error
	// owner holds ownerLockKey in the copy until the binary exits.
	owner *pgx.Conn
}

// DatabaseURL returns the URL of this test binary's own database, migrated
// and created on first use. The test is skipped when DESKDB_TEST_DATABASE_URL
// is not set, and when it belongs to another shard.
//
// Tests that need further databases of their own create them on the same
// server and name them after this database with a suffix (for example
// "<name>_restore"), so that they are cleaned up with it.
func DatabaseURL(t testing.TB) string {
	t.Helper()
	base := os.Getenv("DESKDB_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("DESKDB_TEST_DATABASE_URL is not set")
	}
	if base == os.Getenv("DESKDB_DATABASE_URL") {
		t.Fatal("DESKDB_TEST_DATABASE_URL must not name the development database: the tests empty it")
	}
	SkipOtherShards(t)
	processDB.once.Do(func() {
		processDB.url, processDB.err = setUpProcessDatabase(base)
	})
	if processDB.err != nil {
		t.Fatalf("test database: %v", processDB.err)
	}
	return processDB.url
}

// SkipOtherShards skips the test unless it belongs to the shard that
// DESKDB_TEST_SHARD ("2/4": the second of four) names. Without the variable
// every test belongs. Subtests go with their top-level test. CI splits the
// slowest package this way across jobs.
func SkipOtherShards(t testing.TB) {
	t.Helper()
	spec := os.Getenv("DESKDB_TEST_SHARD")
	if spec == "" {
		return
	}
	index, count, err := parseShard(spec)
	if err != nil {
		t.Fatalf("DESKDB_TEST_SHARD: %v", err)
	}
	if shardOf(t.Name(), count) != index {
		t.Skipf("in another shard than %s", spec)
	}
}

func parseShard(spec string) (index, count int, err error) {
	i, n, ok := strings.Cut(spec, "/")
	// 16 bits are plenty, and keep the conversions below in range.
	index16, err1 := strconv.ParseUint(i, 10, 16)
	count16, err2 := strconv.ParseUint(n, 10, 16)
	if !ok || err1 != nil || err2 != nil || count16 < 1 || index16 < 1 || index16 > count16 {
		return 0, 0, fmt.Errorf("%q is not of the form i/n with 1 <= i <= n", spec)
	}
	return int(index16), int(count16), nil
}

// shardOf returns the shard, from 1, of a test by the name of its top-level
// test.
func shardOf(name string, count int) int {
	top, _, _ := strings.Cut(name, "/")
	h := fnv.New32a()
	_, _ = h.Write([]byte(top))
	n := uint32(max(1, min(count, 1<<16))) //nolint:gosec // bounded to 1..65536 just above
	return int(h.Sum32()%n) + 1
}

func setUpProcessDatabase(base string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	u, err := neturl.Parse(base)
	if err != nil {
		return "", fmt.Errorf("parse DESKDB_TEST_DATABASE_URL: %w", err)
	}
	name := strings.TrimPrefix(u.Path, "/")
	if name == "" {
		return "", errors.New("DESKDB_TEST_DATABASE_URL names no database")
	}
	template := name + "_tpl"
	copyName := name + "_p_" + strconv.Itoa(os.Getpid())
	urlOf := func(db string) string {
		v := *u
		v.Path = "/" + db
		return v.String()
	}

	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		return "", fmt.Errorf("connect: %w", err)
	}
	defer func() { _ = admin.Close(context.Background()) }()
	if _, err := admin.Exec(ctx, `SELECT pg_advisory_lock($1)`, adminLockKey); err != nil {
		return "", fmt.Errorf("lock: %w", err)
	}
	// Closing the connection releases the lock too; this is for clarity.
	defer func() { _, _ = admin.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, adminLockKey) }()

	if err := dropAbandoned(ctx, admin, name+"_p_"); err != nil {
		return "", err
	}
	if err := migrateTemplate(ctx, admin, template, urlOf(template)); err != nil {
		return "", err
	}
	if err := createFromTemplate(ctx, admin, copyName, template); err != nil {
		return "", err
	}
	owner, err := pgx.Connect(ctx, urlOf(copyName))
	if err != nil {
		return "", fmt.Errorf("connect to %s: %w", copyName, err)
	}
	if _, err := owner.Exec(ctx, `SELECT pg_advisory_lock($1)`, ownerLockKey); err != nil {
		_ = owner.Close(ctx)
		return "", fmt.Errorf("claim %s: %w", copyName, err)
	}
	processDB.owner = owner
	return urlOf(copyName), nil
}

// dropAbandoned drops the copies (prefix<pid>) that no binary holds, and the
// scratch databases named after them.
func dropAbandoned(ctx context.Context, admin *pgx.Conn, prefix string) error {
	held := map[string]bool{}
	rows, err := admin.Query(ctx, `
		SELECT d.datname FROM pg_locks l JOIN pg_database d ON d.oid = l.database
		WHERE l.locktype = 'advisory' AND l.granted AND l.objsubid = 1
		  AND ((l.classid::bigint << 32) | l.objid::bigint) = $1`, ownerLockKey)
	if err != nil {
		return fmt.Errorf("list test databases in use: %w", err)
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		held[n] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	var names []string
	rows, err = admin.Query(ctx, `SELECT datname FROM pg_database WHERE starts_with(datname, $1)`, prefix)
	if err != nil {
		return fmt.Errorf("list test databases: %w", err)
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		names = append(names, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, n := range names {
		// prefix<pid> or prefix<pid>_<suffix>: the owner is prefix<pid>.
		pid, _, _ := strings.Cut(strings.TrimPrefix(n, prefix), "_")
		if held[prefix+pid] {
			continue
		}
		if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{n}.Sanitize()+" WITH (FORCE)"); err != nil {
			return fmt.Errorf("drop abandoned test database %s: %w", n, err)
		}
	}
	return nil
}

// migrateTemplate creates the template when it is missing and applies the
// migrations it lacks. A template whose migrations no longer match the code
// is rebuilt.
func migrateTemplate(ctx context.Context, admin *pgx.Conn, template, url string) error {
	migrations, err := db.LoadMigrations()
	if err != nil {
		return err
	}
	apply := func() error {
		var exists bool
		if err := admin.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, template).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{template}.Sanitize()); err != nil {
				return fmt.Errorf("create %s: %w", template, err)
			}
		}
		pool, err := db.Open(ctx, url, 2)
		if err != nil {
			return err
		}
		defer pool.Close()
		_, err = migrations.Apply(ctx, pool)
		return err
	}
	if err := apply(); err != nil {
		// Start over once from an empty template; a second failure is the
		// migrations' own.
		if _, derr := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{template}.Sanitize()+" WITH (FORCE)"); derr != nil {
			return fmt.Errorf("migrate %s: %w (and dropping it failed: %v)", template, err, derr)
		}
		if err := apply(); err != nil {
			return fmt.Errorf("migrate %s: %w", template, err)
		}
	}
	return nil
}

// createFromTemplate creates name as a copy of template. A connection to the
// template that is just closing makes PostgreSQL refuse the copy for a moment,
// so it is tried again.
func createFromTemplate(ctx context.Context, admin *pgx.Conn, name, template string) error {
	if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
		return fmt.Errorf("drop %s: %w", name, err)
	}
	sql := "CREATE DATABASE " + pgx.Identifier{name}.Sanitize() + " TEMPLATE " + pgx.Identifier{template}.Sanitize()
	for attempt := 0; ; attempt++ {
		_, err := admin.Exec(ctx, sql)
		var pgErr *pgconn.PgError
		if err == nil || attempt == 50 || !errors.As(err, &pgErr) || pgErr.Code != "55006" { // object_in_use
			if err != nil {
				return fmt.Errorf("create %s from %s: %w", name, template, err)
			}
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
}
