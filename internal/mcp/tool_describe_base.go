package mcp

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/tables"
)

type describeBaseInput struct {
	Base   string   `json:"base,omitempty" desc:"Name or id of the base. May be left out when the token reaches exactly one base."`
	Tables []string `json:"tables,omitempty" desc:"Only these tables (names or ids). Leave out for every table of the base."`
	Detail string   `json:"detail,omitempty" enum:"concise,full" default:"concise" desc:"concise: field names and types. full: also ids, descriptions, options, filter operators and views."`
}

type fieldLine struct {
	Name        string          `json:"name"`
	Type        string          `json:"type"`
	LinksTo     string          `json:"linksTo,omitempty"`
	ID          *uuid.UUID      `json:"id,omitempty"`
	Description string          `json:"description,omitempty"`
	Primary     bool            `json:"primary,omitempty"`
	Required    bool            `json:"required,omitempty"`
	Unique      bool            `json:"unique,omitempty"`
	Options     json.RawMessage `json:"options,omitempty"`
	Operators   []string        `json:"filterOperators,omitempty"`
}

type viewLine struct {
	Name string     `json:"name"`
	Kind string     `json:"kind"`
	ID   *uuid.UUID `json:"id,omitempty"`
}

type tableDescription struct {
	Table  string      `json:"table"`
	ID     uuid.UUID   `json:"id"`
	Fields []fieldLine `json:"fields"`
	Views  []viewLine  `json:"views,omitempty"`
}

type baseDescription struct {
	Base      string             `json:"base"`
	ID        uuid.UUID          `json:"id"`
	Workspace string             `json:"workspace"`
	Tables    []tableDescription `json:"tables"`
}

func describeBaseTool() Tool {
	return NewTool(Spec{
		Name:  "deskdb_describe_base",
		Title: "Describe a base",
		Description: "Shows how a base is built: its tables, and for each table its fields with their types, the tables " +
			"that link fields point to, and the views. Read this before querying a table, so that the field names in " +
			"your filters are right. Use detail 'full' when you need field ids, descriptions, select options or the " +
			"filter operators a field supports. Pass 'tables' to look at a few tables of a large base.",
		Group: GroupRead,
		Hints: Hints{ReadOnly: true, Idempotent: true},
	}, describeBase)
}

func describeBase(ctx context.Context, env *Env, in describeBaseInput) (Result, error) {
	full := false
	switch in.Detail {
	case "", "concise":
	case "full":
		full = true
	default:
		return Result{}, UserErrorf("Unknown detail '%s'. Use 'concise' or 'full'.", in.Detail)
	}
	base, workspace, err := env.findBase(ctx, in.Base)
	if err != nil {
		return Result{}, err
	}
	list, err := env.Tables.List(ctx, env.Actor, base.ID)
	if err != nil {
		return Result{}, err
	}
	names := map[uuid.UUID]string{}
	for _, t := range list {
		names[t.ID] = t.Name
	}
	wanted := list
	if len(in.Tables) > 0 {
		wanted = wanted[:0:0]
		for _, ref := range in.Tables {
			t, err := env.findTable(ctx, base, ref)
			if err != nil {
				return Result{}, err
			}
			wanted = append(wanted, api.TableSummary{ID: t.ID, Name: t.Name})
		}
	}
	viewsOf := map[uuid.UUID][]api.View{}
	if ov, err := env.Overview.Get(ctx, env.Actor, base.ID); err == nil {
		for _, t := range ov.Tables {
			viewsOf[t.ID] = t.Views
		}
	} else {
		return Result{}, err
	}

	out := baseDescription{Base: base.Name, ID: base.ID, Workspace: workspace, Tables: make([]tableDescription, 0, len(wanted))}
	for _, s := range wanted {
		t, err := env.Tables.Get(ctx, env.Actor, s.ID, authz.ActionRead)
		if err != nil {
			return Result{}, err
		}
		d := tableDescription{Table: t.Name, ID: t.ID, Fields: make([]fieldLine, 0, len(t.Fields))}
		for _, f := range t.Fields {
			d.Fields = append(d.Fields, env.fieldLine(f, names, full))
		}
		for _, v := range viewsOf[t.ID] {
			line := viewLine{Name: v.Name, Kind: v.Kind}
			if full {
				id := v.ID
				line.ID = &id
			}
			d.Views = append(d.Views, line)
		}
		out.Tables = append(out.Tables, d)
	}
	return Object(out), nil
}

func (e *Env) fieldLine(f tables.Field, tableNames map[uuid.UUID]string, full bool) fieldLine {
	line := fieldLine{Name: f.Name, Type: string(f.Type)}
	if f.Type == "link" {
		var o struct {
			Target uuid.UUID `json:"targetTableId"`
		}
		if json.Unmarshal(f.Options, &o) == nil {
			line.LinksTo = tableNames[o.Target]
		}
	}
	if !full {
		return line
	}
	id := f.ID
	line.ID = &id
	line.Description = f.Description
	line.Primary, line.Required, line.Unique = f.IsPrimary, f.Required, f.Unique
	if len(f.Options) > 0 && strings.TrimSpace(string(f.Options)) != "null" {
		line.Options = f.Options
	}
	if typ, ok := e.Tables.FieldType(f.Type); ok {
		for _, op := range typ.Operators() {
			line.Operators = append(line.Operators, string(op))
		}
	}
	return line
}
