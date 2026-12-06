package backup

// M6-A02: deskdb.changes summarises the base's record history, so a restore
// over the base keeps its rows as it keeps the history, and a fork leaves them
// out as it leaves the history out.
func init() {
	replaceSkip["changes"] = true
	forkSkip["changes"] = true
}
