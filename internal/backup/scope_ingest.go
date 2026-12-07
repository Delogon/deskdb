package backup

// M7-D13: deskdb.ingest_batches belongs to the change row it describes (a
// restore over the base keeps it, a fork leaves it out as it leaves out the
// change). The idempotency keys are instance state.
func init() {
	baseFilters["ingest_batches"] = "base_id = '%B%'"
	replaceSkip["ingest_batches"] = true
	forkSkip["ingest_batches"] = true
	instanceOnly["ingest_keys"] = true
}
