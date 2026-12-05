package integration

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/backup/pgtools"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/upgrade"
)

// m3Migration is the last migration of the M3 release, the layout that the
// upgrade test starts from (docs/UPGRADING.md).
const m3Migration = 27

// m3Fixture builds the database of the last release: the schema of M3, with
// seed data.
func m3Fixture(t *testing.T, suffix string) (*pgxpool.Pool, uuid.UUID) {
	t.Helper()
	pool := restoreTarget(t, suffix)
	ctx := context.Background()
	all, err := db.LoadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := all.UpTo(m3Migration).Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	ws := uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO deskdb.workspaces (id, name) VALUES ($1, 'Legacy workspace')`, ws); err != nil {
		t.Fatal(err)
	}
	return pool, ws
}

func upgradeOptions(pool *pgxpool.Pool, dir string, out *bytes.Buffer) upgrade.Options {
	return upgrade.Options{
		Pool: pool, Engine: &backup.Engine{Pool: pool, Tools: toolsFor(pool), DataDir: dir, Version: "m3"},
		DataDir: dir, Out: out, Yes: true,
	}
}

// TestUpgradeFromM3Layout restores a database of the last release's layout,
// runs the upgrade and then the smoke checks of the integration suite against
// the upgraded database.
func TestUpgradeFromM3Layout(t *testing.T) {
	pool, legacy := m3Fixture(t, "up1")
	ctx := context.Background()
	dir := t.TempDir()

	var out bytes.Buffer
	res, err := upgrade.Run(ctx, upgradeOptions(pool, dir, &out))
	if err != nil {
		t.Fatalf("upgrade: %v\n%s", err, out.String())
	}
	if len(res.Applied) == 0 || res.Applied[0] <= m3Migration {
		t.Fatalf("applied %v", res.Applied)
	}
	all, _ := db.LoadMigrations()
	if pending, err := all.Status(ctx, pool); err != nil || len(pending) != 0 {
		t.Fatalf("pending after the upgrade: %v %v", pending, err)
	}
	if res.BackupPath == "" || !strings.HasPrefix(res.BackupPath, filepath.Join(dir, "backups")) {
		t.Fatalf("no backup in the default directory: %q", res.BackupPath)
	}
	if st, err := os.Stat(res.BackupPath); err != nil || st.Size() == 0 {
		t.Fatalf("the backup is missing: %v", err)
	}
	if layout, err := db.StoredLayout(ctx, pool); err != nil || layout != db.LayoutVersion {
		t.Fatalf("layout %d %v", layout, err)
	}
	for _, want := range []string{"Pre-flight checks", "Backup written", "Applied "} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the report lacks %q:\n%s", want, out.String())
		}
	}

	// Smoke checks: the application works on the upgraded database, and the
	// data of the old layout is still there.
	s := startOn(t, pool, dir)
	admin, ws := s.admin()
	base := createBase(admin, ws.ID, "After the upgrade")
	table := createTable(admin, base.ID, "Tasks")
	addRecords(admin, table, "One", "Two")
	if got := query(admin, table.ID, api.RecordsQuery{}); len(got.Records) != 2 {
		t.Fatalf("records %d", len(got.Records))
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.workspaces WHERE id = $1`, legacy).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the workspace of the old layout is gone: %d %v", n, err)
	}

	// Running it again is a no-op.
	out.Reset()
	if res, err := upgrade.Run(ctx, upgradeOptions(pool, dir, &out)); err != nil || len(res.Applied) != 0 {
		t.Fatalf("second run: %v %v", res, err)
	}
}

func TestUpgradeDryRunChangesNothing(t *testing.T) {
	pool, _ := m3Fixture(t, "up2")
	ctx := context.Background()
	o := upgradeOptions(pool, t.TempDir(), &bytes.Buffer{})
	o.DryRun = true
	if _, err := upgrade.Run(ctx, o); err != nil {
		t.Fatal(err)
	}
	all, _ := db.LoadMigrations()
	pending, err := all.Status(ctx, pool)
	if err != nil || len(pending) == 0 {
		t.Fatalf("a dry run applied migrations: %v %v", pending, err)
	}
	if _, err := os.Stat(filepath.Join(o.DataDir, "backups")); err == nil {
		t.Fatal("a dry run wrote a backup")
	}
	var present bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('deskdb.instance_meta') IS NOT NULL`).Scan(&present); err != nil || present {
		t.Fatalf("the dry run left a table behind: %v %v", present, err)
	}
}

func TestUpgradeBackupChoices(t *testing.T) {
	ctx := context.Background()

	t.Run("an explicit path", func(t *testing.T) {
		pool, _ := m3Fixture(t, "up3")
		o := upgradeOptions(pool, t.TempDir(), &bytes.Buffer{})
		o.BackupPath = filepath.Join(t.TempDir(), "before.tar.gz")
		res, err := upgrade.Run(ctx, o)
		if err != nil || res.BackupPath != o.BackupPath {
			t.Fatalf("%v %v", res, err)
		}
		if _, err := os.Stat(o.BackupPath); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("missing backup tools stop the upgrade before any question", func(t *testing.T) {
		pool, _ := m3Fixture(t, "up3b")
		o := upgradeOptions(pool, t.TempDir(), &bytes.Buffer{})
		o.Engine.Tools = &pgtools.Tools{PgDump: filepath.Join(t.TempDir(), "absent"), DatabaseURL: os.Getenv("DESKDB_TEST_DATABASE_URL")}
		o.Yes = false
		o.Confirm = func(string, bool) (bool, error) { t.Fatal("asked a question"); return false, nil }
		_, err := upgrade.Run(ctx, o)
		if err == nil || !strings.Contains(err.Error(), "backup tools") || !strings.Contains(err.Error(), "DESKDB_PG_DUMP") {
			t.Fatalf("err = %v", err)
		}
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.schema_migrations WHERE version > $1`, m3Migration).Scan(&n); err != nil || n != 0 {
			t.Fatalf("migrations were applied: %d %v", n, err)
		}
		// Without a backup the tools are not needed.
		o.NoBackup = true
		o.Yes = true
		if _, err := upgrade.Run(ctx, o); err != nil {
			t.Fatalf("--no-backup: %v", err)
		}
	})

	t.Run("no backup", func(t *testing.T) {
		pool, _ := m3Fixture(t, "up4")
		o := upgradeOptions(pool, t.TempDir(), &bytes.Buffer{})
		o.NoBackup = true
		res, err := upgrade.Run(ctx, o)
		if err != nil || res.BackupPath != "" {
			t.Fatalf("%v %v", res, err)
		}
		if _, err := os.Stat(filepath.Join(o.DataDir, "backups")); err == nil {
			t.Fatal("a backup directory was created")
		}
	})

	t.Run("asking", func(t *testing.T) {
		pool, _ := m3Fixture(t, "up5")
		o := upgradeOptions(pool, t.TempDir(), &bytes.Buffer{})
		o.Yes = false
		// Nobody to ask: refused, nothing changed.
		if _, err := upgrade.Run(ctx, o); err == nil || !strings.Contains(err.Error(), "--yes") {
			t.Fatalf("no confirmation channel: %v", err)
		}
		// Answering no to the first question cancels.
		o.Confirm = func(string, bool) (bool, error) { return false, nil }
		if _, err := upgrade.Run(ctx, o); err == nil || !strings.Contains(err.Error(), "cancelled") {
			t.Fatalf("declined: %v", err)
		}
		all, _ := db.LoadMigrations()
		if pending, _ := all.Status(ctx, pool); len(pending) == 0 {
			t.Fatal("a declined upgrade applied migrations")
		}
		// Yes to the upgrade, no to the backup.
		var asked []string
		o.Confirm = func(q string, _ bool) (bool, error) {
			asked = append(asked, q)
			return strings.HasPrefix(q, "Apply"), nil
		}
		res, err := upgrade.Run(ctx, o)
		if err != nil || res.BackupPath != "" || len(asked) != 2 {
			t.Fatalf("%v %v %v", res, err, asked)
		}
	})

	t.Run("a new database needs no backup", func(t *testing.T) {
		pool := restoreTarget(t, "up6")
		o := upgradeOptions(pool, t.TempDir(), &bytes.Buffer{})
		res, err := upgrade.Run(ctx, o)
		if err != nil || res.BackupPath != "" || len(res.Applied) == 0 {
			t.Fatalf("%v %v", res, err)
		}
	})
}

func TestUpgradeRefusesADatabaseNewerThanTheBinary(t *testing.T) {
	pool, _ := m3Fixture(t, "up7")
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO deskdb.schema_migrations (version, name, checksum) VALUES (9999, '9999_future', 'x')`); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	_, err := upgrade.Run(ctx, upgradeOptions(pool, t.TempDir(), &out))
	if err == nil || !strings.Contains(err.Error(), "9999") || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("a newer database was not refused clearly: %v", err)
	}
	// Nothing was applied.
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deskdb.schema_migrations WHERE version > $1 AND version < 9999`, m3Migration).Scan(&n); err != nil || n != 0 {
		t.Fatalf("migrations were applied: %d %v", n, err)
	}
}

func TestUpgradeRefusesANewerDataLayout(t *testing.T) {
	pool := restoreTarget(t, "up8")
	ctx := context.Background()
	if _, err := upgrade.Run(ctx, upgradeOptions(pool, t.TempDir(), &bytes.Buffer{})); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE deskdb.instance_meta SET value = '99' WHERE key = 'layout_version'`); err != nil {
		t.Fatal(err)
	}
	_, err := upgrade.Run(ctx, upgradeOptions(pool, t.TempDir(), &bytes.Buffer{}))
	if err == nil || !strings.Contains(err.Error(), "data layout 99") {
		t.Fatalf("a newer layout was not refused: %v", err)
	}
}

func TestUpgradeRefusesWhileAnotherProcessMigrates(t *testing.T) {
	pool, _ := m3Fixture(t, "up9")
	ctx := context.Background()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	// The key of db.migrationLockKey.
	const key int64 = 0x6465736B64623031
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, key); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, key) }()
	other, err := db.Open(ctx, pool.Config().ConnString(), 2)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	o := upgradeOptions(other, t.TempDir(), &bytes.Buffer{})
	if _, err := upgrade.Run(ctx, o); err == nil || !strings.Contains(err.Error(), "migration lock") {
		t.Fatalf("a held migration lock was not reported: %v", err)
	}
}

// TestRestoreUpgradesTheDataLayout restores an archive written before the
// layout was recorded: the restore ends with the layout of this build.
func TestRestoreUpgradesTheDataLayout(t *testing.T) {
	source, _ := m3Fixture(t, "up10")
	target := restoreTarget(t, "up11")
	ctx := context.Background()
	e := &backup.Engine{Pool: source, Tools: toolsFor(source), DataDir: t.TempDir(), Version: "m3"}
	path, _ := writeArchive(t, e, backup.Instance())

	eng := &backup.Engine{Pool: target, Tools: toolsFor(target), DataDir: t.TempDir()}
	plan, err := eng.Preflight(ctx, openArchive(t, path), backup.RestoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(plan.Warnings, "\n"), "data layout") {
		t.Fatalf("the plan does not mention the layout: %v", plan.Warnings)
	}
	if _, err := eng.Restore(ctx, openArchive(t, path), backup.RestoreOptions{Plan: plan}); err != nil {
		t.Fatal(err)
	}
	if layout, err := db.StoredLayout(ctx, target); err != nil || layout != db.LayoutVersion {
		t.Fatalf("layout %d %v", layout, err)
	}
}
