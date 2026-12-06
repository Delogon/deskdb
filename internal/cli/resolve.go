package cli

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

// baseRef is a base with the workspace it is in.
type baseRef struct {
	Workspace api.WorkspaceInfo
	Base      api.Base
}

func (c *Client) workspaces(ctx context.Context) ([]api.WorkspaceInfo, error) {
	var out []api.WorkspaceInfo
	return out, c.JSON(ctx, http.MethodGet, "/workspaces", nil, nil, &out)
}

// allBases lists the bases the token reaches, workspace by workspace.
func (c *Client) allBases(ctx context.Context) ([]baseRef, error) {
	wss, err := c.workspaces(ctx)
	if err != nil {
		return nil, err
	}
	var out []baseRef
	for _, ws := range wss {
		var bases []api.Base
		if err := c.JSON(ctx, http.MethodGet, "/workspaces/"+ws.ID.String()+"/bases", nil, nil, &bases); err != nil {
			if isStatus(err, http.StatusForbidden, http.StatusNotFound) {
				continue // a workspace of which the token reaches no base
			}
			return nil, err
		}
		for _, b := range bases {
			out = append(out, baseRef{Workspace: ws, Base: b})
		}
	}
	return out, nil
}

func isStatus(err error, statuses ...int) bool {
	pe, ok := err.(*ProblemError)
	if !ok {
		return false
	}
	for _, s := range statuses {
		if pe.Status == s {
			return true
		}
	}
	return false
}

// resolveBase finds a base by id, by name, or by "workspace/name". A name
// that fits several bases is an error that lists them.
func (c *Client) resolveBase(ctx context.Context, arg string) (api.Base, error) {
	if id, err := uuid.Parse(arg); err == nil {
		var b api.Base
		return b, c.JSON(ctx, http.MethodGet, "/bases/"+id.String(), nil, nil, &b)
	}
	all, err := c.allBases(ctx)
	if err != nil {
		return api.Base{}, err
	}
	var hits []baseRef
	for _, pass := range []func(a, b string) bool{func(a, b string) bool { return a == b }, strings.EqualFold} {
		for _, r := range all {
			if pass(r.Base.Name, arg) || pass(r.Workspace.Name+"/"+r.Base.Name, arg) {
				hits = append(hits, r)
			}
		}
		if len(hits) > 0 {
			break
		}
	}
	switch len(hits) {
	case 0:
		return api.Base{}, usagef("no base named %q is reachable with this token; \"deskdb bases\" lists them", arg)
	case 1:
		return hits[0].Base, nil
	}
	lines := make([]string, len(hits))
	for i, h := range hits {
		lines[i] = fmt.Sprintf("  %s/%s  (%s)", h.Workspace.Name, h.Base.Name, h.Base.ID)
	}
	sort.Strings(lines)
	return api.Base{}, usagef("the name %q fits %d bases; use the id or workspace/name:\n%s", arg, len(hits), strings.Join(lines, "\n"))
}

// resolveTable finds a table of the base by id or by name and returns it with
// its fields and views.
func (c *Client) resolveTable(ctx context.Context, base api.Base, arg string) (api.Table, error) {
	var t api.Table
	if id, err := uuid.Parse(arg); err == nil {
		if err := c.JSON(ctx, http.MethodGet, "/tables/"+id.String(), nil, nil, &t); err != nil {
			return t, err
		}
		if t.BaseID != base.ID {
			return api.Table{}, usagef("the table %s is not in the base %q", arg, base.Name)
		}
		return t, nil
	}
	var tables []api.TableSummary
	if err := c.JSON(ctx, http.MethodGet, "/bases/"+base.ID.String()+"/tables", nil, nil, &tables); err != nil {
		return t, err
	}
	var hits []api.TableSummary
	for _, eq := range []func(a, b string) bool{func(a, b string) bool { return a == b }, strings.EqualFold} {
		for _, s := range tables {
			if eq(s.Name, arg) {
				hits = append(hits, s)
			}
		}
		if len(hits) > 0 {
			break
		}
	}
	switch len(hits) {
	case 0:
		return t, usagef("the base %q has no table named %q (it has: %s)", base.Name, arg, tableNames(tables))
	case 1:
		return t, c.JSON(ctx, http.MethodGet, "/tables/"+hits[0].ID.String(), nil, nil, &t)
	}
	lines := make([]string, len(hits))
	for i, h := range hits {
		lines[i] = fmt.Sprintf("  %s  (%s)", h.Name, h.ID)
	}
	return t, usagef("the name %q fits %d tables; use the id:\n%s", arg, len(hits), strings.Join(lines, "\n"))
}

func tableNames(ts []api.TableSummary) string {
	names := make([]string, len(ts))
	for i, t := range ts {
		names[i] = t.Name
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// resolveField finds a field of the table by id or by name.
func resolveField(t api.Table, arg string) (api.Field, error) {
	for _, pass := range []func(a, b string) bool{func(a, b string) bool { return a == b }, strings.EqualFold} {
		for _, f := range t.Fields {
			if f.ID.String() == arg || pass(f.Name, arg) {
				return f, nil
			}
		}
	}
	names := make([]string, len(t.Fields))
	for i, f := range t.Fields {
		names[i] = f.Name
	}
	return api.Field{}, usagef("the table %q has no field %q (it has: %s)", t.Name, arg, strings.Join(names, ", "))
}
