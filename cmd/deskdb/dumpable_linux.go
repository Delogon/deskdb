//go:build linux

package main

import "syscall"

// prSetDumpable is PR_SET_DUMPABLE of prctl(2).
const prSetDumpable = 4

// hideFromSameUser makes this process non-dumpable (M5 review S1): another
// process of the same user, such as `deskdb serve` next to `deskdb maintain`
// in the all-in-one image or under systemd, can then no longer read its
// /proc/<pid>/environ or memory, which hold the owner role's credentials.
// It also turns off core dumps of this process.
func hideFromSameUser() error {
	if _, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, prSetDumpable, 0, 0); errno != 0 {
		return errno
	}
	return nil
}
