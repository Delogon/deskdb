package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/backup"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/testutil"
)

// M5-S04: encrypted archives from the command line.

func newRecoveryKey(t *testing.T) *recovery.Key {
	t.Helper()
	k, err := recovery.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestRestoreReadsARecoveryKeyArchiveFromAKitOrAKeyFileAlone(t *testing.T) {
	rk := newRecoveryKey(t)
	plain := bytes.Repeat([]byte("archive "), 20000)
	path := encryptedFile(t, plain, backup.KeySource{RecoveryKeys: []*recovery.Key{rk}})
	dir := t.TempDir()

	kit := recovery.Kit{Instance: "test", SecretKey: "deskdb-sk1-whatever", RecoveryKey: rk, CheckCode: "ABCD-EFGH"}
	kitFile := filepath.Join(t.TempDir(), "kit.txt")
	// A kit that went through an editor on another system: CRLF line ends.
	if err := os.WriteFile(kitFile, []byte(strings.ReplaceAll(kit.Text(), "\n", "\r\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(t.TempDir(), "key.txt")
	if err := os.WriteFile(keyFile, []byte("  "+rk.String()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, o := range map[string]decryptOptions{
		"kit":          {KitFile: kitFile},
		"key file":     {RecoveryKeyFile: keyFile},
		"both":         {KitFile: kitFile, RecoveryKeyFile: keyFile},
		"instance key": {InstanceKeys: func() []*recovery.Key { return []*recovery.Key{newRecoveryKey(t), rk} }},
	} {
		o.Stdout, o.TempDir = io.Discard, dir
		f, cleanup, err := openForRestore(path, o)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := readAll(t, f); !bytes.Equal(got, plain) {
			t.Fatalf("%s: %d bytes decrypted, want %d", name, len(got), len(plain))
		}
		cleanup()
	}
	// The key file given on the command line wins: the instance is not asked.
	asked := false
	_, cleanup, err := openForRestore(path, decryptOptions{KitFile: kitFile, Stdout: io.Discard, TempDir: dir,
		InstanceKeys: func() []*recovery.Key { asked = true; return nil }})
	if err != nil || asked {
		t.Fatalf("asked the instance %v: %v", asked, err)
	}
	cleanup()
}

func TestRestoreNamesTheRecoveryKeyThatIsMissingOrWrong(t *testing.T) {
	rk, other := newRecoveryKey(t), newRecoveryKey(t)
	path := encryptedFile(t, []byte("x"), backup.KeySource{RecoveryKeys: []*recovery.Key{rk}})
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "other.txt")
	if err := os.WriteFile(keyFile, []byte(other.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	// Nothing given, and the instance has no keys.
	_, _, err := openForRestore(path, decryptOptions{Stdout: io.Discard, TempDir: dir})
	if err == nil || !strings.Contains(err.Error(), rk.ID()) || !strings.Contains(err.Error(), "--kit") {
		t.Fatalf("no key: %v", err)
	}
	// A key with another id.
	_, _, err = openForRestore(path, decryptOptions{RecoveryKeyFile: keyFile, Stdout: io.Discard, TempDir: dir})
	if err == nil || !strings.Contains(err.Error(), rk.ID()) || !strings.Contains(err.Error(), "rotated") {
		t.Fatalf("wrong key: %v", err)
	}
	// Files that are not what the flags say.
	junk := filepath.Join(dir, "junk")
	_ = os.WriteFile(junk, []byte("no key here"), 0o600)
	for name, o := range map[string]decryptOptions{
		"kit":      {KitFile: junk},
		"key file": {RecoveryKeyFile: junk},
		"missing":  {KitFile: filepath.Join(dir, "absent")},
	} {
		o.Stdout, o.TempDir = io.Discard, dir
		if _, _, err := openForRestore(path, o); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".deskdb-restore-") {
			t.Fatalf("a failed restore left %s behind", e.Name())
		}
	}
}

// backupEnv is the environment of a command line against the test database.
func backupEnv(t *testing.T, extra ...string) ([]string, string, *pgxpool.Pool) {
	t.Helper()
	pool := testutil.DB(t)
	testutil.Reset(t, pool)
	dir := t.TempDir()
	env := []string{
		"DESKDB_ENV=development",
		"DESKDB_DATABASE_URL=" + pool.Config().ConnConfig.ConnString(),
		"DESKDB_OWNER_DATABASE_URL=" + testutil.OwnerURL(t, pool), // M5-S09: backups and drills run as the owner
		"DESKDB_PUBLIC_ORIGIN=" + testutil.PublicOrigin,
		"DESKDB_DATA_DIR=" + dir,
	}
	for _, k := range []string{"DESKDB_PG_DUMP", "DESKDB_PG_RESTORE"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return append(env, extra...), dir, pool
}

func TestBackupEncryptsWithTheRecoveryKeyUnlessPlain(t *testing.T) {
	key := secrets.GenerateKey()
	env, dir, pool := backupEnv(t, "DESKDB_SECRET_KEY="+key)
	ctx := context.Background()
	ring, err := secrets.LoadDefault(key, "", dir)
	if err != nil {
		t.Fatal(err)
	}
	rk, err := recovery.Ensure(ctx, pool, ring)
	if err != nil {
		t.Fatal(err)
	}

	// The default: encrypted, named .enc, and only the recovery key opens it.
	out := filepath.Join(dir, "a.tar.gz.enc")
	var stderr bytes.Buffer
	if err := backupCommand(ctx, []string{"-o", out}, env, io.Discard, &stderr); err != nil {
		t.Fatalf("backup: %v\n%s", err, stderr.String())
	}
	if !strings.Contains(stderr.String(), "recovery key "+rk.ID()) {
		t.Fatalf("the report does not say how it is encrypted: %s", stderr.String())
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	h, ok, err := backup.IsEncrypted(bytes.NewReader(raw))
	if err != nil || !ok || h.Mode != backup.EncryptionRecoveryKey || h.RecoveryKeyID != rk.ID() {
		t.Fatalf("header %+v %v %v", h, ok, err)
	}
	if err := backup.DecryptTo(io.Discard, bytes.NewReader(raw), backup.KeySource{RecoveryKeys: []*recovery.Key{rk}}); err != nil {
		t.Fatalf("decrypt: %v", err)
	}

	// --plain writes an archive that is not encrypted, on purpose.
	plain := filepath.Join(dir, "b.tar.gz")
	stderr.Reset()
	if err := backupCommand(ctx, []string{"--plain", "-o", plain}, env, io.Discard, &stderr); err != nil {
		t.Fatalf("backup --plain: %v\n%s", err, stderr.String())
	}
	if raw, _ = os.ReadFile(plain); len(raw) < 2 || raw[0] != 0x1f || raw[1] != 0x8b || !strings.Contains(stderr.String(), "unencrypted") {
		t.Fatalf("not a plain gzip archive: %q / %s", raw[:min(len(raw), 4)], stderr.String())
	}

	// To standard output the stream is encrypted too.
	var stdout bytes.Buffer
	if err := backupCommand(ctx, []string{"-o", "-"}, env, &stdout, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := backup.IsEncrypted(bytes.NewReader(stdout.Bytes())); !ok {
		t.Fatal("the archive on standard output is not encrypted")
	}

	// The default name of an encrypted archive says so.
	cwd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(cwd) }()
	if err := backupCommand(ctx, nil, env, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "deskdb-backup-*.tar.gz.enc")); len(m) != 1 {
		t.Fatalf("default name: %v", m)
	}

	// The environment can pick another mode, or switch encryption off.
	stderr.Reset()
	envNone := append(append([]string(nil), env...), "DESKDB_BACKUP_ENCRYPTION=none")
	if err := backupCommand(ctx, []string{"-o", filepath.Join(dir, "c.tar.gz")}, envNone, io.Discard, &stderr); err != nil || !strings.Contains(stderr.String(), "unencrypted") {
		t.Fatalf("none: %v %s", err, stderr.String())
	}
	envPass := append(append([]string(nil), env...), "DESKDB_BACKUP_ENCRYPTION=passphrase", "DESKDB_BACKUP_PASSPHRASE=pw")
	if err := backupCommand(ctx, []string{"-o", filepath.Join(dir, "d.tar.gz.enc")}, envPass, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(filepath.Join(dir, "d.tar.gz.enc"))
	if h, ok, _ := backup.IsEncrypted(bytes.NewReader(raw)); !ok || h.Mode != backup.EncryptionPassphrase {
		t.Fatalf("passphrase header %+v", h)
	}
}

func TestBackupWithoutAKeyRefusesInsteadOfWritingAPlainArchive(t *testing.T) {
	env, dir, _ := backupEnv(t) // no secret key anywhere
	out := filepath.Join(dir, "a.tar.gz")
	err := backupCommand(context.Background(), []string{"-o", out}, env, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "--plain") || !strings.Contains(err.Error(), "secret key") {
		t.Fatalf("no key: %v", err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("an archive was written")
	}
	if err := backupCommand(context.Background(), []string{"--nope"}, env, io.Discard, io.Discard); err == nil {
		t.Fatal("an unknown flag was accepted")
	}
}

func TestTheBackupBeforeAnUpgradeFallsBackToTheSecretKeyBeforeTheRecoveryKeyExists(t *testing.T) {
	key := secrets.GenerateKey()
	env, dir, pool := backupEnv(t)
	cfg, err := kernel.FromEnviron(append(env, "DESKDB_SECRET_KEY="+key))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ring, err := secrets.LoadDefault(key, "", dir)
	if err != nil {
		t.Fatal(err)
	}
	// Once the table exists the recovery key is used ...
	ks, how, err := archiveKeys(ctx, cfg, pool, ring, true)
	if err != nil || len(ks.RecoveryKeys) != 1 || !strings.Contains(how, "recovery key") {
		t.Fatalf("with the table: %+v %q %v", ks, how, err)
	}
	// ... and an M4 database, which has no recovery tables yet, gets the secret key.
	owner := testutil.OwnerPool(t, pool) // only the owner changes tables (M5-S09)
	if _, err := owner.Exec(ctx, `ALTER TABLE deskdb.recovery_keys RENAME TO recovery_keys_hidden`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = owner.Exec(ctx, `ALTER TABLE deskdb.recovery_keys_hidden RENAME TO recovery_keys`) }()
	ks, how, err = archiveKeys(ctx, cfg, pool, ring, true)
	if err != nil || ks.Keyring == nil || len(ks.RecoveryKeys) != 0 || !strings.Contains(how, "secret key") {
		t.Fatalf("without the table: %+v %q %v", ks, how, err)
	}
	// `deskdb backup` on such a database says to migrate first.
	if _, _, err := archiveKeys(ctx, cfg, pool, ring, false); err == nil || !strings.Contains(err.Error(), "migrate") {
		t.Fatalf("not upgrading: %v", err)
	}
	// Without any secret key the upgrade stops before changing anything.
	if _, _, err := archiveKeys(ctx, cfg, pool, nil, true); err == nil {
		t.Fatal("no key and no error")
	}
}
