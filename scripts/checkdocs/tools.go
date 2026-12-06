package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// toolsReference is the generated reference of the MCP tools.
const toolsReference = "docs/mcp-tools.md"

var (
	toolNameRe    = regexp.MustCompile(`\bdeskdb_[a-z][a-z_]*[a-z]\b`)
	toolHeadingRe = regexp.MustCompile("(?m)^## (deskdb_[a-z_]+)\\s*$")
)

// notYetGenerated lists tools of the wave 2 contract that the documents name
// before the generated reference holds them (M6-A06 and A07 are built in
// parallel with the documents). The lead empties this list at integration:
// from then on a renamed tool cannot leave stale documentation.
var notYetGenerated = map[string]bool{
	"deskdb_get_record":       true,
	"deskdb_search":           true,
	"deskdb_aggregate":        true,
	"deskdb_record_history":   true,
	"deskdb_check_expression": true,
	"deskdb_create_records":   true,
	"deskdb_update_records":   true,
	"deskdb_undo":             true,
}

// agentDocuments are the documents that name tools: the skill, the guide for
// people and the pages per client.
func agentDocuments() []string {
	files := []string{"docs/guide/agents.md"}
	for _, dir := range []string{"skills", "docs/agents"} {
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(path, ".md") {
				files = append(files, path)
			}
			return nil
		})
	}
	return files
}

// checkToolNames fails when a document names a deskdb_* tool that the
// generated reference does not have.
func checkToolNames() []string {
	ref, err := os.ReadFile(toolsReference)
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", toolsReference, err)}
	}
	return toolNameProblems(string(ref), agentDocuments(), notYetGenerated)
}

func toolNameProblems(reference string, files []string, pending map[string]bool) []string {
	known := map[string]bool{}
	for _, m := range toolHeadingRe.FindAllStringSubmatch(reference, -1) {
		known[m[1]] = true
	}
	var problems []string
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", file, err))
			continue
		}
		seen := map[string]bool{}
		for _, name := range toolNameRe.FindAllString(string(data), -1) {
			if seen[name] || known[name] || pending[name] {
				continue
			}
			seen[name] = true
			problems = append(problems, fmt.Sprintf("%s: tool %q is not in %s", file, name, toolsReference))
		}
	}
	sort.Strings(problems)
	return problems
}
