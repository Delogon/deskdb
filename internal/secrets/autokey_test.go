package secrets_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Delogon/deskdb/internal/secrets"
)

func TestLoadOrCreateMakesTheKeyOnceWithMode0600(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data") // does not exist yet
	k1, path, err := secrets.LoadOrCreate("", "", dir)
	if err != nil || k1 == nil {
		t.Fatalf("first start: %v", err)
	}
	if path != filepath.Join(dir, "secret.key") {
		t.Fatalf("path %q", path)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v %v", info, err)
	}
	k2, _, err := secrets.LoadOrCreate("", "", dir)
	if err != nil || k2.KeyText() != k1.KeyText() {
		t.Fatalf("second start did not read the same key: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("leftover files: %v", entries)
	}
	// A key made by the all-in-one image is read as it is.
	raw, _ := os.ReadFile(path)
	if len(raw) == 0 {
		t.Fatal("empty key file")
	}
}

func TestLoadOrCreateLeavesConfiguredKeysAlone(t *testing.T) {
	dir := t.TempDir()
	key := secrets.GenerateKey()
	k, path, err := secrets.LoadOrCreate(key, "", dir)
	if err != nil || k == nil || path != "" {
		t.Fatalf("%v %q", err, path)
	}
	if _, err := os.Stat(filepath.Join(dir, "secret.key")); err == nil {
		t.Fatal("a key file was made although DESKDB_SECRET_KEY is set")
	}
	file := filepath.Join(dir, "k")
	_ = os.WriteFile(file, []byte(key+"\n"), 0o600)
	k2, _, err := secrets.LoadOrCreate("", file, dir)
	if err != nil || k2.KeyText() != k.KeyText() {
		t.Fatalf("key file: %v", err)
	}
	if _, _, err := secrets.LoadOrCreate(key, file, dir); err == nil {
		t.Fatal("both settings were accepted")
	}
}

func TestLoadOrCreateFailsClosedWhenTheDirectoryIsNotWritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	dir := t.TempDir()
	_ = os.Chmod(dir, 0o500)
	defer func() { _ = os.Chmod(dir, 0o700) }()
	if k, _, err := secrets.LoadOrCreate("", "", dir); err == nil || k != nil {
		t.Fatalf("started without a key: %v", err)
	}
}

func TestLoadDefaultNeverCreates(t *testing.T) {
	dir := t.TempDir()
	k, err := secrets.LoadDefault("", "", dir)
	if err != nil || k != nil {
		t.Fatalf("%v %v", k, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "secret.key")); err == nil {
		t.Fatal("LoadDefault made a key")
	}
	k1, _, _ := secrets.LoadOrCreate("", "", dir)
	k2, err := secrets.LoadDefault("", "", dir)
	if err != nil || k2.KeyText() != k1.KeyText() {
		t.Fatal("LoadDefault did not read the key file")
	}
}

func TestKeyTextReadsBackAsTheSameKey(t *testing.T) {
	k, _ := secrets.NewKeyring(3, make([]byte, secrets.KeySize))
	k2, err := secrets.Load(k.KeyText(), "")
	if err != nil || k2.Version() != 3 {
		t.Fatalf("%v", err)
	}
	var nilRing *secrets.Keyring
	if nilRing.KeyText() != "" {
		t.Error("a nil keyring has key text")
	}
}
