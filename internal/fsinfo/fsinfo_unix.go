//go:build unix

package fsinfo

import (
	"os"
	"strconv"
	"syscall"
)

func statfs(path string) (free, total int64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return -1, -1, err
	}
	bs := int64(st.Bsize)
	return int64(st.Bavail) * bs, int64(st.Blocks) * bs, nil //nolint:gosec // block counts fit in int64
}

// deviceOf is st_dev of the file at path, or empty when it cannot be read.
func deviceOf(path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return strconv.FormatUint(uint64(st.Dev), 10) //nolint:unconvert,gosec // the type of Dev differs between platforms
}
