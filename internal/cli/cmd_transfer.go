package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Delogon/deskdb/internal/api"
)

func cmdExport(ctx context.Context, args []string, env Env) error {
	fs := newFlags("export")
	out := fs.String("o", "", "")
	fs.StringVar(out, "output", "", "")
	format := fs.String("format", "", "")
	asJSON := fs.Bool("json", false, "")
	pos, err := parseFlags(fs, args, env)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return usagef("export needs two arguments: the base and the table")
	}
	if *out == "" {
		return usagef("export needs -o <file> (or -o - for standard output)")
	}
	f := strings.ToLower(*format)
	if f == "" {
		switch strings.ToLower(filepath.Ext(*out)) {
		case ".xlsx":
			f = "xlsx"
		case ".json":
			f = "json"
		default:
			f = "csv"
		}
	}
	if f != "csv" && f != "xlsx" && f != "json" {
		return usagef("--format must be csv, xlsx or json")
	}
	if *out == "-" && (f == "xlsx" || *asJSON) {
		return usagef("an xlsx file or --json cannot go to standard output")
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
	body, err := c.Stream(ctx, http.MethodPost, "/tables/"+table.ID.String()+"/export", api.ExportRequest{Format: f})
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	if *out == "-" {
		_, err = io.Copy(env.Stdout, body)
		return err
	}
	var n int64
	if err := writeFileAtomic(*out, func(w io.Writer) (err error) { n, err = io.Copy(w, body); return }); err != nil {
		return err
	}
	if *asJSON {
		return printJSON(env.Stdout, map[string]any{"file": *out, "format": f, "bytes": n})
	}
	_, _ = fmt.Fprintf(env.Stdout, "Wrote %s (%d bytes, %s).\n", *out, n, f)
	return nil
}

// importColumn is how one source column is treated, for --dry-run output.
type importColumn struct {
	Index  int    `json:"index"`
	Header string `json:"header"`
	Action string `json:"action" enum:"map,create,skip"`
	Field  string `json:"field,omitempty"`
	Type   string `json:"type,omitempty"`
}

func cmdImport(ctx context.Context, args []string, env Env) error {
	fs := newFlags("import")
	dry := fs.Bool("dry-run", false, "")
	mode := fs.String("mode", "append", "")
	match := fs.String("match", "", "")
	create := fs.Bool("create-fields", false, "")
	skipInvalid := fs.Bool("skip-invalid", false, "")
	asJSON := fs.Bool("json", false, "")
	pos, err := parseFlags(fs, args, env)
	if err != nil {
		return err
	}
	if len(pos) != 3 {
		return usagef("import needs three arguments: the base, the table and the file")
	}
	switch *mode {
	case "append", "upsert", "replace":
	default:
		return usagef("--mode must be append, upsert or replace")
	}
	if (*mode == "upsert") != (*match != "") {
		return usagef("--mode upsert needs --match <field> to find the existing records, and --match is only for upsert")
	}
	file := pos[2]
	if _, err := os.Stat(file); err != nil {
		return err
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
	var matchField *api.Field
	if *match != "" {
		f, err := resolveField(table, *match)
		if err != nil {
			return err
		}
		matchField = &f
	}

	var preview api.ImportPreview
	if err := withFile(file, func(r io.Reader) error {
		return c.Multipart(ctx, "/tables/"+table.ID.String()+"/import/preview",
			[]formPart{{name: "file", filename: filepath.Base(file), file: r}}, &preview)
	}); err != nil {
		return err
	}
	cols, plan := planImport(preview, *create)
	plan.Mode, plan.SkipInvalid = *mode, *skipInvalid
	if matchField != nil {
		plan.MatchField = &matchField.ID
	}
	if *dry {
		return printDryRun(env, preview, table, cols, plan, *asJSON)
	}
	planJSON, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	var result api.ImportResult
	if err := withFile(file, func(r io.Reader) error {
		return c.Multipart(ctx, "/tables/"+table.ID.String()+"/import", []formPart{
			{name: "plan", value: string(planJSON)},
			{name: "file", filename: filepath.Base(file), file: r},
		}, &result)
	}); err != nil {
		return err
	}
	if !result.Applied {
		if *asJSON {
			_ = printJSON(env.Stdout, result)
		}
		reportRowErrors(env, result.Errors)
		return fmt.Errorf("nothing was imported: %d rows are invalid (--skip-invalid imports the others)", len(result.Errors))
	}
	if *asJSON {
		return printJSON(env.Stdout, result)
	}
	_, _ = fmt.Fprintf(env.Stdout, "Imported into %s: %d created, %d updated, %d deleted, %d skipped.\n",
		table.Name, result.Created, result.Updated, result.Deleted, result.Skipped)
	for _, f := range result.CreatedFields {
		_, _ = fmt.Fprintf(env.Stdout, "New field: %s (%s)\n", f.Name, f.Type)
	}
	reportRowErrors(env, result.Errors)
	if skipped := skippedHeaders(cols); len(skipped) > 0 {
		_, _ = fmt.Fprintf(env.Stderr, "Columns not imported (no field of that name; --create-fields adds them): %s\n", strings.Join(skipped, ", "))
	}
	return nil
}

func withFile(path string, fn func(io.Reader) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return fn(f)
}

// planImport turns the server's preview into a plan: columns that match a
// field of the same name are mapped; the others are skipped, unless
// create is set, which adds a field for each.
func planImport(p api.ImportPreview, create bool) ([]importColumn, api.ImportPlan) {
	plan := api.ImportPlan{
		HasHeader: p.HasHeader, Delimiter: p.Delimiter, Locale: p.Locale, DateOrder: p.DateOrder,
		Sheet: p.ActiveSheet, Columns: []api.ImportColumnMap{},
	}
	cols := make([]importColumn, 0, len(p.Columns))
	for _, col := range p.Columns {
		ic := importColumn{Index: col.Index, Header: col.Header, Action: "skip"}
		m := api.ImportColumnMap{Index: col.Index, Action: "skip"}
		switch {
		case col.SuggestedAction == "map" && col.SuggestedField != nil:
			m.Action, m.FieldID = "map", col.SuggestedField
			ic.Action = "map"
		case create && col.SuggestedAction == "create" && strings.TrimSpace(col.Header) != "":
			m.Action, m.FieldName, m.FieldType, m.FieldOptions = "create", col.Header, col.InferredType, col.InferredOptions
			ic.Action, ic.Type = "create", col.InferredType
		}
		plan.Columns = append(plan.Columns, m)
		cols = append(cols, ic)
	}
	return cols, plan
}

func skippedHeaders(cols []importColumn) []string {
	var out []string
	for _, c := range cols {
		if c.Action == "skip" {
			out = append(out, c.Header)
		}
	}
	return out
}

func reportRowErrors(env Env, errs []api.ImportRowError) {
	const shown = 20
	for i, e := range errs {
		if i == shown {
			_, _ = fmt.Fprintf(env.Stderr, "... and %d more problems\n", len(errs)-shown)
			break
		}
		col := ""
		if e.Column != "" {
			col = " (" + e.Column + ")"
		}
		_, _ = fmt.Fprintf(env.Stderr, "row %d%s: %s\n", e.Row, col, e.Message)
	}
}

func printDryRun(env Env, p api.ImportPreview, table api.Table, cols []importColumn, plan api.ImportPlan, asJSON bool) error {
	byID := map[string]string{}
	for _, f := range table.Fields {
		byID[f.ID.String()] = f.Name
	}
	for i, m := range plan.Columns {
		if m.FieldID != nil {
			cols[i].Field = byID[m.FieldID.String()]
		}
		if m.Action == "create" {
			cols[i].Field = m.FieldName
		}
	}
	if asJSON {
		return printJSON(env.Stdout, map[string]any{
			"dryRun": true, "format": p.Format, "rows": p.TotalRows, "mode": plan.Mode,
			"columns": cols, "sampleRows": p.SampleRows,
		})
	}
	_, _ = fmt.Fprintf(env.Stdout, "Dry run: nothing was changed. %d rows in a %s file, mode %s.\n", p.TotalRows, p.Format, plan.Mode)
	rows := make([][]string, len(cols))
	for i, c := range cols {
		to := c.Field
		if c.Action == "skip" {
			to = "(not imported)"
		}
		if c.Action == "create" {
			to += " (new, " + c.Type + ")"
		}
		rows[i] = []string{c.Header, c.Action, to}
	}
	if err := printTable(env.Stdout, []string{"COLUMN", "ACTION", "FIELD"}, rows); err != nil {
		return err
	}
	if skipped := skippedHeaders(cols); len(skipped) > 0 {
		_, _ = fmt.Fprintln(env.Stdout, "Columns without a field of the same name are skipped; --create-fields adds fields for them.")
	}
	return nil
}
