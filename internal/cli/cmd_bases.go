package cli

import (
	"context"
	"net/http"

	"github.com/Delogon/deskdb/internal/api"
)

type basesTable struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type basesEntry struct {
	Workspace   string       `json:"workspace"`
	WorkspaceID string       `json:"workspaceId"`
	Base        string       `json:"base"`
	BaseID      string       `json:"baseId"`
	Tables      []basesTable `json:"tables"`
}

func cmdBases(ctx context.Context, args []string, env Env) error {
	fs := newFlags("bases")
	asJSON := fs.Bool("json", false, "")
	pos, err := parseFlags(fs, args, env)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usagef("bases takes no arguments")
	}
	c, _, err := env.newClient()
	if err != nil {
		return err
	}
	bases, err := c.allBases(ctx)
	if err != nil {
		return err
	}
	entries := []basesEntry{}
	for _, b := range bases {
		var ov api.BaseOverview
		if err := c.JSON(ctx, http.MethodGet, "/bases/"+b.Base.ID.String()+"/overview", nil, nil, &ov); err != nil {
			return err
		}
		e := basesEntry{
			Workspace: b.Workspace.Name, WorkspaceID: b.Workspace.ID.String(),
			Base: b.Base.Name, BaseID: b.Base.ID.String(), Tables: []basesTable{},
		}
		for _, t := range ov.Tables {
			e.Tables = append(e.Tables, basesTable{ID: t.ID.String(), Name: t.Name})
		}
		entries = append(entries, e)
	}
	if *asJSON {
		return printJSON(env.Stdout, entries)
	}
	var rows [][]string
	for _, e := range entries {
		if len(e.Tables) == 0 {
			rows = append(rows, []string{e.Workspace, e.Base, "-", e.BaseID, ""})
		}
		for _, t := range e.Tables {
			rows = append(rows, []string{e.Workspace, e.Base, t.Name, e.BaseID, t.ID})
		}
	}
	if len(rows) == 0 {
		_, _ = env.Stdout.Write([]byte("The token reaches no base.\n"))
		return nil
	}
	return printTable(env.Stdout, []string{"WORKSPACE", "BASE", "TABLE", "BASE ID", "TABLE ID"}, rows)
}
