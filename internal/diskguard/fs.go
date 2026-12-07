package diskguard

import (
	"fmt"

	"github.com/Delogon/deskdb/internal/fsinfo"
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

// osFS reads the real disk.
type osFS struct{}

// OS is the real filesystem.
var OS FS = osFS{}

func (osFS) Usage(path string) (Usage, error) {
	free, total, device, err := fsinfo.Usage(path)
	if err != nil {
		return Usage{}, err
	}
	if total <= 0 {
		return Usage{}, fmt.Errorf("diskguard: the free space of %s is not known on this platform", path)
	}
	return Usage{Free: free, Total: total, ID: device}, nil
}
