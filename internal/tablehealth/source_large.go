package tablehealth

// largeSource is table.large: information that the table now runs in
// large-table mode. What that means is spelled out where the finding is
// shown (docs/guide/table-health.md): record counts are capped, the indexes
// the table's views need are built in the background, and search uses a
// full-text index.
type largeSource struct{}

func (largeSource) Kind() string { return "table.large" }

func (largeSource) Check(s Snapshot, f Facts) []Finding {
	if s.Class != Large {
		return nil
	}
	return []Finding{{Kind: "table.large", Severity: Info, Evidence: map[string]any{
		"rows":      s.Rows,
		"largeRows": f.Large,
		"bytes":     f.TotalBytes,
		// What the mode changes, as stable names the screen turns into words.
		"modes": []string{"capped_counts", "built_indexes", "full_text_index"},
	}}}
}
