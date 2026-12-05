package diskguard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Delogon/deskdb/internal/backup"
)

// Usage is what the guard needs to know about the filesystem that holds a
// path.
type Usage struct {
	// Free is what an unprivileged process may still write, in bytes.
	Free int64
	// Total is the size of the filesystem.
	Total int64
	// ID names the filesystem, so that two paths on one volume are judged
	// once. Empty when the platform cannot tell.
	ID string
}

// FS reads the free space of a path. Tests replace it with a fake.
type FS interface {
	Usage(path string) (Usage, error)
}

// osFS reads the real disk with the helper the backups use.
type osFS struct{}

// OS is the real filesystem.
var OS FS = osFS{}

func (osFS) Usage(path string) (Usage, error) {
	// A directory that is not made yet lives on the volume of its nearest
	// existing parent.
	for {
		_, err := os.Stat(path)
		if err == nil {
			break
		}
		parent := filepath.Dir(path)
		if !errors.Is(err, os.ErrNotExist) || parent == path {
			return Usage{}, err
		}
		path = parent
	}
	free, total := backup.DiskSpace(path)
	if free < 0 || total <= 0 {
		return Usage{}, fmt.Errorf("diskguard: the free space of %s is not known on this platform", path)
	}
	return Usage{Free: free, Total: total, ID: deviceID(path)}, nil
}
