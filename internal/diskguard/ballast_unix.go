//go:build unix && !linux

package diskguard

import (
	"os"
	"syscall"
)

func preallocate(*os.File, int64) (bool, error) { return false, nil }

func allocated(info os.FileInfo) int64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return int64(st.Blocks) * 512
	}
	return -1
}
