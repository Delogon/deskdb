package api

import (
	"time"

	"github.com/google/uuid"
)

// Webhook sends the changes of a base to a URL. docs/WEBHOOKS.md describes
// the requests it makes.
type Webhook struct {
	ID     uuid.UUID `json:"id"`
	BaseID uuid.UUID `json:"baseId"`
	// TableID limits record, field and view events to one table.
	TableID *uuid.UUID `json:"tableId,omitempty"`
	Name    string     `json:"name"`
	URL     string     `json:"url"`
	// Events lists what the webhook sends.
	Events  []string `json:"events" nullable:"false" enum:"record.created,record.updated,record.deleted,table.changed,field.changed,view.changed"`
	Enabled bool     `json:"enabled"`
	// PayloadTemplate is a custom JSON body with placeholders, or empty for
	// the standard body.
	PayloadTemplate string `json:"payloadTemplate"`
	// IncludePersonalData says whether payloads carry personal fields. Off by
	// default; turning it on needs the permission to see personal data, and
	// a payload holds them only while the person who set the webhook up has
	// that permission.
	IncludePersonalData bool `json:"includePersonalData,omitempty"`
	// SecretHint is the end of the signing secret, so it can be recognised.
	SecretHint string `json:"secretHint"`
	// DisabledReason says why the server turned the webhook off, such as
	// failing deliveries. Empty while it is enabled or was turned off by hand.
	DisabledReason string     `json:"disabledReason"`
	DisabledAt     *time.Time `json:"disabledAt,omitempty"`
	// ConsecutiveFailures counts the deliveries in a row that failed for good.
	ConsecutiveFailures int        `json:"consecutiveFailures"`
	CreatedBy           *uuid.UUID `json:"createdBy,omitempty"`
	CreatedAt           time.Time  `json:"createdAt"`
	UpdatedAt           time.Time  `json:"updatedAt"`
}

// WebhookCreate is the request to create a webhook.
type WebhookCreate struct {
	Name            string     `json:"name" minLength:"1" maxLength:"100"`
	URL             string     `json:"url" minLength:"1" maxLength:"2048"`
	Events          []string   `json:"events" minItems:"1" uniqueItems:"true" nullable:"false" enum:"record.created,record.updated,record.deleted,table.changed,field.changed,view.changed"`
	TableID         *uuid.UUID `json:"tableId,omitempty"`
	Enabled         *bool      `json:"enabled,omitempty"`
	PayloadTemplate string     `json:"payloadTemplate,omitempty" maxLength:"20000"`
	// IncludePersonalData lets payloads carry personal fields.
	IncludePersonalData bool `json:"includePersonalData,omitempty"`
}

// WebhookUpdate changes a webhook. Absent fields stay as they are. Enabling
// a webhook the server disabled clears its failures.
type WebhookUpdate struct {
	Name   *string   `json:"name,omitempty" minLength:"1" maxLength:"100"`
	URL    *string   `json:"url,omitempty" minLength:"1" maxLength:"2048"`
	Events *[]string `json:"events,omitempty" minItems:"1" uniqueItems:"true" enum:"record.created,record.updated,record.deleted,table.changed,field.changed,view.changed"`
	// TableID sets the table filter; ClearTable removes it.
	TableID         *uuid.UUID `json:"tableId,omitempty"`
	ClearTable      bool       `json:"clearTable,omitempty"`
	Enabled         *bool      `json:"enabled,omitempty"`
	PayloadTemplate *string    `json:"payloadTemplate,omitempty" maxLength:"20000"`
	// IncludePersonalData lets payloads carry personal fields, or stops it.
	IncludePersonalData *bool `json:"includePersonalData,omitempty"`
}

// WebhookSecret is a webhook with its signing secret, which is shown only in
// the answer that creates or rotates it.
type WebhookSecret struct {
	Webhook Webhook `json:"webhook"`
	Secret  string  `json:"secret"`
}

// WebhookDelivery is one message to a webhook.
type WebhookDelivery struct {
	// ID is the idempotency id the receiver sees, the same on every attempt.
	ID    uuid.UUID `json:"id"`
	Event string    `json:"event"`
	// Status is waiting (behind an earlier delivery about the same thing),
	// pending, delivered, failed or cancelled.
	Status     string     `json:"status" enum:"waiting,pending,delivered,failed,cancelled"`
	Attempts   int        `json:"attempts"`
	CreatedAt  time.Time  `json:"createdAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	// LastStatusCode is the HTTP status of the latest attempt, if it got one.
	LastStatusCode *int `json:"lastStatusCode,omitempty"`
}

// WebhookDeliveryDetail is a delivery with its body and every attempt.
type WebhookDeliveryDetail struct {
	WebhookDelivery
	Body         string                   `json:"body"`
	AttemptsList []WebhookDeliveryAttempt `json:"attemptLog" nullable:"false"`
}

// WebhookDeliveryAttempt is one try at sending a delivery.
type WebhookDeliveryAttempt struct {
	Attempt    int       `json:"attempt"`
	Manual     bool      `json:"manual"`
	StartedAt  time.Time `json:"startedAt"`
	DurationMs int       `json:"durationMs"`
	StatusCode *int      `json:"statusCode,omitempty"`
	Success    bool      `json:"success"`
	Error      string    `json:"error"`
	// Response is the start of the response body, cut off after 2 KiB.
	Response string `json:"response"`
	// TLSGroup is the key exchange group of the connection (M5-S15), such as
	// X25519MLKEM768 (post-quantum hybrid) or x25519 (classical). Empty for
	// http and for an attempt that did not get as far as a handshake.
	TLSGroup string `json:"tlsGroup,omitempty"`
}

// WebhookDeliveryPage is a page of a webhook's delivery log, newest first.
type WebhookDeliveryPage struct {
	Items []WebhookDelivery `json:"items" nullable:"false"`
	// Next is passed as before to read the next page; empty on the last.
	Next string `json:"next"`
}
