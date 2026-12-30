package mcp

import (
	"context"
	"time"
)

type recordHistoryInput struct {
	Base   string `json:"base,omitempty" desc:"Name or id of the base. May be left out when the table is given by id or its name is unique."`
	Table  string `json:"table" desc:"Name or id of the table."`
	Record string `json:"record" desc:"Id of the record."`
	Limit  int    `json:"limit,omitempty" min:"1" max:"100" default:"20" desc:"How many entries to return, newest first."`
	Cursor string `json:"cursor,omitempty" desc:"The nextCursor of the previous answer, to get older entries."`
}

type historyChangeLine struct {
	Field string `json:"field"`
	From  any    `json:"from"`
	To    any    `json:"to"`
}

type historyLine struct {
	At       time.Time           `json:"at"`
	Who      string              `json:"who,omitempty"`
	Action   string              `json:"action"`
	Source   string              `json:"source"`
	ChangeID string              `json:"changeId,omitempty"`
	Changes  []historyChangeLine `json:"changes"`
}

func recordHistoryTool() Tool {
	return NewTool(Spec{
		Name:  "deskdb_record_history",
		Title: "History of a record",
		Description: "Shows who changed one record, when, and how: newest first, each entry with the fields it changed (from and " +
			"to), the person, and what the change came through (web, api, import, automation, form, mcp or page). Use it to " +
			"answer 'who changed this' or 'what was it before'. Only fields you may see appear. It does not search across " +
			"records; to find records first use deskdb_query_records.",
		Group: GroupRead,
		Hints: Hints{ReadOnly: true, Idempotent: true},
	}, recordHistory)
}

func recordHistory(ctx context.Context, env *Env, in recordHistoryInput) (Result, error) {
	if err := needTable(in.Table); err != nil {
		return Result{}, err
	}
	if in.Limit < 0 || in.Limit > 100 {
		return Result{}, UserError("'limit' must be between 1 and 100 (default 20).")
	}
	limit := in.Limit
	if limit == 0 {
		limit = 20
	}
	id, err := recordRef(in.Record)
	if err != nil {
		return Result{}, err
	}
	_, table, err := env.findTableAnywhere(ctx, in.Base, in.Table)
	if err != nil {
		return Result{}, err
	}
	page, err := env.Records.History(ctx, env.Actor, table.ID, id, limit, in.Cursor)
	if err != nil {
		return Result{}, err
	}
	lines := make([]historyLine, 0, len(page.Entries))
	for _, e := range page.Entries {
		line := historyLine{At: e.At, Action: e.Action, Source: e.Source, Changes: make([]historyChangeLine, 0, len(e.Changes))}
		if e.Actor != nil {
			line.Who = e.Actor.Name
		}
		if e.ChangeID != nil {
			line.ChangeID = e.ChangeID.String()
		}
		for _, c := range e.Changes {
			line.Changes = append(line.Changes, historyChangeLine{Field: c.FieldName, From: historyValue(c.FieldType, c.Old), To: historyValue(c.FieldType, c.New)})
		}
		lines = append(lines, line)
	}
	res := Rows(lines)
	if page.NextCursor != "" {
		res = res.Next(page.NextCursor)
		res.hint = "Older entries exist. Call again with the same arguments and cursor set to nextCursor."
	}
	return res, nil
}
