//go:build !unix

package diskguard

import "os"

func preallocate(*os.File, int64) (bool, error) { return false, nil }

func allocated(os.FileInfo) int64 { return -1 }
