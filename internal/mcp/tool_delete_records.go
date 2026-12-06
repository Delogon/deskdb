package mcp

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/history"
	"github.com/Delogon/deskdb/internal/kernel"
)

// deleteDeniedMessage is what a token without the delete capability hears
// when it calls deskdb_delete_records anyway.
const deleteDeniedMessage = "This token may not delete records. Its owner can allow deleting in DeskDB under API tokens."

type deleteRecordsInput struct {
	Base   string   `json:"base,omitempty" desc:"Name or id of the base. May be left out when the table is given by id or its name is unique."`
	Table  string   `json:"table" desc:"Name or id of the table."`
	IDs    []string `json:"ids" desc:"The ids of the records to delete, 1 to 100, from deskdb_query_records or deskdb_search."`
	DryRun bool     `json:"dry_run,omitempty" desc:"Answer which records would go to the trash, with sample diffs and problems, without deleting anything. Do this first."`
}

func deleteRecordsTool() Tool {
	return NewTool(Spec{
		Name:  "deskdb_delete_records",
		Title: "Delete records",
		Description: "Moves up to 100 records of one table to the trash in one call. Nothing is destroyed: the records wait in the " +
			"trash and deskdb_undo with the change id of the answer puts them back, as they were. Always call it first with " +
			"dry_run true and show the person what would go, then call again without dry_run. Give the record ids " +
			"(deskdb_query_records returns them); an id that matches no record is skipped and reported. All or none: if one " +
			"record may not be deleted (for example because other records link to it and the link blocks it), nothing is " +
			"deleted and the answer names the record. A real delete answers with the change id, the count and the trash entries.",
		Group:  GroupDelete,
		Hints:  Hints{Destructive: true},
		Denied: deleteDeniedMessage,
	}, deleteRecords)
}

type deleteAnswer struct {
	ChangeID string      `json:"changeId,omitempty"`
	Deleted  int         `json:"deleted"`
	TrashIDs []uuid.UUID `json:"trashIds,omitempty"`
	Undo     string      `json:"undo,omitempty"`
	Warning  string      `json:"warning,omitempty"`
	Note     string      `json:"note,omitempty"`
}

func deleteRecords(ctx context.Context, env *Env, in deleteRecordsInput) (Result, error) {
	if err := needTable(in.Table); err != nil {
		return Result{}, err
	}
	if err := checkCount("ids", len(in.IDs)); err != nil {
		return Result{}, err
	}
	_, table, err := env.findTableAnywhere(ctx, in.Base, in.Table)
	if err != nil {
		return Result{}, err
	}

	probs := &problems{}
	ids := make([]uuid.UUID, 0, len(in.IDs))
	seen := make(map[uuid.UUID]int, len(in.IDs))
	for i, raw := range in.IDs {
		id, ok := parseID(raw)
		switch {
		case !ok:
			probs.add("%s: '%s' is not a record id (a UUID). deskdb_query_records returns the ids.", at("ids", i), raw)
		case seen[id] != 0:
			probs.add("%s: the record %s is already in %s. Give each record once.", at("ids", i), id, at("ids", seen[id]-1))
		default:
			seen[id] = i + 1
			ids = append(ids, id)
		}
	}
	if probs.any() {
		if in.DryRun {
			return dryRunResult(api.DryRunResult{}, probs.all()), nil
		}
		return Result{}, probs.asError("Some ids are not valid.")
	}
	probe := func(i int) error {
		_, err := env.Records.DryRunDelete(ctx, env.Actor, table.ID, ids[i:i+1])
		return err
	}

	if in.DryRun {
		res, err := env.Records.DryRunDelete(ctx, env.Actor, table.ID, ids)
		if err != nil {
			p, perr := explain(err, "ids", len(ids), probe)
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
	ctx, change := history.NewChange(ctx, history.KindDelete, table.ID)
	trashIDs, err := env.Records.Delete(ctx, env.Actor, table.ID, ids)
	var missing *kernel.NotFoundError
	if errors.As(err, &missing) && missing.What == "record" {
		return Result{}, UserErrorf("None of the %d record ids exists in table '%s', so nothing was deleted. deskdb_query_records returns the current ids.", len(ids), table.Name)
	}
	if err != nil {
		p, perr := explain(err, "ids", len(ids), probe)
		if perr != nil {
			return Result{}, perr
		}
		return Result{}, p.asError("Some records cannot be deleted.")
	}
	a := deleteAnswer{Deleted: len(trashIDs), TrashIDs: trashIDs, Warning: change.Warning()}
	switch {
	case change.Written():
		a.ChangeID = change.ID.String()
		a.Undo = undoLine(change.ID)
		a.Note = "The records are in the trash, not destroyed."
		if len(trashIDs) < len(ids) {
			a.Note += " Some ids matched no record and were skipped; 'deleted' says how many went to the trash."
		}
	default:
		a.Note = "No record was deleted: none of the ids matched a record."
	}
	return Object(a), nil
}
