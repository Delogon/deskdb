package secrets

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// KeyFileName is the file under the data directory that holds the secret key
// when neither DESKDB_SECRET_KEY nor DESKDB_SECRET_KEY_FILE is set.
const KeyFileName = "secret.key"

// DefaultKeyPath is where the automatic secret key lives.
func DefaultKeyPath(dataDir string) string { return filepath.Join(dataDir, KeyFileName) }

// LoadOrCreate is Load with an automatic key: when neither setting is given
// it uses DefaultKeyPath(dataDir), and creates that file with a new random
// key if it does not exist yet. The returned path is the key file that was
// used, or "" when the key came from DESKDB_SECRET_KEY. It fails closed: if
// the key file cannot be written, the server does not start without a key.
func LoadOrCreate(key, keyFile, dataDir string) (*Keyring, string, error) {
	if key != "" || keyFile != "" {
		k, err := Load(key, keyFile)
		return k, keyFile, err
	}
	path := DefaultKeyPath(dataDir)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		if err := createKeyFile(path); err != nil {
			return nil, "", fmt.Errorf("the secret key: %w; set DESKDB_SECRET_KEY or DESKDB_SECRET_KEY_FILE, or make %s writable", err, filepath.Dir(path))
		}
	}
	k, err := Load("", path)
	if err != nil {
		return nil, "", err
	}
	return k, path, nil
}

// LoadDefault is LoadOrCreate without the creating: with no setting and no
// key file it returns a nil keyring. Commands that must not invent a key,
// such as a restore onto a new machine, use it.
func LoadDefault(key, keyFile, dataDir string) (*Keyring, error) {
	if key == "" && keyFile == "" {
		path := DefaultKeyPath(dataDir)
		if _, err := os.Stat(path); err != nil {
			return nil, nil
		}
		keyFile = path
	}
	return Load(key, keyFile)
}

// createKeyFile writes a new key with mode 0600 to a temporary file and
// renames it into place, so a crash never leaves a partly written key and two
// servers starting together end up with one key (the loser's link fails).
func createKeyFile(path string) error {
	dir := filepath.Dir(path)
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
	if _, err := tmp.WriteString(GenerateKey() + "\n"); err != nil {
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
	// Link instead of rename: never replace a key another start just made.
	err = os.Link(tmp.Name(), path)
	switch {
	case err == nil, errors.Is(err, fs.ErrExist):
		return nil
	default:
		// A file system without hard links: fall back to rename.
		return os.Rename(tmp.Name(), path)
	}
}
