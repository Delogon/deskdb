//go:build !unix

package backup

func deviceOf(string) (uint64, bool) { return 0, false }
