package backup

import (
	"os"
	"path/filepath"
)

// SameDevice reports whether the two paths are on the same filesystem device
// (stat st_dev), looking at the nearest existing parent of a path that does
// not exist yet. known is false where the device cannot be read (other than
// Linux and the BSDs) or when a path cannot be examined.
func SameDevice(a, b string) (same, known bool) {
	da, ok := deviceOf(nearestExistingPath(a))
	if !ok {
		return false, false
	}
	db, ok := deviceOf(nearestExistingPath(b))
	if !ok {
		return false, false
	}
	return da == db, true
}

func nearestExistingPath(p string) string {
	p = filepath.Clean(p)
	for {
		if _, err := os.Stat(p); err == nil || filepath.Dir(p) == p {
			return p
		}
		p = filepath.Dir(p)
	}
}
