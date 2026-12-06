// Command checkdocs checks the documentation:
//
//   - every relative link in a Markdown file points at a file or directory
//     that exists, and a #anchor points at a heading of the target file;
//   - every DESKDB_* variable named in the Go code (tests excluded) appears in
//     docs/admin/configuration.md.
//
// Run it from the repository root: go run ./scripts/checkdocs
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

const configReference = "docs/admin/configuration.md"

// cliReference documents the variables of the command-line client.
const cliReference = "docs/CLI.md"

var (
	linkRe    = regexp.MustCompile(`\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)
	refDefRe  = regexp.MustCompile(`(?m)^\s{0,3}\[[^\]]+\]:\s+(\S+)`)
	headingRe = regexp.MustCompile(`^#{1,6}\s+(.*?)\s*#*\s*$`)
	envRe     = regexp.MustCompile(`DESKDB_[A-Z0-9_]*[A-Z0-9]`)
	inlineRe  = regexp.MustCompile("`[^`\n]*`")
	mdLinkRe  = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	htmlTagRe = regexp.MustCompile(`<[^>]+>`)
)

func main() {
	problems := checkLinks()
	problems = append(problems, checkEnv()...)
	problems = append(problems, checkToolNames()...)
	if len(problems) > 0 {
		sort.Strings(problems)
		for _, p := range problems {
			fmt.Fprintln(os.Stderr, p)
		}
		fmt.Fprintf(os.Stderr, "checkdocs: %d problem(s)\n", len(problems))
		os.Exit(1)
	}
}

func markdownFiles() []string {
	var files []string
	_ = filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", ".claude", "dist":
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, ".md") && (filepath.Dir(path) == "." || strings.HasPrefix(path, "docs"+string(filepath.Separator)) || strings.HasPrefix(path, "skills"+string(filepath.Separator))) {
			files = append(files, path)
		}
		return nil
	})
	return files
}

// stripCode removes fenced blocks and inline code so that example links in
// code are not checked.
func stripCode(text string) string {
	var out []string
	fenced := false
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fenced = !fenced
			out = append(out, "")
			continue
		}
		if fenced {
			out = append(out, "")
			continue
		}
		out = append(out, inlineRe.ReplaceAllString(line, ""))
	}
	return strings.Join(out, "\n")
}

// slug builds the anchor GitHub gives a heading.
func slug(heading string) string {
	h := mdLinkRe.ReplaceAllString(heading, "$1")
	h = htmlTagRe.ReplaceAllString(h, "")
	h = strings.NewReplacer("`", "", "*", "").Replace(h)
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(h)) {
		switch {
		case r == ' ':
			b.WriteRune('-')
		case r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r > 127 && !strings.ContainsRune("–—‘’“”…", r):
			b.WriteRune(r)
		}
	}
	return b.String()
}

func anchors(path string, cache map[string]map[string]bool) map[string]bool {
	if a, ok := cache[path]; ok {
		return a
	}
	a := map[string]bool{}
	cache[path] = a
	data, err := os.ReadFile(path)
	if err != nil {
		return a
	}
	seen := map[string]int{}
	fenced := false
	for _, line := range strings.Split(string(data), "\n") {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		m := headingRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		s := slug(m[1])
		if n := seen[s]; n > 0 {
			a[fmt.Sprintf("%s-%d", s, n)] = true
		} else {
			a[s] = true
		}
		seen[s]++
	}
	return a
}

func checkLinks() []string {
	var problems []string
	cache := map[string]map[string]bool{}
	for _, file := range markdownFiles() {
		data, err := os.ReadFile(file)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", file, err))
			continue
		}
		text := stripCode(string(data))
		var targets []string
		for _, m := range linkRe.FindAllStringSubmatch(text, -1) {
			targets = append(targets, m[1])
		}
		for _, m := range refDefRe.FindAllStringSubmatch(text, -1) {
			targets = append(targets, m[1])
		}
		for _, target := range targets {
			target = strings.Trim(target, "<>")
			if target == "" || strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") || strings.HasPrefix(target, "/") {
				continue
			}
			pathPart, anchor, _ := strings.Cut(target, "#")
			dest := file
			if pathPart != "" {
				dest = filepath.Join(filepath.Dir(file), pathPart)
				if _, err := os.Stat(dest); err != nil {
					problems = append(problems, fmt.Sprintf("%s: link to %q does not resolve", file, target))
					continue
				}
			}
			if anchor != "" && strings.HasSuffix(dest, ".md") && !anchors(dest, cache)[strings.ToLower(anchor)] {
				problems = append(problems, fmt.Sprintf("%s: link %q has no heading %q in %s", file, target, anchor, dest))
			}
		}
	}
	return problems
}

func checkEnv() []string {
	ref, err := os.ReadFile(configReference)
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", configReference, err)}
	}
	documented := map[string]bool{}
	for _, v := range envRe.FindAllString(string(ref), -1) {
		documented[v] = true
	}
	// The command-line client's own variables are documented with it, not
	// in the server's configuration reference.
	if cli, err := os.ReadFile(cliReference); err == nil {
		for _, v := range envRe.FindAllString(string(cli), -1) {
			documented[v] = true
		}
	}
	used := map[string]string{}
	_ = filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", ".claude", "dist":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		for _, v := range envRe.FindAllString(string(data), -1) {
			if _, ok := used[v]; !ok {
				used[v] = path
			}
		}
		return nil
	})
	var problems []string
	for v, path := range used {
		if documented[v] {
			continue
		}
		// DESKDB_OIDC and DESKDB_BACKUP are prefixes that the code completes
		// ("_CLIENT_ID"); they are fine when a documented variable extends them.
		prefix := false
		for d := range documented {
			if strings.HasPrefix(d, v+"_") {
				prefix = true
				break
			}
		}
		if !prefix {
			problems = append(problems, fmt.Sprintf("%s: %s is not in %s", path, v, configReference))
		}
	}
	return problems
}
