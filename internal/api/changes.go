package api

import (
	"time"

	"github.com/google/uuid"
)

// Change is the summary of one change set: everything one request, one import,
// one automation run or one undo wrote to records (M6-A02).
type Change struct {
	ID     uuid.UUID `json:"id"`
	BaseID uuid.UUID `json:"baseId"`
	// TableID or PageID says what the change is about.
	TableID     *uuid.UUID `json:"tableId,omitempty" doc:"The table the request named, for a change to records. A link write touches other tables as well; the entries show them."`
	TableName   string     `json:"tableName,omitempty" doc:"Empty when the caller may not see the table."`
	PageID      *uuid.UUID `json:"pageId,omitempty" doc:"The page, for a change to a page."`
	PageName    string     `json:"pageName,omitempty" doc:"Empty when the caller may not see the page, or when it is gone."`
	Kind        string     `json:"kind" enum:"create,update,delete,restore,import,undo"`
	Source      string     `json:"source" enum:"web,api,import,automation,form,mcp,page"`
	RecordCount int        `json:"recordCount" doc:"How many history entries the change wrote, one per record and table."`
	CreatedAt   time.Time  `json:"createdAt"`
	// Actor is the person, or the owner of the token. Absent for an automation,
	// a public form and a person that no longer exists.
	Actor *RecordHistoryActor `json:"actor,omitempty"`
	// TokenID is the API token the change was made with, if any.
	TokenID *uuid.UUID `json:"tokenId,omitempty"`
	// UndoOf is the change this one undid.
	UndoOf *uuid.UUID `json:"undoOf,omitempty"`
	// UndoneBy is the undo that reversed this change.
	UndoneBy *uuid.UUID `json:"undoneBy,omitempty"`
	State    string     `json:"state" enum:"done,running,failed" doc:"An undo that runs as a job is running until it is done."`
	Error    string     `json:"error,omitempty"`
	// CanUndo says whether the caller may undo the change right now; WhyNot
	// says why not when they may not, or when the change cannot be undone any
	// more.
	CanUndo bool   `json:"canUndo"`
	WhyNot  string `json:"whyNot,omitempty"`
}

// ChangePage is a page of the changes of a base, newest first.
type ChangePage struct {
	Changes []Change `json:"changes"`
	// NextCursor continues with older changes. It is absent on the last page.
	NextCursor string `json:"nextCursor,omitempty"`
}

// ChangeDiff is what a change did to one record.
type ChangeDiff struct {
	RecordID  uuid.UUID `json:"recordId"`
	TableID   uuid.UUID `json:"tableId"`
	TableName string    `json:"tableName,omitempty"`
	// Label is the record's primary value now, when the caller may see it.
	Label  string `json:"label,omitempty"`
	Action string `json:"action" enum:"create,update,delete,restore,link,unlink"`
	// Changes lists the fields the caller can see.
	Changes []RecordHistoryChange `json:"changes"`
}

// ChangeDetail is a change and a page of its per-record diffs.
type ChangeDetail struct {
	Change Change       `json:"change"`
	Diffs  []ChangeDiff `json:"diffs"`
	// NextCursor continues with the next diffs. It is absent on the last page.
	NextCursor string `json:"nextCursor,omitempty"`
}

// DryRunResult is what a write would have done. Nothing was written.
type DryRunResult struct {
	// WouldChange is how many records the request would have written.
	WouldChange int `json:"wouldChange"`
	// Sample is up to 20 of their diffs.
	Sample []ChangeDiff `json:"sample"`
	// Problems lists what would be skipped or refused. A write that would fail
	// as a whole answers with its error instead.
	Problems []string `json:"problems"`
}

// UndoRequest is the body of an undo.
type UndoRequest struct {
	Partial bool `json:"partial" doc:"Undo the records without a conflict and report the others. Without it a single conflict undoes nothing."`
}

// UndoConflict is a record an undo could not reverse.
type UndoConflict struct {
	RecordID  uuid.UUID `json:"recordId"`
	TableID   uuid.UUID `json:"tableId"`
	Label     string    `json:"label,omitempty"`
	Reason    string    `json:"reason"`
	FieldName string    `json:"fieldName,omitempty" doc:"The field that changed since, or that the caller may not write."`
}

// UndoResult is the answer to an undo.
type UndoResult struct {
	// ChangeID is the change the undo is, to read with GET /changes/{id}. Absent when nothing was undone.
	ChangeID *uuid.UUID `json:"changeId,omitempty"`
	// Undone is how many records were reversed. It counts the records already
	// reversed when the undo runs as a job.
	Undone int `json:"undone"`
	// Conflicts lists the records that were left as they are.
	Conflicts []UndoConflict `json:"conflicts"`
	// State is done, or running when the undo is too large for the request
	// and runs as a job; read the change to see when it is done.
	State string `json:"state" enum:"done,running"`
	// Warning is set when the undo went on without a safety snapshot it
	// wanted. It is also the DeskDB-Warning header.
	Warning string `json:"warning,omitempty"`
}
