package mcp

import (
	"context"
	"errors"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/sqlaccess"
)

// M6-A15: what deskdb_describe_base says about SQL. describeBase calls
// sqlDescribe once, at the end of its answer.

// sqlLine is the "sql" part of a base description.
type sqlLine struct {
	// Available says whether deskdb_run_sql may be used on this base with
	// this token; Reason says why not.
	Available bool                `json:"available"`
	Reason    string              `json:"reason,omitempty"`
	Schema    string              `json:"schema,omitempty"`
	Naming    string              `json:"naming,omitempty"`
	Views     []sqlaccess.View    `json:"views,omitempty"`
	LeftOut   []sqlaccess.LeftOut `json:"leftOut,omitempty"`
}

// describedWithSQL is a base description with its SQL part.
type describedWithSQL struct {
	baseDescription
	SQL *sqlLine `json:"sql,omitempty"`
}

// sqlDescribe adds the SQL part to a base description: on an instance
// without SQL it adds nothing.
func sqlDescribe(ctx context.Context, env *Env, base api.Base, res Result) Result {
	desc, ok := res.data.(baseDescription)
	if !ok || env.SQL == nil || !env.SQL.Configured() {
		return res
	}
	line := &sqlLine{}
	_, err := env.SQL.Check(ctx, env.Actor, base.ID)
	var refusal *sqlaccess.Refusal
	switch {
	case errors.As(err, &refusal):
		line.Reason = refusal.Reason + " deskdb_run_sql is not offered for this base."
	case err != nil:
		return res
	default:
		layout, err := env.SQL.Describe(ctx, base.ID)
		if err != nil {
			return res
		}
		line.Available = true
		line.Schema = layout.Schema
		line.Naming = "deskdb_run_sql reads this base through views in the schema " + layout.Schema +
			" (the search path of every statement): one view per table, named after the table, with the columns id, " +
			"created_at and updated_at and one per field, named after the field. Quote names with spaces or capitals " +
			"(\"Due date\"). A name longer than 63 bytes is cut, and a name that is taken gets \" (2)\". Select options " +
			"are their names, multiple selects and attachments are text arrays, links are uuid arrays of linked record ids."
		line.Views = layout.Views
		line.LeftOut = layout.LeftOut
	}
	res.data = describedWithSQL{baseDescription: desc, SQL: line}
	return res
}

// SetSQL gives the tools read-only SQL. Call it before the first request.
func (s *Server) SetSQL(svc *sqlaccess.Service) { s.opts.Services.SQL = svc }
