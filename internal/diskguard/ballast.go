package diskguard

import (
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"

	"github.com/Delogon/deskdb/internal/fsx"
)

// BallastName is the ballast file in the data directory.
const BallastName = "ballast"

// BallastPath is where the ballast of a data directory lives.
func BallastPath(dataDir string) string { return filepath.Join(dataDir, BallastName) }

// ErrNoRoom means the ballast could not be made because the disk filled up.
var ErrNoRoom = errors.New("diskguard: no room for the ballast")

// createBallast writes the ballast: size bytes of real disk, never a sparse
// file. It is made under another name and renamed, so that a crash leaves no
// half-sized ballast behind. The file is preallocated where the filesystem
// can, else filled with bytes that do not compress (a compressing filesystem
// would give the space back at once).
func createBallast(path string, size int64) error {
	if size <= 0 {
		return errors.New("diskguard: the ballast size must be positive")
	}
	// A crash can leave a partly written ballast under its temporary name.
	stale, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*"))
	for _, name := range stale {
		_ = os.Remove(name)
	}
	f, err := fsx.CreateAtomic(path, 0o600)
	if err != nil {
		return fmt.Errorf("diskguard: create the ballast: %w", err)
	}
	defer f.Abort()
	fail := func(err error) error {
		if isNoSpace(err) {
			return ErrNoRoom
		}
		return fmt.Errorf("diskguard: write the ballast: %w", err)
	}
	done, err := preallocate(f.File, size)
	if err != nil {
		return fail(err)
	}
	if done {
		// Fallocate leaves the file at its full size already.
		if err := f.Truncate(size); err != nil {
			return fail(err)
		}
	} else if err := fill(f, size); err != nil {
		return fail(err)
	}
	if err := f.Commit(); err != nil {
		if isNoSpace(err) {
			return ErrNoRoom
		}
		return fmt.Errorf("diskguard: place the ballast: %w", err)
	}
	return nil
}

// fill writes size bytes of pseudo-random data.
func fill(w io.Writer, size int64) error {
	rng := rand.NewChaCha8([32]byte{'d', 's', 'k', 'd', 'b'})
	buf := make([]byte, 1<<20)
	for size > 0 {
		n := int64(len(buf))
		if size < n {
			n = size
		}
		_, _ = rng.Read(buf[:n])
		if _, err := w.Write(buf[:n]); err != nil {
			return err
		}
		size -= n
	}
	return nil
}

// BallastInfo describes the ballast file.
type BallastInfo struct {
	Exists bool
	// Size is the file's length.
	Size int64
	// Allocated is the disk it really takes, -1 when the platform cannot say.
	Allocated int64
}

func statBallast(path string) (BallastInfo, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return BallastInfo{}, nil
	}
	if err != nil {
		return BallastInfo{}, err
	}
	return BallastInfo{Exists: true, Size: info.Size(), Allocated: allocated(info)}, nil
}
