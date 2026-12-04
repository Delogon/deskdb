package api

import "encoding/json"

// RealtimeProtocol is the version of the WebSocket protocol below. A client
// that speaks another version stops instead of guessing.
const RealtimeProtocol = 1

// Kinds of message a client sends. A connection's first message is its ticket;
// everything after it subscribes to something or backs out again.
const (
	MsgTicket      = "ticket"
	MsgSubscribe   = "subscribe"
	MsgUnsubscribe = "unsubscribe"
)

// Kinds of message the server sends.
const (
	// MsgReady: the ticket was accepted and the connection is live.
	MsgReady = "ready"
	// MsgSubscribed and MsgUnsubscribed confirm a request.
	MsgSubscribed   = "subscribed"
	MsgUnsubscribed = "unsubscribed"
	// MsgEvent: something changed in a resource the client subscribes to.
	MsgEvent = "event"
	// MsgPresence: who else is viewing a table.
	MsgPresence = "presence"
	// MsgError: a request could not be carried out.
	MsgError = "error"
)

// What a client can subscribe to.
const (
	ResourceTable     = "table"
	ResourceBase      = "base"
	ResourceWorkspace = "workspace"
	// ResourceUser is the signed-in user's own inbox. Its id must be the
	// user's own; any other is not found.
	ResourceUser = "user"
)

// Codes of an "error" message.
const (
	// CodeInvalid: the message names something malformed or unknown.
	CodeInvalid = "invalid"
	// CodeNotFound: the resource does not exist, or the user is not a member
	// of its workspace. Both look the same, as everywhere in the API.
	CodeNotFound = "notFound"
	// CodeLimit: the connection has reached a limit.
	CodeLimit = "limit"
	// CodeUnknown: the server does not know this kind of message.
	CodeUnknown = "unknownMessage"
	// CodeInternal: the server could not carry the request out.
	CodeInternal = "internal"
)

// RealtimeRequest is one message from a client. A ticket message carries
// Ticket; subscribe and unsubscribe name a Resource and its ID.
type RealtimeRequest struct {
	Type     string `json:"type"`
	Ticket   string `json:"ticket,omitempty"`
	Resource string `json:"resource,omitempty"`
	ID       string `json:"id,omitempty"`
}

// RealtimeUser is one person in a presence message.
type RealtimeUser struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// RealtimeMessage is one message from the server. Which fields are set depends
// on Type.
type RealtimeMessage struct {
	Type string `json:"type"`
	// Protocol is the protocol version, in a "ready" message.
	Protocol int `json:"protocol,omitempty"`
	// Resource and ID name what the message is about.
	Resource string `json:"resource,omitempty"`
	ID       string `json:"id,omitempty"`
	// Name is the event name and Payload its content, in an "event" message.
	// The payload is passed on exactly as it was recorded.
	Name    string          `json:"name,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
	// Users lists who is viewing the table, in a "presence" message.
	Users []RealtimeUser `json:"users,omitempty"`
	// Code and Message say what went wrong, in an "error" message.
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}
