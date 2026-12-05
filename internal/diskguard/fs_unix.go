//go:build unix

package diskguard

import (
	"os"
	"strconv"
	"syscall"
)

// deviceID is the device number of the filesystem that holds path.
func deviceID(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return strconv.FormatUint(uint64(st.Dev), 10) //nolint:unconvert,gosec // the type differs by platform
	}
	return ""
}
