package cli

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

const (
	defaultQueryLimit = 100
	maxPage           = 500 // the server's largest page
)

func cmdQuery(ctx context.Context, args []string, env Env) error {
	fs := newFlags("query")
	filter := fs.String("filter", "", "")
	sortSpec := fs.String("sort", "", "")
	fieldsSpec := fs.String("fields", "", "")
	limit := fs.Int("limit", defaultQueryLimit, "")
	all := fs.Bool("all", false, "")
	asJSON := fs.Bool("json", false, "")
	asCSV := fs.Bool("csv", false, "")
	byID := fs.Bool("ids", false, "")
	pos, err := parseFlags(fs, args, env)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return usagef("query needs two arguments: the base and the table")
	}
	if *asJSON && *asCSV {
		return usagef("--json and --csv cannot be used together")
	}
	if *limit < 1 {
		return usagef("--limit must be at least 1")
	}
	c, _, err := env.newClient()
	if err != nil {
		return err
	}
	base, err := c.resolveBase(ctx, pos[0])
	if err != nil {
		return err
	}
	table, err := c.resolveTable(ctx, base, pos[1])
	if err != nil {
		return err
	}
	q := api.RecordsQuery{}
	columns := table.Fields
	if *fieldsSpec != "" {
		columns = nil
		for _, name := range splitList(*fieldsSpec) {
			f, err := resolveField(table, name)
			if err != nil {
				return err
			}
			columns = append(columns, f)
			q.FieldIds = append(q.FieldIds, f.ID)
		}
	}
	if q.Sorts, err = parseSorts(table, *sortSpec); err != nil {
		return err
	}
	if *filter != "" {
		if q.Filter, err = parseFilter(table, *filter); err != nil {
			return err
		}
	}

	var records []api.Record
	for *all || len(records) < *limit {
		q.Limit = maxPage
		if !*all && *limit-len(records) < maxPage {
			q.Limit = *limit - len(records)
		}
		var page api.RecordsPage
		if err := c.JSON(ctx, http.MethodPost, "/tables/"+table.ID.String()+"/records/query", nil, q, &page); err != nil {
			return err
		}
		records = append(records, page.Records...)
		if page.NextCursor == "" {
			break
		}
		q.Cursor = page.NextCursor
	}

	switch {
	case *asJSON:
		for _, r := range records {
			values := map[string]any{}
			for _, f := range columns {
				v, ok := r.Values[f.ID.String()]
				if !ok {
					continue
				}
				key := f.Name
				if *byID {
					key = f.ID.String()
				}
				values[key] = v
			}
			if err := printJSONLine(env.Stdout, map[string]any{"id": r.ID, "values": values}); err != nil {
				return err
			}
		}
		return nil
	case *asCSV:
		w := csv.NewWriter(env.Stdout)
		_ = w.Write(fieldNames(columns))
		for _, r := range records {
			_ = w.Write(rowCells(columns, r))
		}
		w.Flush()
		return w.Error()
	}
	rows := make([][]string, len(records))
	for i, r := range records {
		rows[i] = rowCells(columns, r)
	}
	if err := printTable(env.Stdout, fieldNames(columns), rows); err != nil {
		return err
	}
	if len(records) == *limit && !*all {
		_, _ = fmt.Fprintf(env.Stderr, "%d records shown; more may exist (--limit or --all).\n", len(records))
	}
	return nil
}

func fieldNames(fs []api.Field) []string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = f.Name
	}
	return out
}

func rowCells(columns []api.Field, r api.Record) []string {
	cells := make([]string, len(columns))
	for i, f := range columns {
		cells[i] = cellText(r.Values[f.ID.String()])
	}
	return cells
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parseSorts reads "Name,-Due" or "Name:desc,Due:asc".
func parseSorts(table api.Table, spec string) ([]api.Sort, error) {
	var out []api.Sort
	for _, item := range splitList(spec) {
		dir := api.Ascending
		name := item
		switch {
		case strings.HasPrefix(item, "-"):
			dir, name = api.Descending, item[1:]
		case strings.HasPrefix(item, "+"):
			name = item[1:]
		}
		if n, d, ok := strings.Cut(name, ":"); ok && (d == "asc" || d == "desc") {
			name, dir = n, d
		}
		f, err := resolveField(table, name)
		if err != nil {
			return nil, err
		}
		out = append(out, api.Sort{FieldID: f.ID, Direction: dir})
	}
	return out, nil
}

// parseFilter reads the filter tree of the API (docs/API.md), in which a
// "fieldId" may also be a field's name.
func parseFilter(table api.Table, raw string) (*api.Filter, error) {
	var tree any
	if err := json.Unmarshal([]byte(raw), &tree); err != nil {
		return nil, usagef("--filter is not valid JSON: %v", err)
	}
	if err := nameFields(table, tree); err != nil {
		return nil, err
	}
	data, _ := json.Marshal(tree)
	var f api.Filter
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, usagef("--filter is not a filter: %v", err)
	}
	return &f, nil
}

func nameFields(table api.Table, node any) error {
	m, ok := node.(map[string]any)
	if !ok {
		return usagef("--filter must be a JSON object such as {\"operator\":\"and\",\"args\":[...]}")
	}
	if s, ok := m["fieldId"].(string); ok {
		if _, err := uuid.Parse(s); err != nil {
			f, err := resolveField(table, s)
			if err != nil {
				return err
			}
			m["fieldId"] = f.ID.String()
		}
	}
	if args, ok := m["args"].([]any); ok {
		for _, a := range args {
			if err := nameFields(table, a); err != nil {
				return err
			}
		}
	}
	return nil
}
