package tablehealth

// builtinSource is a source of this package. It sees the Snapshot and the
// Facts the service gathered, has no action (nothing to apply), and is not
// registered globally: the service always runs it. The finding kinds of the
// built-in sources are listed in docs/guide/table-health.md; the evidence of
// each is numbers and timestamps only.
type builtinSource interface {
	// Kind names the source: "table.bloat", "table.stale_statistics",
	// "table.large", "disk.growth". It contains a dot on purpose, so that it
	// never stands in the way of the source of an area ("table" or "disk")
	// that another item registers.
	Kind() string
	Check(s Snapshot, f Facts) []Finding
}

// builtinSources are the sources every instance has.
func builtinSources() []builtinSource {
	return []builtinSource{bloatSource{}, staleStatisticsSource{}, largeSource{}, diskGrowthSource{}}
}
