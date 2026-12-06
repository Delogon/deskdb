package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/secrets"
)

// D3: on a fresh install the first start made an automatic key; a restore
// with the kit installs the kit's key so that the server starts afterwards.
func TestRestoreWithAKitInstallsItsSecretKeyOnAFreshInstall(t *testing.T) {
	dir := t.TempDir()
	cfg := &kernel.Config{DataDir: dir}
	auto, path, err := secrets.LoadOrCreate("", "", dir)
	if err != nil {
		t.Fatal(err)
	}
	kitKey := secrets.GenerateKey()
	fresh := func() (bool, error) { return false, nil }
	p, err := planSecretKey(cfg, auto, kitKey, fresh)
	if err != nil || !p.Install || p.Path != path {
		t.Fatalf("plan %+v %v", p, err)
	}
	if !strings.Contains(p.describe(), "secret.key.before-restore") {
		t.Fatalf("describe %q", p.describe())
	}
	var said string
	if err := installSecretKey(p, func(s string) { said = s }); err != nil || said == "" {
		t.Fatalf("install %v %q", err, said)
	}
	now, err := secrets.LoadDefault("", "", dir)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := secrets.Load(kitKey, "")
	if now.KeyText() != want.KeyText() {
		t.Fatal("the kit's key was not installed")
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("key file %v %v", st, err)
	}
	old, err := secrets.Load("", path+beforeRestoreSuffix)
	if err != nil || old.KeyText() != auto.KeyText() {
		t.Fatalf("the old key was not kept: %v", err)
	}
	// The same kit again: nothing to do.
	if p, err := planSecretKey(cfg, now, kitKey, fresh); err != nil || p.Install {
		t.Fatalf("same key %+v %v", p, err)
	}
	// The all-in-one wrapper points DESKDB_SECRET_KEY_FILE at the automatic
	// file: that counts as the automatic key.
	cfg.SecretKeyFile = path
	if p, err := planSecretKey(cfg, auto, kitKey, fresh); err != nil || !p.Install {
		t.Fatalf("aio %+v %v", p, err)
	}
}

func TestRestoreWithAKitStopsWhenItCannotInstallTheKey(t *testing.T) {
	dir := t.TempDir()
	auto, _, err := secrets.LoadOrCreate("", "", dir)
	if err != nil {
		t.Fatal(err)
	}
	kitKey := secrets.GenerateKey()
	called := false
	inUse := func() (bool, error) { called = true; return true, nil }
	for name, c := range map[string]struct {
		cfg   *kernel.Config
		inUse func() (bool, error)
		want  string
	}{
		"env key":        {&kernel.Config{DataDir: dir, SecretKey: secrets.GenerateKey()}, inUse, "Set DESKDB_SECRET_KEY"},
		"own key file":   {&kernel.Config{DataDir: dir, SecretKeyFile: filepath.Join(dir, "mine.key")}, inUse, "mine.key"},
		"database used":  {&kernel.Config{DataDir: dir}, inUse, "is in use"},
		"database error": {&kernel.Config{DataDir: dir}, func() (bool, error) { return false, errors.New("refused") }, "could not be checked (refused)"},
	} {
		_, err := planSecretKey(c.cfg, auto, kitKey, c.inUse)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "--recovery-key-file") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if !called {
		t.Fatal("the database was never asked")
	}
	// No key at all yet: the kit's becomes the automatic one.
	p, err := planSecretKey(&kernel.Config{DataDir: t.TempDir()}, nil, kitKey, inUse)
	if err != nil || !p.Install {
		t.Fatalf("no key %+v %v", p, err)
	}
	if _, err := planSecretKey(&kernel.Config{DataDir: dir}, auto, "not a key", inUse); err == nil {
		t.Fatal("a broken kit key was accepted")
	}
}

func TestKitSecretKeyTakesTheNewestKit(t *testing.T) {
	dir := t.TempDir()
	write := func(name, key string, created time.Time) string {
		k := recovery.Kit{Instance: "i", Created: created, SecretKey: key, RecoveryKey: newRecoveryKey(t)}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(k.Text()), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	newer := write("b.txt", "new", t0.Add(time.Hour))
	older := write("a.txt", "old", t0)
	if k, err := kitSecretKey([]string{newer, older}); err != nil || k != "new" {
		t.Fatalf("%q %v", k, err)
	}
	if k, err := kitSecretKey(nil); err != nil || k != "" {
		t.Fatalf("%q %v", k, err)
	}
}
