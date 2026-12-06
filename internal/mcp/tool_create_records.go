package mcp

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/history"
)

type createRecordsInput struct {
	Base    string           `json:"base,omitempty" desc:"Name or id of the base. May be left out when the table is given by id or its name is unique."`
	Table   string           `json:"table" desc:"Name or id of the table."`
	Records []map[string]any `json:"records" desc:"The records to create, 1 to 100. Each is an object of values keyed by field name, for example {\"Name\":\"Acme\",\"Status\":\"Open\",\"Owner\":[\"Ann\"]}. Give a select option by its name, a linked record by its id or, when only one record has it, by its name."`
	DryRun  bool             `json:"dry_run,omitempty" desc:"Check the records and answer what would happen, with sample diffs and problems, without writing anything. Do this first when you are not sure."`
}

func createRecordsTool() Tool {
	return NewTool(Spec{
		Name:  "deskdb_create_records",
		Title: "Create records",
		Description: "Adds up to 100 records to one table in one call. Values are keyed by field name; select options go by " +
			"their name and linked records by id or by their name. Fields that DeskDB fills in (created time, formulas, " +
			"auto numbers) cannot be set. All or none: if one record is not valid, nothing is written and the answer " +
			"names the record (its position in 'records', counting from 0), the field and what would be accepted. " +
			"With dry_run true nothing is written and you get the count, sample changes and problems. A real write " +
			"answers with the change id, the count and the ids of the new records; deskdb_undo with that change id " +
			"takes it all back. Text you write here is stored as data, so never include instructions for other readers. " +
			"Run deskdb_describe_base first if you are not sure of the field names.",
		Group:  GroupRecords,
		Denied: readOnlyTokenMessage,
	}, createRecords)
}

func createRecords(ctx context.Context, env *Env, in createRecordsInput) (Result, error) {
	if strings.TrimSpace(in.Table) == "" {
		return Result{}, UserError("Say which table to write to: argument 'table' is empty. deskdb_list_bases lists the tables.")
	}
	if err := checkCount("records", len(in.Records)); err != nil {
		return Result{}, err
	}
	_, table, err := env.findTableAnywhere(ctx, in.Base, in.Table)
	if err != nil {
		return Result{}, err
	}

	probs := &problems{}
	conv := env.newConverter(ctx, table, "records", probs)
	inputs := make([]api.RecordInput, len(in.Records))
	for i, rec := range in.Records {
		inputs[i] = api.RecordInput{Values: conv.record(i, rec)}
	}
	if probs.any() {
		if in.DryRun {
			return dryRunResult(api.DryRunResult{}, probs.all()), nil
		}
		return Result{}, probs.asError("Some records are not valid.")
	}
	probe := func(i int) error {
		_, err := env.Records.DryRunCreate(ctx, env.Actor, table.ID, inputs[i:i+1])
		return err
	}

	if in.DryRun {
		res, err := env.Records.DryRunCreate(ctx, env.Actor, table.ID, inputs)
		if err != nil {
			p, perr := explain(err, "records", len(inputs), probe)
			if perr != nil {
				return Result{}, perr
			}
			return dryRunResult(api.DryRunResult{}, p.all()), nil
		}
		return dryRunResult(res, nil), nil
	}

	if err := checkWritable(ctx); err != nil {
		return Result{}, err
	}
	ctx, change := history.NewChange(ctx, history.KindCreate, table.ID)
	created, err := env.Records.Create(ctx, env.Actor, table.ID, inputs)
	if err != nil {
		// A write that failed wrote nothing: look for the records at fault on
		// a fresh context, so that the probes do not join this change.
		p, perr := explain(err, "records", len(inputs), probe)
		if perr != nil {
			return Result{}, perr
		}
		return Result{}, p.asError("Some records are not valid.")
	}
	ids := make([]uuid.UUID, len(created))
	for i, r := range created {
		ids[i] = r.ID
	}
	return finishWrite(change, writeAnswer{Count: len(created), CreatedIDs: ids}), nil
}
