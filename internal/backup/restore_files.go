package backup

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"

	"github.com/Delogon/deskdb/internal/attachments"
)

// restoreFiles writes the attachment files of the archive and returns how
// many it wrote.
func (e *Engine) restoreFiles(src io.ReadSeeker, sums map[string]EntryInfo, fork *forkState) (int, error) {
	ar, err := openArchive(src, sums)
	if err != nil {
		return 0, err
	}
	defer ar.close()
	fw := &fileWriter{store: e.localFiles(), sums: sums, fork: fork}
	for {
		h, err := ar.next()
		if errors.Is(err, io.EOF) {
			return fw.files, nil
		}
		if err != nil {
			return 0, err
		}
		if !strings.HasPrefix(h.Name, filesDir) {
			if err := ar.discard(); err != nil {
				return 0, err
			}
			continue
		}
		if err := fw.write(h, ar.tr); err != nil {
			return 0, err
		}
	}
}

// fileWriter stores attachment files of an archive in the data directory.
type fileWriter struct {
	store attachments.LocalStore
	sums  map[string]EntryInfo
	fork  *forkState
	files int
}

// write stores one attachment file of the archive. The key was written by a
// server, but the archive is input like any other, so it is checked. The file
// is written under a temporary name and moved to its key only once its
// checksum matches, so a failed or cancelled restore leaves no half file.
func (w *fileWriter) write(h *tar.Header, body io.Reader) error {
	key := strings.TrimPrefix(h.Name, filesDir)
	if !fs.ValidPath(key) || path.Clean(key) != key || key == "." {
		return corrupt("unsafe attachment key %q", key)
	}
	if w.fork != nil {
		key = w.fork.fileKey(key)
	}
	err := w.store.Replace(key, body, func(sum string) error {
		if want, ok := w.sums[h.Name]; !ok || want.SHA256 != sum {
			return corrupt("checksum mismatch for %s", h.Name)
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrCorrupt) {
			return err
		}
		return fmt.Errorf("restore: write attachment %s: %w", key, err)
	}
	w.files++
	return nil
}
