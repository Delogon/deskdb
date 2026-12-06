package kernel

// Embedding fields (M7-D12, contracts sections 9 and 14). The settings
// embeddings.exact_rows and embeddings.max_chars are instance settings an
// admin can change at run time (internal/embeddings declares them); only
// their starting values and the memory of an index build depend on the
// profile, and that is decided here.

const (
	// EmbeddingExactRowsStandard is how many vectors of one field are
	// searched exactly (every vector compared) on the standard profile.
	// Above it DeskDB builds an approximate (HNSW) index.
	EmbeddingExactRowsStandard int64 = 50_000
	// EmbeddingExactRowsPi is the same on the pi and mini profiles, where an
	// exact search reads the vectors from a slower disk with less cache.
	EmbeddingExactRowsPi int64 = 20_000
	// EmbeddingMaxChars is where the text of a value is cut before it is sent.
	EmbeddingMaxChars int64 = 8_000
)

// EmbeddingExactRows is the default of embeddings.exact_rows for a profile.
func EmbeddingExactRows(p Profile) int64 {
	switch p {
	case ProfilePi, ProfileMini:
		return EmbeddingExactRowsPi
	default:
		return EmbeddingExactRowsStandard
	}
}

// EmbeddingIndexMemory is the maintenance_work_mem of a vector index build,
// in megabytes. The build stays within it; a larger graph builds more slowly
// on disk instead of taking more memory.
func EmbeddingIndexMemory(p Profile) int {
	switch p {
	case ProfilePi, ProfileMini:
		return 64
	default:
		return 256
	}
}
