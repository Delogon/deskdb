package api

import (
	"time"

	"github.com/google/uuid"
)

// AppDatabase is a database of its own on DeskDB's PostgreSQL server, for
// another program (docs/POSTGRES.md).
type AppDatabase struct {
	ID uuid.UUID `json:"id"`
	// Name is what the admin chose; Database is the PostgreSQL database.
	Name     string `json:"name"`
	Database string `json:"database"`
	// Role is the PostgreSQL role the program signs in as.
	Role string `json:"role"`
	Note string `json:"note"`
	// State: pending (being made or changed), active, disabled (switched off
	// by the check), failed, to_be_deleted (until deleteAfter), dropping.
	State string `json:"state" enum:"pending,active,disabled,failed,to_be_deleted,dropping"`
	// DisabledReason says why the login is switched off.
	DisabledReason string `json:"disabledReason,omitempty"`
	// Error is why maintain could not do what was asked.
	Error string `json:"error,omitempty"`
	// NeedsPassword: set a new password to use the database again.
	NeedsPassword   bool  `json:"needsPassword,omitempty"`
	ConnectionLimit int   `json:"connectionLimit"`
	SizeLimitBytes  int64 `json:"sizeLimitBytes" doc:"0 is no limit."`
	// SizeBytes is what the health job measured last, at MeasuredAt.
	SizeBytes  int64      `json:"sizeBytes"`
	MeasuredAt *time.Time `json:"measuredAt,omitempty"`
	// ReadOnly is why new sessions cannot write: size (above 110 % of the
	// limit) or disk (the disk is nearly full). Empty when they can.
	ReadOnly    string     `json:"readOnly,omitempty" enum:"size,disk"`
	CreatedAt   time.Time  `json:"createdAt"`
	CreatedBy   *uuid.UUID `json:"createdBy,omitempty"`
	RotatedAt   *time.Time `json:"rotatedAt,omitempty"`
	LastSeenAt  *time.Time `json:"lastSeenAt,omitempty"`
	DeleteAfter *time.Time `json:"deleteAfter,omitempty"`
	// Missing: the database was made and is not on the server, as after a
	// restore of DeskDB on another one. Restore it, or start empty.
	Missing bool `json:"missing,omitempty"`
	// RestoreState is how far the restore that was asked for last is.
	RestoreState string     `json:"restoreState,omitempty" enum:"queued,running,done,failed"`
	RestoreError string     `json:"restoreError,omitempty"`
	RestoreAt    *time.Time `json:"restoreAt,omitempty"`
}

// PostgresExtension is an extension that the owner of an app database may
// create in it.
type PostgresExtension struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Comment string `json:"comment"`
}

// AppDatabaseList is what the admin page shows.
type AppDatabaseList struct {
	Databases []AppDatabase `json:"databases" nullable:"false"`
	// Available says whether databases can be made now; Reason why not.
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty" enum:"off,single_role,no_createrole,no_maintain"`
	// Max is how many there may be; 0 is no limit.
	Max        int                 `json:"max"`
	Extensions []PostgresExtension `json:"extensions" nullable:"false"`
	Endpoint   PostgresEndpoint    `json:"endpoint"`
}

// PostgresEndpoint is how other programs reach PostgreSQL, as far as DeskDB
// knows (docs/POSTGRES.md).
type PostgresEndpoint struct {
	// Enabled is the setting pgconn.enabled.
	Enabled bool `json:"enabled"`
	// PortPublished is true when the install sets DESKDB_POSTGRES_PORT. DeskDB
	// cannot tell whether the port is reachable otherwise.
	PortPublished bool `json:"portPublished"`
	// Host, Port and SSLMode are what connection strings show. Host is empty
	// while no admin has set one; the strings then name localhost.
	Host    string `json:"host,omitempty"`
	Port    int    `json:"port"`
	SSLMode string `json:"sslMode"`
	// TLS says whether PostgreSQL has TLS on, TLSMinVersion its lowest version.
	TLS           bool   `json:"tls"`
	TLSMinVersion string `json:"tlsMinVersion,omitempty"`
	// CAAvailable is true when DeskDB offers its CA certificate for download.
	CAAvailable bool `json:"caAvailable"`
	// Logins is how many read connections and app databases can sign in, and
	// so how many switching the logins off shuts out.
	Logins int `json:"logins"`
}

// AppDatabaseCreate is the request to make an app database.
type AppDatabaseCreate struct {
	Name string `json:"name" pattern:"^[a-z][a-z0-9_]{0,40}$" doc:"Lower-case letters, digits and underscores. The database is app_<name>."`
	Note string `json:"note,omitempty" maxLength:"500"`
	// SizeLimitBytes is advisory; 0 or absent is no limit.
	SizeLimitBytes int64 `json:"sizeLimitBytes,omitempty" minimum:"0"`
}

// AppDatabaseUpdate changes an app database. Absent fields stay as they are.
type AppDatabaseUpdate struct {
	Note            *string `json:"note,omitempty" maxLength:"500"`
	SizeLimitBytes  *int64  `json:"sizeLimitBytes,omitempty" minimum:"0" doc:"0 removes the limit."`
	ConnectionLimit *int    `json:"connectionLimit,omitempty" minimum:"1" maximum:"100"`
}

// AppDatabaseSecret is an app database with a new password, shown this once.
type AppDatabaseSecret struct {
	Database      AppDatabase `json:"database"`
	Password      string      `json:"password"`
	ConnectionURL string      `json:"connectionUrl"`
}

// AppDatabaseDrop drops an app database at once.
type AppDatabaseDrop struct {
	ConfirmDatabase string `json:"confirmDatabase" doc:"The database's name (app_<name>), typed to confirm."`
	SkipBackup      bool   `json:"skipBackup,omitempty" doc:"Drop it without the last backup."`
}

// AppDatabaseArchive is a stored archive that holds an app database.
type AppDatabaseArchive struct {
	ID uuid.UUID `json:"id"`
	// Kind: instance, a backup of DeskDB with its app databases, or final,
	// the archive of this database alone from before it was dropped.
	Kind       string    `json:"kind" enum:"instance,final"`
	FinishedAt time.Time `json:"finishedAt"`
	Name       string    `json:"name" doc:"The archive's file name."`
	SizeBytes  int64     `json:"sizeBytes" doc:"Of the whole archive."`
}

// AppDatabaseArchives lists them, the newest first.
type AppDatabaseArchives struct {
	Archives []AppDatabaseArchive `json:"archives" nullable:"false"`
}

// AppDatabaseRestore restores an app database from an archive. What is in the
// database now is lost when it succeeds, and stays when it fails.
type AppDatabaseRestore struct {
	BackupID        uuid.UUID `json:"backupId" doc:"The id of an archive of listAppDatabaseBackups."`
	ConfirmDatabase string    `json:"confirmDatabase" doc:"The database's name (app_<name>), typed to confirm."`
}

// AppDatabaseStartEmpty gives up the content of a missing database.
type AppDatabaseStartEmpty struct {
	ConfirmDatabase string `json:"confirmDatabase" doc:"The database's name (app_<name>), typed to confirm."`
}
