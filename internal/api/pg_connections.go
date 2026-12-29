package api

import (
	"time"

	"github.com/google/uuid"
)

// PgConnection is a read connection: a PostgreSQL login of one member that
// reads one base as that member may see it.
type PgConnection struct {
	ID     uuid.UUID `json:"id"`
	BaseID uuid.UUID `json:"baseId"`
	Name   string    `json:"name"`
	// UserID is the member it belongs to: it shows what they may see.
	UserID   uuid.UUID `json:"userId"`
	UserName string    `json:"userName"`
	Role     string    `json:"role" doc:"The PostgreSQL user name."`
	Schema   string    `json:"schema" doc:"The PostgreSQL schema that holds the views."`
	State    string    `json:"state" enum:"pending,active,disabled,dropping,failed" doc:"pending: it works in a few seconds. disabled: reason says why; a new password brings it back once the cause is gone, unless it has expired. failed: a new password tries again."`
	Reason   string    `json:"reason,omitempty" doc:"Why it is disabled: no_access, two_factor, expired, owner_inactive, check_failed or restored."`
	// Updating is true between a change of rights and the new views: until
	// then every statement is refused.
	Updating     bool       `json:"updating,omitempty"`
	PersonalData bool       `json:"personalData" doc:"The views include personal data that the member may see."`
	ExpiresAt    *time.Time `json:"expiresAt,omitempty"`
	CreatedAt    time.Time  `json:"createdAt"`
	RotatedAt    *time.Time `json:"rotatedAt,omitempty"`
	LastSeenAt   *time.Time `json:"lastSeenAt,omitempty" doc:"When a session was last noticed. Looked for every five minutes, so short sessions are missed."`
}

// PgConnections is the list of a base's read connections, and whether new
// ones can be made.
type PgConnections struct {
	Available         bool   `json:"available"`
	UnavailableReason string `json:"unavailableReason,omitempty" enum:"off,single_role,no_createrole,no_maintain"`
	// PublicHost is empty while no admin has said where other machines reach
	// PostgreSQL; connection strings then name localhost.
	PublicHost string `json:"publicHost,omitempty"`
	// MayIncludePersonalData and SeesAll are for a workspace owner.
	MayIncludePersonalData bool           `json:"mayIncludePersonalData" doc:"The caller may choose to include personal data."`
	SeesAll                bool           `json:"seesAll" doc:"The list holds the connections of every member, not only the caller's."`
	Connections            []PgConnection `json:"connections"`
}

// PgConnectionCreate is a new read connection.
type PgConnectionCreate struct {
	Name         string     `json:"name" minLength:"1" maxLength:"100" doc:"What it is for, such as \"Monthly report\"."`
	ExpiresAt    *time.Time `json:"expiresAt,omitempty" doc:"When it stops working. Left out: never."`
	PersonalData bool       `json:"personalData,omitempty" doc:"Include personal data. Workspace owners only."`
}

// PgConnectionSecret is a connection with its password, which no other answer
// ever holds.
type PgConnectionSecret struct {
	Connection PgConnection `json:"connection"`
	Password   string       `json:"password"`
	URL        string       `json:"url" doc:"The connection string, with the password."`
}

// PgConnectionLayout describes the views of a read connection.
type PgConnectionLayout struct {
	Schema  string             `json:"schema"`
	Views   []PgConnectionView `json:"views"`
	LeftOut []PgConnectionGap  `json:"leftOut"`
	// PersonalLeftOut counts personal fields the member may not know of.
	PersonalLeftOut int `json:"personalLeftOut" doc:"Personal fields that are left out and not named, because the member may not see personal data."`
}

// PgConnectionView is one table as a view.
type PgConnectionView struct {
	Table   string               `json:"table"`
	View    string               `json:"view" doc:"The view's name: the table's, cut at 63 bytes and numbered when it is taken."`
	Columns []PgConnectionColumn `json:"columns"`
}

// PgConnectionColumn is one column of a view.
type PgConnectionColumn struct {
	Field  string `json:"field,omitempty" doc:"The field's name. Empty for id, created_at and updated_at."`
	Column string `json:"column"`
	Type   string `json:"type"`
}

// PgConnectionGap is a field that has no column.
type PgConnectionGap struct {
	Table  string `json:"table"`
	Field  string `json:"field"`
	Reason string `json:"reason" enum:"computed,personal,type,link" doc:"computed: a formula, lookup or rollup. personal: personal data, which this connection does not include. type: a field type without a column. link: a link to a table that is not available."`
}
