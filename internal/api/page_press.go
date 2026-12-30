package api

import "github.com/google/uuid"

// ButtonPressInput presses the button of a page block. The page and the block
// come from the path, and what the button does from the stored page: a request
// names nothing but the selected record.
type ButtonPressInput struct {
	RecordID *uuid.UUID `json:"recordId,omitempty" doc:"The record selected on the page, when the button acts on one."`
}

// ButtonPress is the run a press started, as the person who pressed may see
// it: its state and a message that holds nothing from the run.
type ButtonPress struct {
	RunID   uuid.UUID `json:"runId"`
	Status  string    `json:"status" enum:"queued,running,succeeded,failed,skipped"`
	Message string    `json:"message,omitempty" doc:"Why the run failed or did nothing. It never holds data of the run."`
}
