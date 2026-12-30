package mcp

import (
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/bases"
	"github.com/Delogon/deskdb/internal/overview"
	"github.com/Delogon/deskdb/internal/pages"
	"github.com/Delogon/deskdb/internal/pages/templates"
	"github.com/Delogon/deskdb/internal/records"
	"github.com/Delogon/deskdb/internal/search"
	"github.com/Delogon/deskdb/internal/sqlaccess"
	"github.com/Delogon/deskdb/internal/tablehealth"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/Delogon/deskdb/internal/timeseries/manage"
	"github.com/Delogon/deskdb/internal/traverse"
	"github.com/Delogon/deskdb/internal/views"
)

// Services are the modules a tool may use. A tool calls the service layer
// with the request context; it never runs SQL and never calls the instance's
// own HTTP API.
type Services struct {
	Authz    *authz.Service
	Bases    *bases.Service
	Tables   *tables.Service
	Views    *views.Service
	Overview *overview.Service
	Records  *records.Service
	Search   *search.Service
	// SQL is read-only SQL (M6-A15); nil on a server without it.
	SQL      *sqlaccess.Service
	Traverse *traverse.Service // M7-D05
	Pages    *pages.Service    // M8-P10
	// Templates makes pages from the built-in ones (M8-P13).
	Templates *templates.Service
	// Health says how big a table is and whether it has findings (M7-D18);
	// nil on a server without it, and then every table counts as small.
	Health *tablehealth.Service
	// Summaries says how far a summary table is computed (M7-D14); nil
	// without it.
	Summaries *manage.Summaries
}

// Env is what a tool gets besides the request context: the person the token
// belongs to and the services. The context carries the token's grant.
type Env struct {
	Services
	Actor auth.Actor
}

// workspaceBases is one workspace with the bases the request may see in it.
type workspaceBases struct {
	Workspace api.WorkspaceInfo
	Bases     []api.Base
}

// reach lists the workspaces and bases the token reaches. A workspace outside
// the token's grant does not appear at all.
func (e *Env) reach(ctx context.Context) ([]workspaceBases, error) {
	list, err := e.Authz.Workspaces(ctx, e.Actor.UserID)
	if err != nil {
		return nil, err
	}
	out := make([]workspaceBases, 0, len(list))
	for _, w := range list {
		if !authz.Visible(ctx, w.ID) {
			continue
		}
		bs, err := e.Bases.List(ctx, e.Actor, w.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, workspaceBases{Workspace: w, Bases: bs})
	}
	return out, nil
}

// findBase resolves a base by id or name. An empty ref names the only base
// there is.
func (e *Env) findBase(ctx context.Context, ref string) (api.Base, string, error) {
	reach, err := e.reach(ctx)
	if err != nil {
		return api.Base{}, "", err
	}
	type hit struct {
		base      api.Base
		workspace string
	}
	var all, exact, folded []hit
	id, isID := parseID(ref)
	for _, w := range reach {
		for _, b := range w.Bases {
			h := hit{b, w.Workspace.Name}
			all = append(all, h)
			switch {
			case isID && b.ID == id:
				exact = append(exact, h)
			case !isID && b.Name == ref:
				exact = append(exact, h)
			case !isID && strings.EqualFold(b.Name, ref):
				folded = append(folded, h)
			}
		}
	}
	pick := exact
	if len(pick) == 0 {
		pick = folded
	}
	if strings.TrimSpace(ref) == "" {
		pick = all
		if len(all) != 1 {
			return api.Base{}, "", UserErrorf("Say which base: argument 'base' is empty. %s", baseChoices(all, func(h hit) string { return h.base.Name }))
		}
	}
	switch len(pick) {
	case 1:
		return pick[0].base, pick[0].workspace, nil
	case 0:
		return api.Base{}, "", UserErrorf("Unknown base '%s'. %s", ref, baseChoices(all, func(h hit) string { return h.base.Name }))
	default:
		names := make([]string, len(pick))
		for i, h := range pick {
			names[i] = h.workspace + " / " + h.base.Name + " (id " + h.base.ID.String() + ")"
		}
		return api.Base{}, "", UserErrorf("Several bases are called '%s': %s. Pass the base id.", ref, strings.Join(names, "; "))
	}
}

func baseChoices[T any](all []T, name func(T) string) string {
	if len(all) == 0 {
		return "This token reaches no base."
	}
	names := make([]string, len(all))
	for i, h := range all {
		names[i] = name(h)
	}
	slices.Sort(names)
	return "Bases this token reaches: " + strings.Join(names, ", ") + ". deskdb_list_bases lists them with their ids."
}

// findTable resolves a table of a base by id or name and loads it with the
// fields the person may see.
func (e *Env) findTable(ctx context.Context, base api.Base, ref string) (tables.Table, error) {
	list, err := e.Tables.List(ctx, e.Actor, base.ID)
	if err != nil {
		return tables.Table{}, err
	}
	id, isID := parseID(ref)
	var found *api.TableSummary
	for i := range list {
		t := &list[i]
		if (isID && t.ID == id) || (!isID && t.Name == ref) {
			found = t
			break
		}
	}
	if found == nil && !isID {
		for i := range list {
			if strings.EqualFold(list[i].Name, ref) {
				found = &list[i]
				break
			}
		}
	}
	if found == nil {
		names := make([]string, len(list))
		for i, t := range list {
			names[i] = t.Name
		}
		return tables.Table{}, UserErrorf("Unknown table '%s' in base '%s'. Tables of this base: %s.", ref, base.Name, strings.Join(names, ", "))
	}
	return e.Tables.Get(ctx, e.Actor, found.ID, authz.ActionRead)
}

// findTableAnywhere resolves a table by id, or by name in the given base, or
// by name in the only base that has one.
func (e *Env) findTableAnywhere(ctx context.Context, baseRef, tableRef string) (api.Base, tables.Table, error) {
	if strings.TrimSpace(baseRef) != "" {
		b, _, err := e.findBase(ctx, baseRef)
		if err != nil {
			return api.Base{}, tables.Table{}, err
		}
		t, err := e.findTable(ctx, b, tableRef)
		return b, t, err
	}
	if id, ok := parseID(tableRef); ok {
		t, err := e.Tables.Get(ctx, e.Actor, id, authz.ActionRead)
		if err != nil {
			return api.Base{}, tables.Table{}, UserErrorf("Unknown table '%s'. deskdb_list_bases lists the tables this token reaches.", tableRef)
		}
		b, err := e.Bases.Get(ctx, e.Actor, t.BaseID)
		return b, t, err
	}
	reach, err := e.reach(ctx)
	if err != nil {
		return api.Base{}, tables.Table{}, err
	}
	var hits []api.Base
	for _, w := range reach {
		for _, b := range w.Bases {
			list, err := e.Tables.List(ctx, e.Actor, b.ID)
			if err != nil {
				return api.Base{}, tables.Table{}, err
			}
			for _, t := range list {
				if strings.EqualFold(t.Name, tableRef) {
					hits = append(hits, b)
					break
				}
			}
		}
	}
	switch len(hits) {
	case 1:
		t, err := e.findTable(ctx, hits[0], tableRef)
		return hits[0], t, err
	case 0:
		return api.Base{}, tables.Table{}, UserErrorf("Unknown table '%s'. deskdb_list_bases lists the tables this token reaches.", tableRef)
	default:
		return api.Base{}, tables.Table{}, UserErrorf("Several bases have a table called '%s'. Pass the argument 'base' as well.", tableRef)
	}
}

func parseID(ref string) (uuid.UUID, bool) {
	id, err := uuid.Parse(strings.TrimSpace(ref))
	return id, err == nil
}

// fieldByRef finds a field of a table by name or id.
func fieldByRef(t tables.Table, ref string) (tables.Field, error) {
	id, isID := parseID(ref)
	for _, f := range t.Fields {
		if (isID && f.ID == id) || (!isID && f.Name == ref) {
			return f, nil
		}
	}
	if !isID {
		for _, f := range t.Fields {
			if strings.EqualFold(f.Name, ref) {
				return f, nil
			}
		}
	}
	return tables.Field{}, UserErrorf("Unknown field '%s'. Fields of this table: %s.", ref, fieldNames(t))
}

func fieldNames(t tables.Table) string {
	names := make([]string, len(t.Fields))
	for i, f := range t.Fields {
		names[i] = f.Name
	}
	return strings.Join(names, ", ")
}
