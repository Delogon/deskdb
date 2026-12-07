// Package fsinfo reads what the packages that watch a disk need to know about
// the filesystem that holds a path: free and total bytes, and the device.
// Where the platform cannot tell, sizes are -1 and the device is empty.
package fsinfo

import (
	"os"
	"path/filepath"
)

// NearestExisting is path, or its nearest existing parent when path is not
// made yet, so that a directory that is yet to be created still names its
// volume. An empty path stays empty.
func NearestExisting(path string) string {
	if path == "" {
		return ""
	}
	p := filepath.Clean(path)
	for {
		if _, err := os.Stat(p); err == nil || filepath.Dir(p) == p {
			return p
		}
		p = filepath.Dir(p)
	}
}

// Usage reports the free bytes an unprivileged process may still write and
// the total bytes of the filesystem that holds path (or its nearest existing
// parent), and the device that names that filesystem. On error, and where the
// platform cannot tell, free and total are -1 and device is empty.
func Usage(path string) (free, total int64, device string, err error) {
	near := NearestExisting(path)
	free, total, err = statfs(near)
	if err != nil {
		return -1, -1, "", err
	}
	return free, total, deviceOf(near), nil
}

// SameDevice reports whether the two paths are on the same filesystem device,
// looking at the nearest existing parent of a path that does not exist yet.
// known is false where the device cannot be read (other than Linux and the
// BSDs) or when a path cannot be examined.
func SameDevice(a, b string) (same, known bool) {
	da, db := deviceOf(NearestExisting(a)), deviceOf(NearestExisting(b))
	if da == "" || db == "" {
		return false, false
	}
	return da == db, true
}
