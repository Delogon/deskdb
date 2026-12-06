package mcp

import (
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/api"
)

func TestSearchSaysWhichMatchingWasUsed(t *testing.T) {
	words := matchingNote(api.SearchPage{Matching: "words", NotSearched: []api.SearchSkipped{
		{TableName: "Events", Reason: "index_building"}, {TableName: "Logs", Reason: "no_index"},
	}})
	for _, want := range []string{"whole words and word beginnings", "table 'Events', its full-text index is being built", "table 'Logs', it has no full-text index"} {
		if !strings.Contains(words, want) {
			t.Errorf("note %q lacks %q", words, want)
		}
	}
	if got := matchingNote(api.SearchPage{Matching: "substrings"}); !strings.Contains(got, "any part of a word") {
		t.Errorf("substrings note = %q", got)
	}
	if got := matchingNote(api.SearchPage{}); got != "" {
		t.Errorf("a search that read no record says %q", got)
	}
	if got := joinHints("a", ""); got != "a" {
		t.Errorf("joinHints = %q", got)
	}
}
