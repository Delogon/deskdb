//go:build !unix

package backup

func diskSpace(string) (free, total int64) { return -1, -1 }
