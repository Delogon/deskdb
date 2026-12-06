package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/Delogon/deskdb/internal/api"
)

func cmdSchema(ctx context.Context, args []string, env Env) error {
	if len(args) == 0 {
		return usagef("schema needs a subcommand: pull, diff or apply")
	}
	switch args[0] {
	case "pull":
		return cmdSchemaPull(ctx, args[1:], env)
	case "diff":
		return cmdSchemaDiff(ctx, args[1:], env)
	case "apply": // M7-D18
		return cmdSchemaApply(ctx, args[1:], env)
	case "-h", "--help", "help":
		_, _ = fmt.Fprint(env.Stdout, helpText("schema"))
		return nil
	}
	return usagef("unknown subcommand %q: schema has pull, diff and apply", args[0])
}

// pullSchema reads the structure of a base: its tables with fields and views.
func (c *Client) pullSchema(ctx context.Context, base api.Base) (SchemaFile, error) {
	var summaries []api.TableSummary
	if err := c.JSON(ctx, http.MethodGet, "/bases/"+base.ID.String()+"/tables", nil, nil, &summaries); err != nil {
		return SchemaFile{}, err
	}
	tables := make([]api.Table, 0, len(summaries))
	for _, s := range summaries {
		var t api.Table
		if err := c.JSON(ctx, http.MethodGet, "/tables/"+s.ID.String(), nil, nil, &t); err != nil {
			return SchemaFile{}, err
		}
		tables = append(tables, t)
	}
	file := SchemaFromTables(base, tables)
	c.markEmbeddings(ctx, tables, &file)
	return file, nil
}

// markEmbeddings sets the embedding key of the text fields that are
// searchable by meaning (M7-D18). A server without the feature, or a field
// that cannot have it, answers with an error or "not enabled": both mean no key.
func (c *Client) markEmbeddings(ctx context.Context, tables []api.Table, file *SchemaFile) {
	for i, t := range tables {
		if t.Storage.Kind != "" && t.Storage.Kind != "standard" {
			continue
		}
		for j, f := range t.Fields {
			if f.Type != "text" && f.Type != "longText" {
				continue
			}
			var st struct {
				Enabled bool `json:"enabled"`
			}
			if err := c.JSON(ctx, http.MethodGet, "/fields/"+f.ID.String()+"/embedding", nil, nil, &st); err == nil && st.Enabled {
				file.Tables[i].Fields[j].Embedding = true
			}
		}
	}
}

func cmdSchemaPull(ctx context.Context, args []string, env Env) error {
	fs := newFlags("schema")
	out := fs.String("o", "", "")
	fs.StringVar(out, "output", "", "")
	pos, err := parseFlags(fs, args, env)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usagef("schema pull needs one argument: the base")
	}
	c, _, err := env.newClient()
	if err != nil {
		return err
	}
	base, err := c.resolveBase(ctx, pos[0])
	if err != nil {
		return err
	}
	schema, err := c.pullSchema(ctx, base)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if *out == "" || *out == "-" {
		_, err = env.Stdout.Write(data)
		return err
	}
	if err := writeFileAtomic(*out, func(w io.Writer) error { _, err := w.Write(data); return err }); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(env.Stderr, "Wrote %s (%d tables).\n", *out, len(schema.Tables))
	return nil
}

func cmdSchemaDiff(ctx context.Context, args []string, env Env) error {
	fs := newFlags("schema")
	asJSON := fs.Bool("json", false, "")
	pos, err := parseFlags(fs, args, env)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return usagef("schema diff needs two arguments: the base and the schema file")
	}
	raw, err := os.ReadFile(pos[1])
	if err != nil {
		return err
	}
	file, err := ParseSchema(raw)
	if err != nil {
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
	if file.Base.ID != "" && file.Base.ID != base.ID.String() {
		return usagef("the file %s was pulled from the base %q (%s), not from %q (%s)",
			pos[1], file.Base.Name, file.Base.ID, base.Name, base.ID)
	}
	live, err := c.pullSchema(ctx, base)
	if err != nil {
		return err
	}
	changes := DiffSchema(file, live)
	if *asJSON {
		if changes == nil {
			changes = []Change{}
		}
		return printJSON(env.Stdout, map[string]any{"base": base.Name, "changes": changes})
	}
	if len(changes) == 0 {
		_, _ = fmt.Fprintln(env.Stdout, "No differences.")
		return nil
	}
	for _, ch := range changes {
		_, _ = fmt.Fprintln(env.Stdout, ch)
	}
	return nil
}

// writeFileAtomic writes through a temporary file next to the target, so a
// failed run never leaves half a file.
func writeFileAtomic(path string, write func(io.Writer) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".deskdb-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := write(tmp); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
