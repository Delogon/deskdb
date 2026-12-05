package backup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// FreeBytes reports the free space on the filesystem that holds dir, or -1
// when it cannot tell.
func FreeBytes(dir string) int64 { return freeBytes(dir) }

// LocalFileBytes is the total size of the local attachment directory of
// dataDir (attachments and stored snapshot archives): what a whole-instance
// backup with local storage copies besides the database. A missing directory
// is empty.
func LocalFileBytes(dataDir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(filepath.Join(dataDir, "attachments"), func(_ string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			info, err := d.Info()
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			total += info.Size()
		}
		return nil
	})
	return total, err
}

// BackupToFile writes an archive to name. It writes beside the target and
// renames when done, so that a failed backup never leaves a plausible-looking
// archive behind. The file is readable by its owner only.
func (e *Engine) BackupToFile(ctx context.Context, name string, scope Scope) (*Result, error) {
	return e.backupToFile(ctx, name, scope, nil)
}

// BackupToFileEncrypted is BackupToFile with the archive encrypted under ks
// (docs/BACKUP.md "Encrypted archives").
func (e *Engine) BackupToFileEncrypted(ctx context.Context, name string, scope Scope, ks KeySource) (*Result, error) {
	return e.backupToFile(ctx, name, scope, &ks)
}

// BackupEncrypted writes an encrypted archive to w.
func (e *Engine) BackupEncrypted(ctx context.Context, w io.Writer, scope Scope, ks KeySource) (*Result, error) {
	enc, err := NewEncryptWriter(w, ks)
	if err != nil {
		return nil, err
	}
	res, err := e.Backup(ctx, enc, scope)
	if err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return res, nil
}

func (e *Engine) backupToFile(ctx context.Context, name string, scope Scope, ks *KeySource) (*Result, error) {
	partial, err := os.CreateTemp(filepath.Dir(name), ".deskdb-backup-*")
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", name, err)
	}
	defer func() { _ = os.Remove(partial.Name()) }()
	if err := partial.Chmod(0o600); err != nil {
		return nil, err
	}
	w := bufio.NewWriterSize(partial, 1<<20)
	var res *Result
	if ks != nil {
		res, err = e.BackupEncrypted(ctx, w, scope, *ks)
	} else {
		res, err = e.Backup(ctx, w, scope)
	}
	if err == nil {
		err = w.Flush()
	}
	if err == nil {
		err = partial.Sync()
	}
	if cerr := partial.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, err
	}
	if err := os.Rename(partial.Name(), name); err != nil {
		return nil, fmt.Errorf("write %s: %w", name, err)
	}
	return res, nil
}
