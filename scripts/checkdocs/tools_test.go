package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestToolNameProblems(t *testing.T) {
	dir := t.TempDir()
	doc := filepath.Join(dir, "a.md")
	if err := os.WriteFile(doc, []byte("Use deskdb_list_bases, then deskdb_lisst_bases and deskdb_search."), 0o644); err != nil {
		t.Fatal(err)
	}
	ref := "## deskdb_list_bases\n\ntext\n"

	got := toolNameProblems(ref, []string{doc}, nil)
	if len(got) != 2 {
		t.Fatalf("want 2 problems (typo, search), got %v", got)
	}
	got = toolNameProblems(ref, []string{doc}, map[string]bool{"deskdb_search": true})
	if len(got) != 1 {
		t.Fatalf("want 1 problem (typo), got %v", got)
	}
}

// The real documents name only tools that exist.
func TestAgentDocumentsNameKnownTools(t *testing.T) {
	t.Chdir("../..")
	if problems := checkToolNames(); len(problems) > 0 {
		t.Fatal(problems)
	}
}
