package secrets

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Delogon/deskdb/internal/fsx"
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
	tmp, err := fsx.CreateAtomic(path, 0o600)
	if err != nil {
		return err
	}
	defer tmp.Abort()
	if _, err := tmp.WriteString(GenerateKey() + "\n"); err != nil {
		return err
	}
	// No-clobber: never replace a key another start just made.
	_, err = tmp.CommitNoClobber()
	return err
}
