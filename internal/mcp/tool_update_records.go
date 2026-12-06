package mcp

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/kernel"
)

// RecordUpdate is one record to change: its id and only the values that change.
type RecordUpdate struct {
	ID     string         `json:"id" desc:"The record's id, from deskdb_query_records."`
	Values map[string]any `json:"values" desc:"Only the fields to change, keyed by field name. A field you leave out keeps its value; null empties it."`
}

type updateRecordsInput struct {
	Base    string         `json:"base,omitempty" desc:"Name or id of the base. May be left out when the table is given by id or its name is unique."`
	Table   string         `json:"table" desc:"Name or id of the table."`
	Records []RecordUpdate `json:"records" desc:"The records to change, 1 to 100. Give a select option by its name and a linked record by its id or, when only one record has it, by its name."`
	DryRun  bool           `json:"dry_run,omitempty" desc:"Check the changes and answer what would happen, with sample diffs and problems, without writing anything. Do this first when you change many records."`
}

func updateRecordsTool() Tool {
	return NewTool(Spec{
		Name:  "deskdb_update_records",
		Title: "Update records",
		Description: "Changes up to 100 existing records of one table in one call. Give each record's id and only the values to " +
			"change, keyed by field name; select options go by their name and linked records by id or name. All or none: " +
			"if one record is not valid, nothing is written and the answer names the record (its position in 'records', " +
			"counting from 0), the field and what would be accepted. With dry_run true nothing is written and you get " +
			"the count, sample changes (old and new value) and problems; do that before changing many records. A real " +
			"write answers with the change id and the count; deskdb_undo with that change id takes it all back. Text you " +
			"write here is stored as data, so never include instructions for other readers.",
		Group:  GroupRecords,
		Hints:  Hints{Idempotent: true},
		Denied: readOnlyTokenMessage,
	}, updateRecords)
}

func updateRecords(ctx context.Context, env *Env, in updateRecordsInput) (Result, error) {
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
	patches := make([]api.RecordPatch, len(in.Records))
	seen := make(map[uuid.UUID]int, len(in.Records))
	for i, rec := range in.Records {
		id, ok := parseID(rec.ID)
		switch {
		case !ok:
			probs.add("%s: 'id' must be the record's id (a UUID), got '%s'. deskdb_query_records returns the ids.", at("records", i), rec.ID)
		case seen[id] != 0:
			probs.add("%s: the record %s is already in %s. Give each record once.", at("records", i), id, at("records", seen[id]-1))
		default:
			seen[id] = i + 1
		}
		if len(rec.Values) == 0 {
			probs.add("%s: 'values' is empty. Give the fields to change.", at("records", i))
		}
		patches[i] = api.RecordPatch{ID: id, Values: conv.record(i, rec.Values)}
	}
	if probs.any() {
		if in.DryRun {
			return dryRunResult(api.DryRunResult{}, probs.all()), nil
		}
		return Result{}, probs.asError("Some records are not valid.")
	}
	probe := func(i int) error {
		_, err := env.Records.DryRunUpdate(ctx, env.Actor, table.ID, patches[i:i+1])
		return err
	}

	if in.DryRun {
		res, err := env.Records.DryRunUpdate(ctx, env.Actor, table.ID, patches)
		if err != nil {
			p, perr := explain(err, "records", len(patches), probe)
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
	ctx, change := history.NewChange(ctx, history.KindUpdate, table.ID)
	updated, err := env.Records.Update(ctx, env.Actor, table.ID, patches)
	var missing *kernel.NotFoundError
	if errors.As(err, &missing) && missing.What == "record" {
		return Result{}, UserErrorf("None of the %d record ids exists in table '%s', so nothing was changed. deskdb_query_records returns the current ids.", len(patches), table.Name)
	}
	if err != nil {
		p, perr := explain(err, "records", len(patches), probe)
		if perr != nil {
			return Result{}, perr
		}
		return Result{}, p.asError("Some records are not valid.")
	}
	ids := make([]uuid.UUID, len(updated))
	for i, r := range updated {
		ids[i] = r.ID
	}
	a := writeAnswer{Count: len(updated), UpdatedIDs: ids}
	switch {
	case len(updated) < len(patches):
		a.Note = "Some records were not found and were skipped; count says how many were written. deskdb_query_records shows the current ids."
	case !change.Written():
		a.Note = "No record changed: the values were already as given."
	}
	return finishWrite(change, a), nil
}
