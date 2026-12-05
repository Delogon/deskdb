//go:build linux

package diskguard

import (
	"os"
	"syscall"
)

// preallocate reserves size bytes of disk for f with fallocate. It returns
// false when the filesystem cannot do it, so the caller writes the bytes.
func preallocate(f *os.File, size int64) (bool, error) {
	for {
		err := syscall.Fallocate(int(f.Fd()), 0, 0, size) //nolint:gosec // fd fits in int
		switch err {
		case nil:
			return true, nil
		case syscall.EINTR:
			continue
		case syscall.ENOSPC:
			return false, err
		}
		return false, nil // EOPNOTSUPP, EINVAL and the like: write the file instead
	}
}

// allocated is how many bytes of disk the file takes, or -1 when unknown.
func allocated(info os.FileInfo) int64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return st.Blocks * 512
	}
	return -1
}
