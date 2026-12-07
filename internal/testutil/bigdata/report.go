package bigdata

import (
	"fmt"
	"sort"
	"strings"
)

// Markdown writes the report as a table, the form docs/SCALE.md and the
// baseline use.
func (r *Report) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "### %s, %d records (table %s)\n\n", r.Shape, r.Records, r.Main)
	keys := make([]string, 0, len(r.Info))
	for k := range r.Info {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "- %s: %s\n", k, r.Info[k])
	}
	fmt.Fprintf(&b, "- machine: %s/%s, %d CPUs, %d MB memory\n", r.Machine.OS, r.Machine.Arch, r.Machine.CPUs, r.Machine.MemoryMB)
	if r.ServerPeakRSSMB > 0 {
		fmt.Fprintf(&b, "- server peak resident memory over the whole run: %.0f MB\n", r.ServerPeakRSSMB)
	}
	b.WriteString("\n| Operation | Runs | Median | p95 | Memory (before to peak) | Notes |\n| --- | ---: | ---: | ---: | ---: | --- |\n")
	for _, res := range r.Results {
		note := res.Detail
		if res.PerSecond > 0 && !strings.Contains(note, "per second") {
			note += fmt.Sprintf(" (%.0f per second)", res.PerSecond)
		}
		if res.Status != "ok" {
			note = res.Status + ": " + oneLine(res.Error)
		} else if res.Bytes > 0 {
			note += fmt.Sprintf(" (%s)", size(res.Bytes))
		}
		peak := ""
		if res.PeakRSSMB > 0 {
			peak = fmt.Sprintf("%.0f MB", res.PeakRSSMB)
			if res.StartRSSMB > 0 {
				peak = fmt.Sprintf("%.0f to %.0f MB", res.StartRSSMB, res.PeakRSSMB)
			}
			if res.RSSOf != "" {
				peak += " (" + res.RSSOf + ")"
			}
		}
		fmt.Fprintf(&b, "| %s | %d | %s | %s | %s | %s |\n", res.Op, res.Runs, duration(res.MedianMs), duration(res.P95Ms), peak, note)
	}
	return b.String()
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 160 {
		s = s[:160] + "..."
	}
	return strings.ReplaceAll(s, "|", "/")
}

func duration(ms float64) string {
	switch {
	case ms == 0:
		return "-"
	case ms < 10:
		return fmt.Sprintf("%.1f ms", ms)
	case ms < 1000:
		return fmt.Sprintf("%.0f ms", ms)
	case ms < 120_000:
		return fmt.Sprintf("%.1f s", ms/1000)
	}
	return fmt.Sprintf("%.1f min", ms/60000)
}

func size(n int64) string {
	switch {
	case n < 10<<10:
		return fmt.Sprintf("%d B", n)
	case n < 10<<20:
		return fmt.Sprintf("%.0f kB", float64(n)/(1<<10))
	case n < 10<<30:
		return fmt.Sprintf("%.0f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
}

// Limit is the longest median an operation may take. Prefix selects the
// operations whose name starts with it.
type Limit struct {
	Prefix   string
	MedianMs float64
	// Min makes the number a lowest rate (records per second) of an
	// operation instead of a longest median: the lines "min ingest/ 20000".
	Min bool
	// MaxRSS makes it the most resident memory in megabytes the server may
	// hold at the end of the operation: "maxmb memory/idle 54".
	MaxRSS bool
}

// ParseLimits reads lines of "operation-prefix milliseconds"; empty lines and
// lines starting with # are ignored.
func ParseLimits(text string) ([]Limit, error) {
	var out []Limit
	for n, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		isMin, isRSS := false, false
		if rest, ok := strings.CutPrefix(line, "min "); ok {
			line, isMin = strings.TrimSpace(rest), true
		} else if rest, ok := strings.CutPrefix(line, "maxmb "); ok {
			line, isRSS = strings.TrimSpace(rest), true
		}
		i := strings.LastIndexAny(line, " \t")
		if i < 0 {
			return nil, fmt.Errorf("line %d: want \"operation milliseconds\"", n+1)
		}
		var ms float64
		if _, err := fmt.Sscanf(strings.TrimSpace(line[i:]), "%g", &ms); err != nil || ms <= 0 {
			return nil, fmt.Errorf("line %d: %q is not a number of milliseconds", n+1, strings.TrimSpace(line[i:]))
		}
		out = append(out, Limit{Prefix: strings.TrimSpace(line[:i]), MedianMs: ms, Min: isMin, MaxRSS: isRSS})
	}
	return out, nil
}

// matches reports whether the limit names the operation: a prefix, or with one
// star in it a prefix and a suffix ("heavy/*/first page").
func (l Limit) matches(op string) bool {
	if pre, post, ok := strings.Cut(l.Prefix, "*"); ok {
		return len(op) >= len(pre)+len(post) && strings.HasPrefix(op, pre) && strings.HasSuffix(op, post)
	}
	return strings.HasPrefix(op, l.Prefix)
}

// Check returns what is wrong with the report: operations that failed, and
// operations whose median is above the first limit that names them.
func (r *Report) Check(limits []Limit) []string {
	var bad []string
	for _, res := range r.Results {
		if res.Status == "skipped" || res.Status == "refused" {
			continue
		}
		if res.Status != "ok" {
			bad = append(bad, fmt.Sprintf("%s: %s %s", res.Op, res.Status, oneLine(res.Error)))
			continue
		}
		for _, l := range limits {
			if l.MaxRSS {
				if l.matches(res.Op) && res.PeakRSSMB > l.MedianMs {
					bad = append(bad, fmt.Sprintf("%s: %.1f MB is above the limit of %.0f MB", res.Op, res.PeakRSSMB, l.MedianMs))
				}
				continue
			}
			if l.Min {
				if l.matches(res.Op) && res.PerSecond > 0 && res.PerSecond < l.MedianMs {
					bad = append(bad, fmt.Sprintf("%s: %.0f per second is below the lowest rate of %.0f", res.Op, res.PerSecond, l.MedianMs))
				}
				continue
			}
			if l.matches(res.Op) {
				if res.MedianMs > l.MedianMs {
					bad = append(bad, fmt.Sprintf("%s: median %s is above the limit of %s", res.Op, duration(res.MedianMs), duration(l.MedianMs)))
				}
				break
			}
		}
	}
	return bad
}
