// Package outbox records changes in the same transaction as the change
// itself. A relay forwards recorded events to whoever is interested.
//
// Because the record and the change commit together, a notification can never
// describe something that did not happen, and nothing that happened goes
// unannounced: an event left behind by a crash is delivered on the next start.
package outbox

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Topics group events by what they are about. The key of an event is the id
// of its topic's thing: a table id for the records and table topics, and so on.
const (
	TopicWorkspace = "workspace"
	TopicBase      = "base"
	TopicTable     = "table"
	TopicRecords   = "records"
	// TopicUser is about one user: its key is the user's id, and its events
	// reach only that user's own connections. Its workspace id is uuid.Nil.
	TopicUser = "user"
)

// Event names.
const (
	// EventWorkspaceChanged: the list of bases in the workspace changed.
	EventWorkspaceChanged = "workspace.changed"
	// EventBaseChanged: the base itself or its list of tables changed.
	EventBaseChanged = "base.changed"
	// EventSchemaChanged: a table's fields changed.
	EventSchemaChanged = "schema.changed"
	// EventRecordsChanged: records were created, updated or deleted.
	EventRecordsChanged = "records.changed"
	// EventRecordsIngested: a batch of readings was added to a time series
	// (M7-D07). It carries tableId, count, from, to and changeId, never ids,
	// and stands for the records.changed event of the batch; its kind and
	// change read like one of a change without ids.
	EventRecordsIngested = "records.ingested"
	// EventTableDataChanged invalidates linked calculations elsewhere in a base.
	EventTableDataChanged = "table.data.changed"
	// EventViewsChanged: a table's views or their configuration changed.
	EventViewsChanged = "views.changed"
	// EventPermissionsChanged: base roles or table and field rules of the
	// base changed. Clients load the base and its tables again.
	EventPermissionsChanged = "permissions.changed"
	// EventNotificationsChanged: the user's inbox changed. It carries no
	// content; the client fetches the inbox again.
	EventNotificationsChanged = "notifications.changed"
	// EventFieldConversion: the progress of a background field conversion
	// changed. The payload is the api.FieldConversionProgress, and the key
	// is the table.
	EventFieldConversion = "field.conversion"
	// EventCommentsChanged: a comment on a record of the table was added,
	// changed or deleted. It is on topic records, keyed by the table, and
	// carries ids only: tableId, recordId, commentId and change.
	EventCommentsChanged = "comments.changed"

	// M5-S05: EventAlertsChanged: the instance alerts changed (one was
	// raised, updated, acknowledged or cleared). It is on topic user, sent to
	// every active instance admin, and carries no content: the client fetches
	// the list from the admin API.
	EventAlertsChanged = "alerts.changed"

	// EventPageChanged: a page of the base was made, changed, ordered or
	// deleted, or who sees it changed. The payload has pageId, or nothing when
	// the order changed. A draft tells only its creator (TopicUser, with
	// baseId).
	EventPageChanged = "page.changed"
)

// Event is one change to announce.
type Event struct {
	WorkspaceID uuid.UUID
	Topic       string
	Key         uuid.UUID
	Name        string
	Payload     map[string]any
}

// Add records an event. Call it inside the transaction that makes the change.
func Add(ctx context.Context, tx pgx.Tx, ev Event) error {
	payload := []byte("{}")
	if ev.Payload != nil {
		var err error
		if payload, err = json.Marshal(ev.Payload); err != nil {
			return fmt.Errorf("outbox: marshal %s payload: %w", ev.Name, err)
		}
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO deskdb.outbox (workspace_id, topic, key, event, payload)
		VALUES ($1, $2, $3, $4, $5)`,
		ev.WorkspaceID, ev.Topic, ev.Key, ev.Name, payload)
	if err != nil {
		return fmt.Errorf("outbox: record %s: %w", ev.Name, err)
	}
	return nil
}

// InvalidateTableData tells base subscribers that a table changed without
// sharing the affected record or field IDs.
func InvalidateTableData(ctx context.Context, tx pgx.Tx, workspaceID, baseID, tableID uuid.UUID) error {
	return Add(ctx, tx, Event{
		WorkspaceID: workspaceID, Topic: TopicBase, Key: baseID, Name: EventTableDataChanged,
		Payload: map[string]any{"tableId": tableID},
	})
}

// Stored is an event as read back from the database.
type Stored struct {
	ID          int64
	WorkspaceID uuid.UUID
	Topic       string
	Key         uuid.UUID
	Name        string
	Payload     json.RawMessage
	CreatedAt   time.Time
}

// What happened to the records of a records.changed event. An event without
// a change, such as one about records whose links changed elsewhere, is an
// update.
const (
	ChangeCreate = "create"
	ChangeUpdate = "update"
	ChangeDelete = "delete"
)

// RecordsChanged describes changed records of one table.
type RecordsChanged struct {
	TableID uuid.UUID `json:"tableId"`
	Kind    string    `json:"kind"` // "upsert" or "delete"
	// Change is ChangeCreate, ChangeUpdate or ChangeDelete; a restored record
	// counts as created. Empty means ChangeUpdate.
	Change string `json:"change,omitempty"`
	// IDs is empty when too many records changed at once to list them.
	IDs []uuid.UUID `json:"ids"`
}

// batchSize bounds how many events are read, delivered and removed in one go.
const batchSize = 500

// channel is the PostgreSQL channel the relay listens on.
const channel = "deskdb_outbox"
