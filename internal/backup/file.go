package backup

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
)

// FreeBytes reports the free space on the filesystem that holds dir, or -1
// when it cannot tell.
func FreeBytes(dir string) int64 { return freeBytes(dir) }

// BackupToFile writes an archive to name. It writes beside the target and
// renames when done, so that a failed backup never leaves a plausible-looking
// archive behind. The file is readable by its owner only.
func (e *Engine) BackupToFile(ctx context.Context, name string, scope Scope) (*Result, error) {
	partial, err := os.CreateTemp(filepath.Dir(name), ".deskdb-backup-*")
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", name, err)
	}
	defer func() { _ = os.Remove(partial.Name()) }()
	if err := partial.Chmod(0o600); err != nil {
		return nil, err
	}
	w := bufio.NewWriterSize(partial, 1<<20)
	res, err := e.Backup(ctx, w, scope)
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
