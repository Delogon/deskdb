//go:build linux

package admin

import "syscall"

// Filesystem magic numbers from statfs(2) / linux/magic.h.
const (
	magicNFS  = 0x6969
	magicSMB  = 0x517B
	magicCIFS = 0xFF534D42
	magicSMB2 = 0xFE534D42
	magicFUSE = 0x65735546
	magicV9FS = 0x01021997
)

// filesystemKind names the unsuitable network or user-space filesystem that
// holds path, or returns "" when it is a local filesystem or cannot be told.
func filesystemKind(path string) string {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return ""
	}
	// Type is int32 on 32-bit ARM, where the CIFS and SMB2 numbers would be negative.
	return fsKindFromMagic(uint32(st.Type)) //nolint:gosec // a bit pattern, not a number
}

const filesystemKindSupported = true

func fsKindFromMagic(magic uint32) string {
	switch magic {
	case magicNFS:
		return "NFS"
	case magicCIFS, magicSMB, magicSMB2:
		return "CIFS/SMB"
	case magicFUSE:
		return "FUSE"
	case magicV9FS:
		return "9p"
	}
	return ""
}
