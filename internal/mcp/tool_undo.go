package mcp

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/records"
)

// maxRecentChanges is how many changes deskdb_undo lists.
const maxRecentChanges = 20

type undoInput struct {
	ChangeID string `json:"change_id,omitempty" desc:"The change to undo, from the answer of a write or from this tool's list. Leave out to list this token's last changes."`
	Partial  bool   `json:"partial,omitempty" desc:"Only with change_id. Records someone changed since are left as they are; undo the rest. Without it a single conflict undoes nothing and the conflicts are listed."`
	Base     string `json:"base,omitempty" desc:"Only without change_id: list the changes of this base only (name or id)."`
}

func undoTool() Tool {
	return NewTool(Spec{
		Name:  "deskdb_undo",
		Title: "List and undo changes",
		Description: "Takes back a change this token made. Without arguments it lists this token's last 20 changes " +
			"(change id, table, kind, number of records, time, and whether it was already undone). With change_id it undoes that " +
			"change as one new change: records go back to what they were before. If someone changed a record since, that is a " +
			"conflict: by default nothing is undone and the conflicts are listed; with partial true the other records are " +
			"undone. Only changes made with this same token can be undone, and not twice. Undoing a create moves the records it made " +
			"to the trash, also for a token that may not delete otherwise. Undoing an undo applies the change again. " +
			"Changes to pages are undone the same way; changes to tables and fields are not in the list.",
		Group:  GroupRecords,
		Also:   []Group{GroupSchema}, // changes to pages
		Denied: readOnlyTokenMessage,
	}, undo)
}

type changeLine struct {
	ChangeID string    `json:"changeId"`
	Base     string    `json:"base"`
	Table    string    `json:"table,omitempty"`
	Page     string    `json:"page,omitempty"`
	Kind     string    `json:"kind"`
	Records  int       `json:"records"`
	At       time.Time `json:"at"`
	Undone   bool      `json:"undone"`
	State    string    `json:"state,omitempty"`
	CanUndo  bool      `json:"canUndo"`
	WhyNot   string    `json:"whyNot,omitempty"`
}

func undo(ctx context.Context, env *Env, in undoInput) (Result, error) {
	if strings.TrimSpace(in.ChangeID) == "" {
		if in.Partial {
			return Result{}, UserError("'partial' goes with 'change_id'. To list the changes, call deskdb_undo without arguments.")
		}
		return env.recentChanges(ctx, in.Base)
	}
	if in.Base != "" {
		return Result{}, UserError("'base' is only for the list. A change id names its own base; call deskdb_undo with change_id alone.")
	}
	id, ok := parseID(in.ChangeID)
	if !ok {
		return Result{}, UserErrorf("'%s' is not a change id. Call deskdb_undo without arguments to list this token's changes.", in.ChangeID)
	}
	if err := checkWritable(ctx); err != nil {
		return Result{}, err
	}
	res, err := env.Records.Undo(ctx, env.Actor, id, in.Partial)
	var conflicts *records.UndoConflictsError
	if errors.As(err, &conflicts) {
		// Nothing was undone: say why, and what to do.
		out := undoAnswerOf(conflicts.Result)
		r := Object(out)
		r.hint = "Nothing was undone because of the conflicts. Call again with partial true to undo the records without a conflict, or leave the change as it is."
		return r, nil
	}
	if err != nil {
		return Result{}, err
	}
	out := undoAnswerOf(res)
	r := Object(out)
	switch {
	case res.State == "running":
		r.hint = "This change is large, so it is being undone in the background. deskdb_undo without arguments shows when it is done."
	case len(res.Conflicts) > 0:
		r.hint = "The records listed under conflicts were left as they are because they changed since. They are not undone."
	}
	return r, nil
}

type undoAnswer struct {
	UndoChangeID string         `json:"undoChangeId,omitempty"`
	Undone       int            `json:"undone"`
	State        string         `json:"state"`
	Conflicts    []conflictLine `json:"conflicts"`
	Warning      string         `json:"warning,omitempty"`
	Redo         string         `json:"redo,omitempty"`
}

type conflictLine struct {
	Record string `json:"record"`
	Label  string `json:"label,omitempty"`
	Field  string `json:"field,omitempty"`
	Reason string `json:"reason"`
}

func undoAnswerOf(res api.UndoResult) undoAnswer {
	a := undoAnswer{Undone: res.Undone, State: res.State, Warning: res.Warning, Conflicts: make([]conflictLine, 0, len(res.Conflicts))}
	if a.State == "" {
		a.State = "done"
	}
	if res.ChangeID != nil {
		a.UndoChangeID = res.ChangeID.String()
		if res.Undone > 0 || res.State == "running" {
			a.Redo = "To apply the change again, call deskdb_undo with change_id " + res.ChangeID.String() + "."
		}
	}
	for _, c := range res.Conflicts {
		a.Conflicts = append(a.Conflicts, conflictLine{Record: c.RecordID.String(), Label: c.Label, Field: c.FieldName, Reason: c.Reason})
	}
	return a
}

// recentChanges lists the token's last changes, newest first, over the bases
// it reaches (or one base).
func (e *Env) recentChanges(ctx context.Context, baseRef string) (Result, error) {
	var bases []api.Base
	if strings.TrimSpace(baseRef) != "" {
		b, _, err := e.findBase(ctx, baseRef)
		if err != nil {
			return Result{}, err
		}
		bases = append(bases, b)
	} else {
		reach, err := e.reach(ctx)
		if err != nil {
			return Result{}, err
		}
		for _, w := range reach {
			bases = append(bases, w.Bases...)
		}
	}
	type entry struct {
		line changeLine
		id   uuid.UUID
	}
	var all []entry
	for _, b := range bases {
		page, err := e.Records.Changes(ctx, e.Actor, b.ID, records.ChangeOptions{Mine: true, Limit: maxRecentChanges})
		if err != nil {
			// A base the token may not read has no changes to show.
			continue
		}
		for _, c := range page.Changes {
			all = append(all, entry{id: c.ID, line: changeLine{
				ChangeID: c.ID.String(), Base: b.Name, Table: c.TableName, Page: c.PageName, Kind: c.Kind, Records: c.RecordCount,
				At: c.CreatedAt, Undone: c.UndoneBy != nil, State: stateIfNotDone(c.State), CanUndo: c.CanUndo, WhyNot: c.WhyNot,
			}})
		}
	}
	slices.SortFunc(all, func(a, b entry) int {
		if c := b.line.At.Compare(a.line.At); c != 0 {
			return c
		}
		return cmp.Compare(b.id.String(), a.id.String())
	})
	if len(all) > maxRecentChanges {
		all = all[:maxRecentChanges]
	}
	lines := make([]changeLine, len(all))
	for i, x := range all {
		lines[i] = x.line
	}
	res := Rows(lines)
	if len(lines) == 0 {
		res.hint = "This token has made no changes yet."
	} else {
		res.hint = "Call deskdb_undo with a change_id to undo one of these."
	}
	return res, nil
}

func stateIfNotDone(s string) string {
	if s == "done" {
		return ""
	}
	return s
}
