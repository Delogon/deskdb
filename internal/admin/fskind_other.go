//go:build !linux

package admin

// filesystemKind is Linux only: other systems have no statfs magic numbers to
// read, so the check is skipped there.
func filesystemKind(string) string { return "" }

const filesystemKindSupported = false
