package main

// D3 (M5 review): a restore with the recovery kit brings back a database
// whose stored secrets (signing keys, recovery keys, TOTP seeds, target
// credentials) are sealed with the kit's secret key. On a new machine the
// first start has already made another automatic key, and the server would
// then refuse to start. The restore installs the kit's key when that is
// safe, and otherwise stops before it changes anything.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/recovery"
	"github.com/Delogon/deskdb/internal/secrets"
)

// kitSecretKey is the secret key of the kits given with --kit: of several,
// the newest kit's. Empty when no kit names one.
func kitSecretKey(kitFiles []string) (string, error) {
	var key string
	var newest time.Time
	for _, path := range kitFiles {
		f, err := os.Open(path)
		if err != nil {
			return "", fmt.Errorf("read the recovery kit: %w", err)
		}
		kit, err := recovery.ParseKit(f)
		_ = f.Close()
		if err != nil {
			return "", fmt.Errorf("%s: %w", path, err)
		}
		if kit.SecretKey != "" && (key == "" || kit.Created.After(newest)) {
			key, newest = kit.SecretKey, kit.Created
		}
	}
	return key, nil
}

// secretKeyPlan is what a restore does about the secret key.
type secretKeyPlan struct {
	// Install is true when the kit's key replaces (or becomes) the
	// automatic key file at Path after the restore.
	Install bool
	Path    string
	// Key is the kit's key, in the form DESKDB_SECRET_KEY takes.
	Key string
}

// planSecretKey compares the kit's secret key with the one this server uses.
// The kit's key is installed when the server uses the automatic key file
// (or none) and the database is empty or unused (inUse says whether it
// holds data; it is called only when the keys differ);
// when the server's key is set by DESKDB_SECRET_KEY or a key file of the
// operator's, or the database is in use, it returns an error that says what
// to do, before anything is changed.
func planSecretKey(cfg *kernel.Config, current *secrets.Keyring, kitKey string, inUse func() (bool, error)) (secretKeyPlan, error) {
	if kitKey == "" {
		return secretKeyPlan{}, nil
	}
	version, raw, err := secrets.ParseKey(kitKey)
	if err != nil {
		return secretKeyPlan{}, fmt.Errorf("the recovery kit's secret key cannot be read: %w", err)
	}
	kit, err := secrets.NewKeyring(version, raw)
	if err != nil {
		return secretKeyPlan{}, fmt.Errorf("the recovery kit's secret key cannot be read: %w", err)
	}
	if current != nil && current.KeyText() == kit.KeyText() {
		return secretKeyPlan{}, nil
	}
	path := secrets.DefaultKeyPath(cfg.DataDir)
	const why = "the database this restore brings back keeps its stored secrets sealed with the recovery kit's secret key, " +
		"which differs from the key this server uses, so the server would not start after the restore."
	const other = "\nTo restore without changing the key, give the recovery key with --recovery-key-file instead of --kit"
	switch {
	case cfg.SecretKey != "":
		return secretKeyPlan{}, errors.New(why + "\nSet DESKDB_SECRET_KEY to the \"Secret key:\" line of the kit, then run the restore again." + other)
	case cfg.SecretKeyFile != "" && filepath.Clean(cfg.SecretKeyFile) != filepath.Clean(path):
		return secretKeyPlan{}, fmt.Errorf("%s\nPut the \"Secret key:\" line of the kit into %s (DESKDB_SECRET_KEY_FILE), then run the restore again.%s", why, cfg.SecretKeyFile, other)
	}
	if current != nil {
		used, err := inUse()
		if err == nil && !used {
			return secretKeyPlan{Install: true, Path: path, Key: kit.KeyText()}, nil
		}
		state := "is in use"
		if err != nil {
			state = fmt.Sprintf("could not be checked (%v)", err)
		}
		return secretKeyPlan{}, fmt.Errorf("%s\nThe database %s, so the restore does not replace the secret key by itself. If this server is to become the kit's instance, "+
			"move %s aside, write the \"Secret key:\" line of the kit into it (mode 0600), then run the restore again.%s", why, state, path, other)
	}
	return secretKeyPlan{Install: true, Path: path, Key: kit.KeyText()}, nil
}

// describe is the plan line for the confirmation.
func (p secretKeyPlan) describe() string {
	if _, err := os.Stat(p.Path); err == nil {
		return fmt.Sprintf("replace the secret key in %s with the recovery kit's (the old file is kept as %s)", p.Path, filepath.Base(p.Path)+beforeRestoreSuffix)
	}
	return fmt.Sprintf("write the recovery kit's secret key to %s", p.Path)
}

const beforeRestoreSuffix = ".before-restore"

// install writes the kit's key to the automatic key file, keeping the old
// file beside it. The new file appears whole or not at all.
func (p secretKeyPlan) install() error {
	if !p.Install {
		return nil
	}
	dir := filepath.Dir(p.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".secret.key.*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(p.Key + "\n"); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if _, err := os.Stat(p.Path); err == nil {
		keep := p.Path + beforeRestoreSuffix
		if _, err := os.Stat(keep); err == nil {
			keep += "-" + time.Now().UTC().Format("20060102T150405Z")
		}
		if err := os.Rename(p.Path, keep); err != nil {
			return fmt.Errorf("keep the old secret key: %w", err)
		}
	}
	return os.Rename(tmp.Name(), p.Path)
}

// installSecretKey installs the planned key after a restore and says so. A
// failure leaves the restore in place and says how to finish by hand.
func installSecretKey(p secretKeyPlan, report func(string)) error {
	if !p.Install {
		return nil
	}
	if err := p.install(); err != nil {
		return fmt.Errorf("the recovery kit's secret key could not be written to %s (%w): write its \"Secret key:\" line there (mode 0600) before the server starts", p.Path, err)
	}
	report(fmt.Sprintf("Installed the recovery kit's secret key in %s.", p.Path))
	return nil
}
