//go:build !unix

package fsinfo

import "errors"

func statfs(string) (free, total int64, err error) {
	return -1, -1, errors.New("fsinfo: the free space is not known on this platform")
}

func deviceOf(string) string { return "" }
