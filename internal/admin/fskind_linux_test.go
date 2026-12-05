//go:build linux

package admin

import "testing"

func TestFilesystemKindFromMagic(t *testing.T) {
	for magic, want := range map[uint32]string{
		0x6969: "NFS", 0xFF534D42: "CIFS/SMB", 0x517B: "CIFS/SMB", 0xFE534D42: "CIFS/SMB",
		0x65735546: "FUSE", 0x01021997: "9p", 0xEF53: "", 0x58465342: "",
	} {
		if got := fsKindFromMagic(magic); got != want {
			t.Errorf("magic %#x = %q, want %q", magic, got, want)
		}
	}
}
