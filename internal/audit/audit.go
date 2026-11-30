// Package audit appends events to the audit log. The log is write-only: rows
// are never updated or deleted by the application.
package audit

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// maxText bounds free-text columns so a hostile client cannot fill the log.
const maxText = 256

// Entry is one audited event.
type Entry struct {
	// WorkspaceID is set when the event concerns one workspace.
	WorkspaceID *uuid.UUID
	// ActorID is the user who caused the event, when signed in.
	ActorID *uuid.UUID
	Action  string
	// ObjectType and ObjectID name what the event is about, such as
	// "table" and its id.
	ObjectType string
	ObjectID   string
	IP         string
	UserAgent  string
	Details    map[string]any
}

// Add appends an event. Call it inside the transaction that makes the change,
// so the change and its audit trail commit together or not at all.
func Add(ctx context.Context, tx pgx.Tx, e Entry) error {
	var workspace, actor *uuid.UUID
	if e.WorkspaceID != nil {
		w := *e.WorkspaceID
		workspace = &w
	}
	if e.ActorID != nil {
		a := *e.ActorID
		actor = &a
	}
	details := []byte("{}")
	if e.Details != nil {
		var err error
		if details, err = json.Marshal(e.Details); err != nil {
			return fmt.Errorf("audit %s: marshal details: %w", e.Action, err)
		}
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO datenbank.audit_events
			(workspace_id, actor_id, action, object_type, object_id, ip, user_agent, details)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		workspace, actor, clip(e.Action), clip(e.ObjectType), clip(e.ObjectID),
		clip(e.IP), clip(e.UserAgent), details)
	if err != nil {
		return fmt.Errorf("audit %s: %w", e.Action, err)
	}
	return nil
}

// clip shortens free text so a hostile client cannot fill the log.
func clip(s string) string {
	if len(s) > maxText {
		return s[:maxText]
	}
	return s
}
