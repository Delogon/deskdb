//go:build !unix

package backup

// freeBytes reports -1: the free space is not checked on this platform.
func freeBytes(string) int64 { return -1 }
