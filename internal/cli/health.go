package cli

import (
	"context"
	"fmt"
	"net/http"
	"strings"

)

// M7-D18: deskdb health <base> prints the table health list of a base. The
// types mirror the wire form of GET /bases/{id}/health; the client does not
// import the server's packages.

type healthFinding struct {
	Kind      string         `json:"kind"`
	Severity  string         `json:"severity"`
	Fields    []healthField  `json:"fields"`
	Evidence  map[string]any `json:"evidence"`
	Action    *healthAction  `json:"action,omitempty"`
	Dismissed bool           `json:"dismissed"`
}

type healthField struct {
	Name string `json:"name"`
}

type healthAction struct {
	Kind string `json:"kind"`
	Auto bool   `json:"auto"`
}

type healthTable struct {
	TableID      string           `json:"tableId"`
	Name         string           `json:"name"`
	Rows         int64            `json:"rows"`
	TotalBytes   int64            `json:"totalBytes"`
	GrowthPerDay int64            `json:"growthPerDay"`
	SizeClass    string           `json:"sizeClass"`
	Findings     []healthFinding  `json:"findings"`
	Jobs         []map[string]any `json:"jobs"`
}

type baseHealth struct {
	Tables    []healthTable    `json:"tables"`
	Jobs      []map[string]any `json:"jobs"`
	LargeRows int64            `json:"largeRows"`
}

func cmdHealth(ctx context.Context, args []string, env Env) error {
	fs := newFlags("health")
	asJSON := fs.Bool("json", false, "")
	all := fs.Bool("all", false, "")
	pos, err := parseFlags(fs, args, env)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usagef("health needs one argument: the base")
	}
	c, _, err := env.newClient()
	if err != nil {
		return err
	}
	base, err := c.resolveBase(ctx, pos[0])
	if err != nil {
		return err
	}
	var h baseHealth
	if err := c.JSON(ctx, http.MethodGet, "/bases/"+base.ID.String()+"/health", nil, nil, &h); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(env.Stdout, h)
	}
	if len(h.Tables) == 0 {
		_, _ = fmt.Fprintln(env.Stdout, "The base has no table you may see.")
		return nil
	}
	var rows [][]string
	for _, t := range h.Tables {
		open := 0
		for _, f := range t.Findings {
			if !f.Dismissed {
				open++
			}
		}
		rows = append(rows, []string{t.Name, t.SizeClass, fmt.Sprintf("about %d", t.Rows), humanBytes(t.TotalBytes),
			fmt.Sprintf("%+d/day", t.GrowthPerDay), fmt.Sprint(open)})
	}
	if err := printTable(env.Stdout, []string{"TABLE", "SIZE", "RECORDS", "DISK", "GROWTH", "FINDINGS"}, rows); err != nil {
		return err
	}
	for _, t := range h.Tables {
		for _, f := range t.Findings {
			if f.Dismissed && !*all {
				continue
			}
			names := make([]string, len(f.Fields))
			for i, fl := range f.Fields {
				names[i] = fl.Name
			}
			line := fmt.Sprintf("%s: %s (%s)", t.Name, f.Kind, f.Severity)
			if len(names) > 0 {
				line += " on " + strings.Join(names, ", ")
			}
			if f.Action != nil {
				line += ", action " + f.Action.Kind
				if f.Action.Auto {
					line += " (automatic)"
				}
			}
			if f.Dismissed {
				line += " [dismissed]"
			}
			_, _ = fmt.Fprintln(env.Stdout, line)
		}
	}
	return nil
}

// humanBytes writes a size like "1.5 GiB". The client binary links no server
// package, so this stays a copy of kernel.HumanBytes.
func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
