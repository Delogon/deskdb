//go:build unix

package backup

import "syscall"

// freeBytes reports the free space on the filesystem that holds dir, or -1
// when it cannot tell.
func freeBytes(dir string) int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return -1
	}
	return int64(st.Bavail) * int64(st.Bsize) //nolint:gosec // block counts fit in int64
}
