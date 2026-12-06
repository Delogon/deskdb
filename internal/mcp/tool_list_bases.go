package mcp

import (
	"context"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/records"
)

type listBasesInput struct{}

type tableLine struct {
	Table   string    `json:"table"`
	ID      uuid.UUID `json:"id"`
	Records *int64    `json:"records,omitempty"`
}

type baseLine struct {
	Workspace   string      `json:"workspace"`
	WorkspaceID uuid.UUID   `json:"workspaceId"`
	Base        string      `json:"base"`
	ID          uuid.UUID   `json:"id"`
	Tables      []tableLine `json:"tables"`
}

func listBasesTool() Tool {
	return NewTool(Spec{
		Name:  "deskdb_list_bases",
		Title: "List bases",
		Description: "Start here. Lists the workspaces and bases this token can reach, each with its table names and the " +
			"number of records in every table. Use the names it shows as the 'base' and 'table' arguments of the other " +
			"tools. A base or table that is not listed is not available to this token, whatever it is called.",
		Group: GroupRead,
		Hints: Hints{ReadOnly: true, Idempotent: true},
	}, listBases)
}

func listBases(ctx context.Context, env *Env, _ listBasesInput) (Result, error) {
	reach, err := env.reach(ctx)
	if err != nil {
		return Result{}, err
	}
	lines := make([]baseLine, 0, 8)
	for _, w := range reach {
		for _, b := range w.Bases {
			list, err := env.Tables.List(ctx, env.Actor, b.ID)
			if err != nil {
				return Result{}, err
			}
			line := baseLine{Workspace: w.Workspace.Name, WorkspaceID: w.Workspace.ID, Base: b.Name, ID: b.ID, Tables: make([]tableLine, 0, len(list))}
			for _, t := range list {
				line.Tables = append(line.Tables, tableLine{Table: t.Name, ID: t.ID, Records: env.countRecords(ctx, t.ID)})
			}
			lines = append(lines, line)
		}
	}
	res := Rows(lines)
	if len(lines) == 0 {
		res.hint = "This token reaches no base. Ask the person who made it to add a workspace to its scopes."
	}
	return res, nil
}

// countRecords is the number of records of a table, or nil when it cannot be
// read (the count is a courtesy, not a promise).
func (e *Env) countRecords(ctx context.Context, tableID uuid.UUID) *int64 {
	page, err := e.Records.Query(ctx, e.Actor, tableID, records.Query{Limit: 1, IncludeCount: true})
	if err != nil || page.Total == nil {
		return nil
	}
	return page.Total
}
