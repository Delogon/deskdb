package attachments

import (
	"io"
	"os"
	"path/filepath"
)

// LocalStore is the local attachment directory of a data directory, for the
// bulk copies of backup and restore, which read and write it without the
// Service. Writes go through the same temporary-file step as uploads.
type LocalStore struct{ s localStorage }

// NewLocalStore returns the local attachment store under dataDir.
func NewLocalStore(dataDir string) LocalStore {
	return LocalStore{localStorage{directory: filepath.Join(dataDir, "attachments")}}
}

// Dir is the attachment directory, which may not exist yet.
func (l LocalStore) Dir() string { return l.s.directory }

// OpenRoot opens the attachment directory for reading; a directory that does
// not exist returns an error that satisfies os.ErrNotExist.
func (l LocalStore) OpenRoot() (*os.Root, error) { return os.OpenRoot(l.s.directory) }

// Replace stores contents under key, replacing a file that is there, and
// creates the directory as needed. The file is written under a temporary
// name, synced and renamed into place, so an interrupted copy leaves no half
// file under the key. verify, if set, gets the SHA-256 (hex) of what was
// written before the rename; an error from it discards the file.
func (l LocalStore) Replace(key string, contents io.Reader, verify func(sha256 string) error) error {
	root, err := l.s.openRootCreate()
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	key = filepath.FromSlash(key)
	tmp, sum, err := stageTemp(root, key, contents)
	if err != nil {
		return err
	}
	if verify != nil {
		if err := verify(sum); err != nil {
			_ = root.Remove(tmp)
			return err
		}
	}
	if err := root.Rename(tmp, key); err != nil {
		_ = root.Remove(tmp)
		return err
	}
	return nil
}
