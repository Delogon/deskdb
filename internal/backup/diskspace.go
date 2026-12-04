package backup

// DiskSpace reports the free and the total bytes of the filesystem that holds
// dir, or -1 for both when it cannot tell (#88: the setup scorecard checks that
// data and backups have room).
func DiskSpace(dir string) (free, total int64) { return diskSpace(dir) }
